package api

import (
	"container/list"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
)

const maxRateLimitBuckets = 16384

var rateLimitNow = time.Now

type tokenBucket struct {
	key      string
	tokens   float64
	lastTime time.Time
}

type rateLimiter struct {
	mu          sync.Mutex
	buckets     map[string]*list.Element
	lru         *list.List // front = most recently used, back = least recently used
	maxBuckets  int
	ratePerSec  float64
	burst       float64
	lastCleanup time.Time
}

func newRateLimiter(ratePerSec float64, burst int) *rateLimiter {
	return newRateLimiterWithCap(ratePerSec, burst, maxRateLimitBuckets)
}

func newRateLimiterWithCap(ratePerSec float64, burst, maxBuckets int) *rateLimiter {
	if ratePerSec <= 0 || math.IsNaN(ratePerSec) || math.IsInf(ratePerSec, 0) {
		ratePerSec = 1
	}
	if burst < 1 {
		burst = 1
	}
	if maxBuckets < 1 {
		maxBuckets = maxRateLimitBuckets
	}
	return &rateLimiter{
		buckets:     make(map[string]*list.Element),
		lru:         list.New(),
		maxBuckets:  maxBuckets,
		ratePerSec:  ratePerSec,
		burst:       float64(burst),
		lastCleanup: rateLimitNow(),
	}
}

func (rl *rateLimiter) evictExpiredLocked(cutoff time.Time) {
	for elem := rl.lru.Back(); elem != nil; {
		prev := elem.Prev()
		b := elem.Value.(*tokenBucket)
		if !b.lastTime.Before(cutoff) {
			break
		}
		rl.lru.Remove(elem)
		delete(rl.buckets, b.key)
		elem = prev
	}
}

func (rl *rateLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if now.After(rl.lastCleanup) && now.Sub(rl.lastCleanup) > 5*time.Minute && len(rl.buckets) > 256 {
		rl.evictExpiredLocked(now.Add(-10 * time.Minute))
		rl.lastCleanup = now
	}

	var b *tokenBucket
	if elem, ok := rl.buckets[key]; !ok {
		if len(rl.buckets) >= rl.maxBuckets {
			rl.evictExpiredLocked(now.Add(-10 * time.Minute))
			if now.After(rl.lastCleanup) {
				rl.lastCleanup = now
			}
			// Still at cap: pop oldest ~10% from LRU tail in O(targetEvict) time.
			if len(rl.buckets) >= rl.maxBuckets {
				targetEvict := rl.maxBuckets / 10
				if targetEvict < 1 {
					targetEvict = 1
				}
				for i := 0; i < targetEvict; i++ {
					back := rl.lru.Back()
					if back == nil {
						break
					}
					rl.lru.Remove(back)
					delete(rl.buckets, back.Value.(*tokenBucket).key)
				}
			}
		}
		b = &tokenBucket{
			key:      key,
			tokens:   rl.burst,
			lastTime: now,
		}
		rl.buckets[key] = rl.lru.PushFront(b)
	} else {
		b = elem.Value.(*tokenBucket)
		if now.After(b.lastTime) {
			elapsed := now.Sub(b.lastTime).Seconds()
			if elapsed > 0 {
				b.tokens += elapsed * rl.ratePerSec
				if b.tokens > rl.burst {
					b.tokens = rl.burst
				}
			}
			b.lastTime = now
		}
		rl.lru.MoveToFront(elem)
	}

	if b.tokens >= 1 {
		b.tokens -= 1
		return true, 0
	}

	need := 1 - b.tokens
	waitSec := need / rl.ratePerSec
	maxRetryAfterSeconds := float64((time.Duration(1<<63 - 1)) / time.Second)
	if waitSec >= maxRetryAfterSeconds {
		return false, time.Duration(maxRetryAfterSeconds) * time.Second
	}
	return false, time.Duration(math.Ceil(waitSec)) * time.Second
}

func isRateLimitEnabled() bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv("TOKENPULSE_RATE_LIMIT")))
	return raw != "false" && raw != "0" && raw != "no"
}

func rateLimitMiddleware(
	id string,
	ratePerSec float64,
	burst int,
	keyFn func(e *core.RequestEvent) (string, bool),
) *hook.Handler[*core.RequestEvent] {
	limiter := newRateLimiter(ratePerSec, burst)
	return &hook.Handler[*core.RequestEvent]{
		Id: id,
		Func: func(e *core.RequestEvent) error {
			if !isRateLimitEnabled() {
				return e.Next()
			}
			key, ok := keyFn(e)
			if !ok || key == "" {
				return e.Next()
			}
			allowed, retryAfter := limiter.allow(key, rateLimitNow())
			if !allowed {
				sec := int(retryAfter.Seconds())
				if sec < 1 {
					sec = 1
				}
				e.Response.Header().Set("Retry-After", strconv.Itoa(sec))
				return e.JSON(http.StatusTooManyRequests, map[string]any{
					"code":    http.StatusTooManyRequests,
					"message": "Too many requests. Please try again later.",
				})
			}
			return e.Next()
		},
	}
}

// RateLimitByIP returns a PocketBase route middleware that enforces a per-IP token bucket rate limit.
func RateLimitByIP(id string, ratePerSec float64, burst int) *hook.Handler[*core.RequestEvent] {
	return rateLimitMiddleware(id, ratePerSec, burst, func(e *core.RequestEvent) (string, bool) {
		return rateLimitIPKey("ip:", e.RealIP())
	})
}

func rateLimitByDevice(id string, ratePerSec float64, burst int) *hook.Handler[*core.RequestEvent] {
	return rateLimitMiddleware(id, ratePerSec, burst, func(e *core.RequestEvent) (string, bool) {
		if dev := auth.DeviceFromEvent(e); dev != nil && dev.Id != "" {
			return "dev:" + dev.Id, true
		}
		return rateLimitIPKey("ip:", e.RealIP())
	})
}

func rateLimitGuestByIP(id string, ratePerSec float64, burst int) *hook.Handler[*core.RequestEvent] {
	return rateLimitMiddleware(id, ratePerSec, burst, func(e *core.RequestEvent) (string, bool) {
		if !auth.IsGuest(e) {
			return "", false
		}
		return rateLimitIPKey("guest:", e.RealIP())
	})
}

func rateLimitIPKey(prefix, ip string) (string, bool) {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return "", false
	}
	return prefix + ip, true
}

func rateLimitByUser(id string, ratePerSec float64, burst int) *hook.Handler[*core.RequestEvent] {
	return rateLimitMiddleware(id, ratePerSec, burst, func(e *core.RequestEvent) (string, bool) {
		if e.Auth == nil || e.Auth.Id == "" {
			return "", false
		}
		return "user:" + e.Auth.Id, true
	})
}
