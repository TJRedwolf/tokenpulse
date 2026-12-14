package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	profileWindowDays          = 365
	profileActivityCacheTTL    = 30 * time.Second
	profileActivityCacheMax    = 256
	profileActivityLoadTimeout = 15 * time.Second
)

type profileActivityCacheKey struct {
	appScope string
	ownerID  string
	tz       string
	day      string
}

type profileActivityCacheEntry struct {
	activity  profileActivity
	expiresAt time.Time
}

type profileActivityCall struct {
	done     chan struct{}
	startGen uint64
	activity profileActivity
	err      error
}

type profileActivityCache struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	gen        uint64
	entries    map[profileActivityCacheKey]profileActivityCacheEntry
	inflight   map[profileActivityCacheKey]*profileActivityCall
}

var defaultProfileActivityCache = newProfileActivityCache(profileActivityCacheTTL, profileActivityCacheMax)

func newProfileActivityCache(ttl time.Duration, maxEntries int) *profileActivityCache {
	return &profileActivityCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[profileActivityCacheKey]profileActivityCacheEntry),
		inflight:   make(map[profileActivityCacheKey]*profileActivityCall),
	}
}

func profileCacheAppScope(app core.App) string {
	if app == nil {
		return ""
	}
	return fmt.Sprintf("%s|%p", app.DataDir(), app.ConcurrentDB())
}

func (c *profileActivityCache) getOrLoad(
	ctx context.Context,
	app core.App,
	ownerID, tz string,
	now time.Time,
	loader func(context.Context, core.App, string, time.Time) (profileActivity, error),
) (profileActivity, error) {
	if c == nil || c.ttl <= 0 || c.maxEntries <= 0 {
		return loader(ctx, app, ownerID, now)
	}
	key := profileActivityCacheKey{
		appScope: profileCacheAppScope(app),
		ownerID:  ownerID,
		tz:       tz,
		day:      now.Format(time.DateOnly),
	}
	nowWall := time.Now()

	c.mu.Lock()
	if entry, ok := c.entries[key]; ok {
		if nowWall.Before(entry.expiresAt) {
			c.mu.Unlock()
			return entry.activity, nil
		}
		delete(c.entries, key)
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.activity, call.err
		case <-ctx.Done():
			return profileActivity{}, ctx.Err()
		}
	}
	call := &profileActivityCall{
		done:     make(chan struct{}),
		startGen: c.gen,
	}
	c.inflight[key] = call
	c.mu.Unlock()

	go func() {
		defer close(call.done)
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), profileActivityLoadTimeout)
		defer cancel()

		var (
			activity profileActivity
			err      error
		)
		completed := false
		defer func() {
			if r := recover(); r != nil {
				call.err = fmt.Errorf("profile activity load panic: %v", r)
			} else if !completed {
				call.err = fmt.Errorf("profile activity load aborted")
			}
			c.mu.Lock()
			if c.inflight[key] == call {
				delete(c.inflight, key)
			}
			if completed && err == nil && c.gen == call.startGen {
				c.storeLocked(key, activity, time.Now())
			}
			c.mu.Unlock()
		}()

		activity, err = loader(loadCtx, app, ownerID, now)
		call.activity = activity
		call.err = err
		completed = true
	}()

	select {
	case <-call.done:
		return call.activity, call.err
	case <-ctx.Done():
		return profileActivity{}, ctx.Err()
	}
}

