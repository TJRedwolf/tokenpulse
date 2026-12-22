package api

import (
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

type tokenBucket struct {
	tokens   float64
	lastTime time.Time
}

type rateLimiter struct {
	mu          sync.Mutex
	buckets     map[string]*tokenBucket
	ratePerSec  float64
	burst       float64
	lastCleanup time.Time
}

func newRateLimiter(ratePerSec float64, burst int) *rateLimiter {
	if ratePerSec <= 0 {
		ratePerSec = 1
	}
	if burst < 1 {
		burst = 1
	}
	return &rateLimiter{
		buckets:     make(map[string]*tokenBucket),
		ratePerSec:  ratePerSec,
		burst:       float64(burst),
		lastCleanup: time.Now(),
	}
}

func (rl *rateLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if now.Sub(rl.lastCleanup) > 5*time.Minute && len(rl.buckets) > 256 {
		cutoff := now.Add(-10 * time.Minute)
		for k, b := range rl.buckets {
			if b.lastTime.Before(cutoff) {
				delete(rl.buckets, k)
			}
		}
		rl.lastCleanup = now
	}

	b, ok := rl.buckets[key]
	if !ok {
		if len(rl.buckets) >= maxRateLimitBuckets {
			cutoff := now.Add(-10 * time.Minute)
			for k, existing := range rl.buckets {
				if existing.lastTime.Before(cutoff) {
					delete(rl.buckets, k)
				}
			}
			rl.lastCleanup = now
			// Still at cap: evict oldest ~10% to bound memory under distributed IP floods.
			if len(rl.buckets) >= maxRateLimitBuckets {
				targetEvict := maxRateLimitBuckets / 10
				for i := 0; i < targetEvict && len(rl.buckets) > 0; i++ {
					var oldestKey string
					var oldestAt time.Time
					first := true
					for k, existing := range rl.buckets {
						if first || existing.lastTime.Before(oldestAt) {
							oldestKey = k
							oldestAt = existing.lastTime
							first = false
						}
					}
					if oldestKey == "" {
						break
					}
					delete(rl.buckets, oldestKey)
				}
			}
		}
		b = &tokenBucket{
			tokens:   rl.burst,
			lastTime: now,
		}
		rl.buckets[key] = b
	} else {
		elapsed := now.Sub(b.lastTime).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed * rl.ratePerSec
			if b.tokens > rl.burst {
				b.tokens = rl.burst
			}
		}
		b.lastTime = now
	}

	if b.tokens >= 1 {
		b.tokens -= 1
		return true, 0
	}

	need := 1 - b.tokens
	waitSec := need / rl.ratePerSec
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
			allowed, retryAfter := limiter.allow(key, time.Now())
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
		return "ip:" + e.RealIP(), true
	})
}

func rateLimitByDevice(id string, ratePerSec float64, burst int) *hook.Handler[*core.RequestEvent] {
	return rateLimitMiddleware(id, ratePerSec, burst, func(e *core.RequestEvent) (string, bool) {
		if dev := auth.DeviceFromEvent(e); dev != nil && dev.Id != "" {
			return "dev:" + dev.Id, true
		}
		return "ip:" + e.RealIP(), true
	})
}

func rateLimitGuestByIP(id string, ratePerSec float64, burst int) *hook.Handler[*core.RequestEvent] {
	return rateLimitMiddleware(id, ratePerSec, burst, func(e *core.RequestEvent) (string, bool) {
		if !auth.IsGuest(e) {
			return "", false
		}
		return "guest:" + e.RealIP(), true
	})
}