func (c *profileActivityCache) storeLocked(key profileActivityCacheKey, activity profileActivity, now time.Time) {
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		for k, entry := range c.entries {
			if !now.Before(entry.expiresAt) {
				delete(c.entries, k)
			}
		}
		for len(c.entries) >= c.maxEntries {
			var (
				oldestKey profileActivityCacheKey
				oldestAt  time.Time
				found     bool
			)
			for k, entry := range c.entries {
				if !found || entry.expiresAt.Before(oldestAt) {
					oldestKey = k
					oldestAt = entry.expiresAt
					found = true
				}
			}
			if !found {
				break
			}
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = profileActivityCacheEntry{
		activity:  activity,
		expiresAt: now.Add(c.ttl),
	}
}

func (c *profileActivityCache) invalidateOwner(app core.App, ownerID string) {
	if c == nil || ownerID == "" {
		return
	}
	scope := profileCacheAppScope(app)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	for k := range c.entries {
		if k.appScope == scope && k.ownerID == ownerID {
			delete(c.entries, k)
		}
	}
	for k := range c.inflight {
		if k.appScope == scope && k.ownerID == ownerID {
			delete(c.inflight, k)
		}
	}
}

func (c *profileActivityCache) invalidateApp(app core.App) {
	if c == nil {
		return
	}
	scope := profileCacheAppScope(app)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	for k := range c.entries {
		if k.appScope == scope {
			delete(c.entries, k)
		}
	}
	for k := range c.inflight {
		if k.appScope == scope {
			delete(c.inflight, k)
		}
	}
}

func invalidateProfileCacheAfterIngest(e *core.RequestEvent) error {
	err := e.Next()
	if err == nil {
		if dev := auth.DeviceFromEvent(e); dev != nil {
			defaultProfileActivityCache.invalidateOwner(e.App, dev.GetString("owner"))
		}
	}
	return err
}

func invalidateProfileCacheAfterDeviceDelete(e *core.RequestEvent) error {
	err := e.Next()
	if err == nil {
		defaultProfileActivityCache.invalidateApp(e.App)
	}
	return err
}

type profileActivity struct {
	firstDay      time.Time
	days          [profileWindowDays]int64
	totalTokens   int64
	activeDays    int
	currentStreak int
	longestStreak int
}

func handleProfileCard(event *core.RequestEvent) error {
	headers := event.Response.Header()
	headers.Set("Cache-Control", "private, no-store")
	params, err := url.ParseQuery(event.Request.URL.RawQuery)
	options := protocol.ProfileCardQuery{
		Kind: params.Get("kind"), TimeZone: params.Get("tz"),
		Locale: params.Get("locale"), Theme: params.Get("theme"),
	}
	if err != nil || len(params) != 4 ||
		(options.Kind != "stats" && options.Kind != "heatmap") ||
		(options.Theme != "light" && options.Theme != "dark" && options.Theme != "auto") ||
		(options.Locale != "zh" && options.Locale != "en") ||
		options.TimeZone == "" || options.TimeZone == "Local" || len(options.TimeZone) > 64 {
		return event.BadRequestError("Invalid profile card options.", nil)
	}
	for _, values := range params {
		if len(values) != 1 {
			return event.BadRequestError("Repeated profile card option.", nil)
		}
	}
	return serveProfileCard(event, event.Auth.Id, options, false)
}

func serveProfileCard(event *core.RequestEvent, ownerID string, options protocol.ProfileCardQuery, useCache bool) error {
	location, err := time.LoadLocation(options.TimeZone)
	if err != nil {
		return event.BadRequestError("Invalid IANA time zone.", nil)
	}
	now := time.Now().In(location)
	var activity profileActivity
	if useCache {
		activity, err = defaultProfileActivityCache.getOrLoad(event.Request.Context(), event.App, ownerID, options.TimeZone, now, queryProfileActivity)
	} else {
		activity, err = queryProfileActivity(event.Request.Context(), event.App, ownerID, now)
	}
	if err != nil {
		return event.InternalServerError("Failed to load personal activity.", err)
	}
	headers := event.Response.Header()
	headers.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	headers.Set("X-Content-Type-Options", "nosniff")
	return event.Blob(http.StatusOK, "image/svg+xml; charset=utf-8", renderProfileCard(options, activity))
}

func profileDayExpr(now time.Time, params dbx.Params) (string, bool) {
	cursor := now.AddDate(0, 0, -profileWindowDays-1)
	params["before_window"] = cursor.UTC().Format(sqliteTimeLayout)
	hourAligned := true
	var shifts strings.Builder
	shifts.WriteString("CASE WHEN recorded_at < {:before_window} THEN '' ")
	for period := 0; ; period++ {
		_, offset := cursor.Zone()
		hourAligned = hourAligned && offset%3600 == 0
		shifted := "recorded_at"
		if offset != 0 {
			shifted = fmt.Sprintf("datetime(recorded_at, '%+d minutes')", offset/60)
		}
		_, until := cursor.ZoneBounds()
		if !until.After(cursor) || until.After(now) {
			fmt.Fprintf(&shifts, "ELSE %s END", shifted)
			break
		}
		boundary := fmt.Sprintf("zone_end_%d", period)
		params[boundary] = until.UTC().Format(sqliteTimeLayout)
		fmt.Fprintf(&shifts, "WHEN recorded_at < {:%s} THEN %s ", boundary, shifted)
		cursor = until
	}
	return "substr(" + shifts.String() + ", 1, 10)", hourAligned
}

func queryProfileActivity(ctx context.Context, app core.App, ownerID string, now time.Time) (profileActivity, error) {
	reader := app.ConcurrentDB()
	if database, ok := reader.(*dbx.DB); ok {
		snapshot, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return profileActivity{}, err
		}
		defer snapshot.Rollback()
		reader = snapshot
	}

	ownerWhere, ownerParams := buildVisibilityWhere(false, []string{ownerID})
	var countDelta int64
	coverage := `SELECT (SELECT COALESCE(SUM(record_count), 0) FROM usage_hourly_rollups WHERE ` + ownerWhere + `)
		- (SELECT COUNT(*) FROM usage_records WHERE ` + ownerWhere + `)`
	if err := reader.NewQuery(coverage).WithContext(ctx).Bind(ownerParams).Row(&countDelta); err != nil {
		return profileActivity{}, err
	}
	where, params := buildRangeWhere(ownerWhere, ownerParams, time.Time{}, now)
	dayExpr, hourAligned := profileDayExpr(now, params)
	source := rawUsage
	if hourAligned && countDelta >= 0 {
		source = historicalUsage
		params["current_hour"] = now.UTC().Truncate(time.Hour).Format(sqliteTimeLayout)
	} else if countDelta > 0 {
		source = usageWithRetainedTimes(ownerWhere)
	}
	query := fmt.Sprintf(`SELECT %s AS day,
		SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) +
			COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)) AS tokens
		FROM %s WHERE %s GROUP BY day`, dayExpr, source, where)
	var rows []struct {
		Day    string `db:"day"`
		Tokens int64  `db:"tokens"`
	}
	if err := reader.NewQuery(query).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return profileActivity{}, err
	}
	year, month, day := now.Date()
	today := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	activity := profileActivity{firstDay: today.AddDate(0, 0, 1-profileWindowDays)}
	byDay := make(map[string]int64, len(rows))
	for _, row := range rows {
		activity.totalTokens += row.Tokens
		byDay[row.Day] = row.Tokens
	}
	streak := 0
	for index := range activity.days {
		date := activity.firstDay.AddDate(0, 0, index).Format(time.DateOnly)
		activity.days[index] = byDay[date]
		if activity.days[index] > 0 {
			activity.activeDays++
			streak++
			activity.longestStreak = max(activity.longestStreak, streak)
		} else if index != profileWindowDays-1 {
			streak = 0
		}
	}
	activity.currentStreak = streak
	return activity, nil
}
