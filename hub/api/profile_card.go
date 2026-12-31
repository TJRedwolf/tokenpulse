package api

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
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

type profileBreakdownCacheKey struct {
	appScope string
	ownerID  string
	tz       string
	day      string
	kind     string
	period   string
}

type profileCacheKey interface {
	comparable
	scope() string
	owner() string
}

func (k profileActivityCacheKey) scope() string  { return k.appScope }
func (k profileActivityCacheKey) owner() string  { return k.ownerID }
func (k profileBreakdownCacheKey) scope() string { return k.appScope }
func (k profileBreakdownCacheKey) owner() string { return k.ownerID }

type profileCacheEntry[V any] struct {
	value     V
	expiresAt time.Time
}

type profileCacheCall[V any] struct {
	done        chan struct{}
	invalidated bool
	value       V
	err         error
}

type profileCache[K profileCacheKey, V any] struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	entries    map[K]profileCacheEntry[V]
	inflight   map[K]*profileCacheCall[V]
}

var (
	defaultProfileActivityCache  = newProfileCache[profileActivityCacheKey, profileActivity](profileActivityCacheTTL, profileActivityCacheMax)
	defaultProfileBreakdownCache = newProfileCache[profileBreakdownCacheKey, profileBreakdown](profileActivityCacheTTL, profileActivityCacheMax)
)

func newProfileCache[K profileCacheKey, V any](ttl time.Duration, maxEntries int) *profileCache[K, V] {
	return &profileCache[K, V]{
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[K]profileCacheEntry[V]),
		inflight:   make(map[K]*profileCacheCall[V]),
	}
}

func profileCacheAppScope(app core.App) string {
	if app == nil {
		return ""
	}
	return fmt.Sprintf("%s|%p", app.DataDir(), app.ConcurrentDB())
}

func (c *profileCache[K, V]) getOrLoad(
	ctx context.Context,
	key K,
	loader func(context.Context) (V, error),
) (V, error) {
	if c == nil || c.ttl <= 0 || c.maxEntries <= 0 {
		return loader(ctx)
	}
	nowWall := time.Now()

	c.mu.Lock()
	if entry, ok := c.entries[key]; ok {
		if nowWall.Before(entry.expiresAt) {
			c.mu.Unlock()
			return entry.value, nil
		}
		delete(c.entries, key)
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.value, call.err
		case <-ctx.Done():
			var zero V
			return zero, ctx.Err()
		}
	}
	call := &profileCacheCall[V]{
		done: make(chan struct{}),
	}
	c.inflight[key] = call
	c.mu.Unlock()

	go func() {
		defer close(call.done)
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), profileActivityLoadTimeout)
		defer cancel()

		var (
			value V
			err   error
		)
		completed := false
		defer func() {
			if r := recover(); r != nil {
				call.err = fmt.Errorf("profile card load panic: %v", r)
			} else if !completed {
				call.err = fmt.Errorf("profile card load aborted")
			}
			c.mu.Lock()
			if c.inflight[key] == call {
				delete(c.inflight, key)
			}
			if completed && err == nil && !call.invalidated {
				c.storeLocked(key, value, time.Now())
			}
			c.mu.Unlock()
		}()

		value, err = loader(loadCtx)
		call.value = value
		call.err = err
		completed = true
	}()

	select {
	case <-call.done:
		return call.value, call.err
	case <-ctx.Done():
		var zero V
		return zero, ctx.Err()
	}
}

func (c *profileCache[K, V]) storeLocked(key K, value V, now time.Time) {
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		for k, entry := range c.entries {
			if !now.Before(entry.expiresAt) {
				delete(c.entries, k)
			}
		}
		for len(c.entries) >= c.maxEntries {
			var (
				oldestKey K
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
	c.entries[key] = profileCacheEntry[V]{
		value:     value,
		expiresAt: now.Add(c.ttl),
	}
}

func (c *profileCache[K, V]) invalidateOwner(app core.App, ownerID string) {
	if c == nil || ownerID == "" {
		return
	}
	scope := profileCacheAppScope(app)
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if k.scope() == scope && k.owner() == ownerID {
			delete(c.entries, k)
		}
	}
	for k, call := range c.inflight {
		if k.scope() == scope && k.owner() == ownerID {
			call.invalidated = true
			delete(c.inflight, k)
		}
	}
}

func (c *profileCache[K, V]) invalidateApp(app core.App) {
	if c == nil {
		return
	}
	scope := profileCacheAppScope(app)
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if k.scope() == scope {
			delete(c.entries, k)
		}
	}
	for k, call := range c.inflight {
		if k.scope() == scope {
			call.invalidated = true
			delete(c.inflight, k)
		}
	}
}

func invalidateProfileCachesOwner(app core.App, ownerID string) {
	defaultProfileActivityCache.invalidateOwner(app, ownerID)
	defaultProfileBreakdownCache.invalidateOwner(app, ownerID)
}

// InvalidateProfileCachesApp clears cached profile card payloads for the given app instance.
func InvalidateProfileCachesApp(app core.App) {
	invalidateProfileCachesApp(app)
}

func invalidateProfileCachesApp(app core.App) {
	defaultProfileActivityCache.invalidateApp(app)
	defaultProfileBreakdownCache.invalidateApp(app)
}

func invalidateProfileCacheAfterIngest(e *core.RequestEvent) error {
	err := e.Next()
	if err == nil {
		if dev := auth.DeviceFromEvent(e); dev != nil {
			invalidateProfileCachesOwner(e.App, dev.GetString("owner"))
		}
	}
	return err
}

func invalidateProfileCacheAfterDeviceDelete(e *core.RequestEvent) error {
	err := e.Next()
	if err == nil {
		invalidateProfileCachesApp(e.App)
	}
	return err
}

type profileActivity struct {
	firstDay         time.Time
	days             [profileWindowDays]int64
	totalTokens      int64
	inputTokens      int64
	outputTokens     int64
	cacheReadTokens  int64
	cacheWriteTokens int64
	totalCostUSD     float64
	costUnavailable  bool
	costPartial      bool
	activeDays       int
	currentStreak    int
	longestStreak    int
}

func (a profileActivity) cacheHitRate() (float64, bool) {
	denom := a.inputTokens + a.cacheReadTokens + a.cacheWriteTokens
	if denom <= 0 {
		return 0, false
	}
	return float64(a.cacheReadTokens) / float64(denom), true
}

func (a profileActivity) last30DaysTokens() int64 {
	var sum int64
	for _, v := range a.days[profileWindowDays-profileTrendDays:] {
		sum += v
	}
	return sum
}

type profileBreakdownItem struct {
	Name   string
	Tokens int64
	Other  bool
}

type profileBreakdown struct {
	endDate     time.Time
	totalTokens int64
	items       []profileBreakdownItem
}

func isValidProfileCardKind(kind string) bool {
	switch kind {
	case "overview", "stats", "heatmap", "tools", "models", "trend", "badge":
		return true
	default:
		return false
	}
}

func isValidProfileTheme(theme string) bool {
	return theme == "light" || theme == "dark" || theme == "auto"
}

func isValidProfileRange(period string) bool {
	return period == "all" || period == "365d" || period == "30d"
}

func isValidProfileBadgeMetric(metric string) bool {
	switch metric {
	case "tokens", "30d", "streak", "active":
		return true
	default:
		return false
	}
}

func parseProfileBoolParam(raw string) (bool, bool) {
	switch raw {
	case "1", "true":
		return true, true
	case "0", "false":
		return false, true
	default:
		return false, false
	}
}

func handleProfileCard(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(event *core.RequestEvent) error {
		headers := event.Response.Header()
		headers.Set("Cache-Control", "private, no-store")
		params, err := url.ParseQuery(event.Request.URL.RawQuery)
		if err != nil {
			return event.BadRequestError("Invalid profile card options.", nil)
		}
		for _, values := range params {
			if len(values) != 1 {
				return event.BadRequestError("Repeated profile card option.", nil)
			}
		}
		options := protocol.ProfileCardQuery{
			Kind:     params.Get("kind"),
			TimeZone: params.Get("tz"),
			Locale:   params.Get("locale"),
			Theme:    params.Get("theme"),
		}
		if !isValidProfileCardKind(options.Kind) ||
			!isValidProfileTheme(options.Theme) ||
			(options.Locale != "zh" && options.Locale != "en") ||
			options.TimeZone == "" || options.TimeZone == "Local" || len(options.TimeZone) > 64 {
			return event.BadRequestError("Invalid profile card options.", nil)
		}
		supportsRange := options.Kind == "tools" || options.Kind == "models" || options.Kind == "overview"
		supportsCost := options.Kind == "stats" || options.Kind == "overview"
		if supportsRange {
			options.Range = "all"
		}
		if options.Kind == "badge" {
			options.Metric = "tokens"
		}
		for key, values := range params {
			val := values[0]
			switch key {
			case "kind", "tz", "locale", "theme":
				// already validated above
			case "skin":
				if !isValidProfileSkin(val) {
					return event.BadRequestError("Invalid profile card skin.", nil)
				}
				options.Skin = val
			case "accent":
				normalized, ok := normalizeProfileAccent(val)
				if !ok {
					return event.BadRequestError("Invalid accent color.", nil)
				}
				options.Accent = normalized
			case "compact":
				parsed, ok := parseProfileBoolParam(val)
				if !ok {
					return event.BadRequestError("Invalid compact option.", nil)
				}
				options.Compact = parsed
			case "metric":
				if options.Kind != "badge" || !isValidProfileBadgeMetric(val) {
					return event.BadRequestError("Invalid badge metric.", nil)
				}
				options.Metric = val
			case "range":
				if !supportsRange || !isValidProfileRange(val) {
					return event.BadRequestError("Invalid profile card range.", nil)
				}
				options.Range = val
			case "show_cost":
				if !supportsCost {
					return event.BadRequestError("Invalid profile card option.", nil)
				}
				parsed, ok := parseProfileBoolParam(val)
				if !ok {
					return event.BadRequestError("Invalid show_cost option.", nil)
				}
				options.ShowCost = parsed
			case "hide_border":
				parsed, ok := parseProfileBoolParam(val)
				if !ok {
					return event.BadRequestError("Invalid hide_border option.", nil)
				}
				options.HideBorder = parsed
			case "bg":
				if val != "transparent" {
					return event.BadRequestError("Invalid bg option.", nil)
				}
				options.TransparentBg = true
			default:
				return event.BadRequestError("Invalid profile card options.", nil)
			}
		}
		return serveProfileCard(event, event.Auth.Id, options, pricingSvc, false)
	}
}

func loadProfileActivityCached(ctx context.Context, app core.App, pricingSvc *pricing.Service, ownerID, tz string, now time.Time, useCache bool) (profileActivity, error) {
	if !useCache {
		return queryProfileActivity(ctx, app, pricingSvc, ownerID, now)
	}
	key := profileActivityCacheKey{
		appScope: profileCacheAppScope(app),
		ownerID:  ownerID,
		tz:       tz,
		day:      now.Format(time.DateOnly),
	}
	return defaultProfileActivityCache.getOrLoad(ctx, key, func(loadCtx context.Context) (profileActivity, error) {
		return queryProfileActivity(loadCtx, app, pricingSvc, ownerID, now)
	})
}

func loadProfileBreakdownCached(ctx context.Context, app core.App, ownerID, tz, kind, period string, now time.Time, useCache bool) (profileBreakdown, error) {
	if !useCache {
		return queryProfileBreakdown(ctx, app, ownerID, kind, period, now)
	}
	key := profileBreakdownCacheKey{
		appScope: profileCacheAppScope(app),
		ownerID:  ownerID,
		tz:       tz,
		day:      now.Format(time.DateOnly),
		kind:     kind,
		period:   period,
	}
	return defaultProfileBreakdownCache.getOrLoad(ctx, key, func(loadCtx context.Context) (profileBreakdown, error) {
		return queryProfileBreakdown(loadCtx, app, ownerID, kind, period, now)
	})
}

func serveProfileCard(event *core.RequestEvent, ownerID string, options protocol.ProfileCardQuery, pricingSvc *pricing.Service, useCache bool) error {
	location, err := time.LoadLocation(options.TimeZone)
	if err != nil {
		return event.BadRequestError("Invalid IANA time zone.", nil)
	}
	now := time.Now().UTC().Truncate(time.Millisecond).Add(time.Millisecond).In(location)
	headers := event.Response.Header()
	headers.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	headers.Set("X-Content-Type-Options", "nosniff")

	ctx := event.Request.Context()
	switch options.Kind {
	case "tools", "models":
		if options.Range == "" {
			options.Range = "all"
		}
		breakdown, err := loadProfileBreakdownCached(ctx, event.App, ownerID, options.TimeZone, options.Kind, options.Range, now, useCache)
		if err != nil {
			return event.InternalServerError("Failed to load personal usage breakdown.", err)
		}
		return event.Blob(http.StatusOK, "image/svg+xml; charset=utf-8", renderProfileBreakdownCard(options, breakdown))
	case "overview":
		if options.Range == "" {
			options.Range = "all"
		}
		ovCtx, ovCancel := context.WithCancel(ctx)
		defer ovCancel()
		var (
			ovWG      sync.WaitGroup
			activity  profileActivity
			breakdown profileBreakdown
			actErr    error
			brkErr    error
		)
		ovWG.Add(2)
		go func() {
			defer ovWG.Done()
			var e error
			activity, e = loadProfileActivityCached(ovCtx, event.App, pricingSvc, ownerID, options.TimeZone, now, useCache)
			if e != nil {
				actErr = e
				ovCancel()
			}
		}()
		go func() {
			defer ovWG.Done()
			var e error
			breakdown, e = loadProfileBreakdownCached(ovCtx, event.App, ownerID, options.TimeZone, "tools", options.Range, now, useCache)
			if e != nil {
				brkErr = e
				ovCancel()
			}
		}()
		ovWG.Wait()
		if actErr != nil {
			return event.InternalServerError("Failed to load personal activity.", actErr)
		}
		if brkErr != nil {
			return event.InternalServerError("Failed to load personal usage breakdown.", brkErr)
		}
		return event.Blob(http.StatusOK, "image/svg+xml; charset=utf-8", renderProfileOverviewCard(options, activity, breakdown))
	case "badge":
		if options.Metric == "" {
			options.Metric = "tokens"
		}
		activity, err := loadProfileActivityCached(ctx, event.App, pricingSvc, ownerID, options.TimeZone, now, useCache)
		if err != nil {
			return event.InternalServerError("Failed to load personal activity.", err)
		}
		return event.Blob(http.StatusOK, "image/svg+xml; charset=utf-8", renderProfileBadgeCard(options, activity))
	default:
		activity, err := loadProfileActivityCached(ctx, event.App, pricingSvc, ownerID, options.TimeZone, now, useCache)
		if err != nil {
			return event.InternalServerError("Failed to load personal activity.", err)
		}
		return event.Blob(http.StatusOK, "image/svg+xml; charset=utf-8", renderProfileCard(options, activity))
	}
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

func profileRollupCoverage(ctx context.Context, reader dbx.Builder, ownerWhere string, ownerParams dbx.Params) (ready bool, archived bool, err error) {
	// Fast O(1) path via usage_table_stats: when global rollup_count == raw_count and cost matches,
	// no records have been archived and every raw record's cost matches rollups.
	var globalCountDelta int64
	var globalCostDelta float64
	err = reader.NewQuery(`SELECT rollup_count - raw_count, rollup_cost_usd - raw_cost_usd FROM usage_table_stats WHERE id = 1`).
		WithContext(ctx).Row(&globalCountDelta, &globalCostDelta)
	if err == nil && globalCountDelta == 0 && math.Abs(globalCostDelta) < 1e-6 {
		return true, false, nil
	}
	var countDelta int64
	var costDelta float64
	coverage := `SELECT
		(SELECT COALESCE(SUM(record_count), 0) FROM usage_hourly_rollups WHERE ` + ownerWhere + `)
		- (SELECT COUNT(*) FROM usage_records WHERE ` + ownerWhere + `),
		(SELECT COALESCE(SUM(cost_usd), 0) FROM usage_hourly_rollups WHERE ` + ownerWhere + `)
		- (SELECT COALESCE(SUM(cost_usd), 0) FROM usage_records WHERE ` + ownerWhere + `)`
	if err := reader.NewQuery(coverage).WithContext(ctx).Bind(ownerParams).Row(&countDelta, &costDelta); err != nil {
		return false, false, err
	}
	return countDelta > 0 || (countDelta == 0 && math.Abs(costDelta) < 1e-6), countDelta > 0, nil
}

func queryProfileActivity(ctx context.Context, app core.App, pricingSvc *pricing.Service, ownerID string, now time.Time) (profileActivity, error) {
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
	rollupsReady, archived, err := profileRollupCoverage(ctx, reader, ownerWhere, ownerParams)
	if err != nil {
		return profileActivity{}, err
	}
	where, params := buildRangeWhere(ownerWhere, ownerParams, time.Time{}, now)
	dayExpr, hourAligned := profileDayExpr(now, params)
	source := rawUsage
	if hourAligned && rollupsReady {
		source = historicalUsage
		params["current_hour"] = now.UTC().Truncate(time.Hour).Format(sqliteTimeLayout)
	} else if archived {
		source = usageWithRetainedTimes(ownerWhere)
	}
	query := fmt.Sprintf(`SELECT %s AS day,
		SUM(COALESCE(input_tokens, 0)) AS input_tokens,
		SUM(COALESCE(output_tokens, 0)) AS output_tokens,
		SUM(COALESCE(cache_read_tokens, 0)) AS cache_read_tokens,
		SUM(COALESCE(cache_write_tokens, 0)) AS cache_write_tokens,
		SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) +
			COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)) AS tokens,
		SUM(COALESCE(cost_usd, 0)) AS cost
		FROM %s WHERE %s GROUP BY day`, dayExpr, source, where)
	var rows []struct {
		Day              string  `db:"day"`
		InputTokens      int64   `db:"input_tokens"`
		OutputTokens     int64   `db:"output_tokens"`
		CacheReadTokens  int64   `db:"cache_read_tokens"`
		CacheWriteTokens int64   `db:"cache_write_tokens"`
		Tokens           int64   `db:"tokens"`
		Cost             float64 `db:"cost"`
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
		activity.inputTokens += row.InputTokens
		activity.outputTokens += row.OutputTokens
		activity.cacheReadTokens += row.CacheReadTokens
		activity.cacheWriteTokens += row.CacheWriteTokens
		if row.Cost > 0 {
			activity.totalCostUSD += row.Cost
		}
		byDay[row.Day] = row.Tokens
	}
	if activity.totalTokens > 0 {
		var adjustment costAdjustment
		if archived {
			// Match the totals above: historicalUsage reads the current hour
			// from raw records only. Archived usage is already in the totals.
			_, end := (analyticsWindow{to: now}).enclosingHours()
			if source == historicalUsage {
				end = now.UTC().Truncate(time.Hour)
			}
			ownerParams["end_hour"] = end.Format(rollupHourLayout)
			archiveQuery := `SELECT COALESCE(SUM(archived_free_tokens), 0),
				COALESCE(MAX(archived_unpriced_tokens), 0) > 0
				FROM usage_hourly_rollups WHERE ` + ownerWhere + ` AND bucket_hour < {:end_hour}
				AND (archived_free_tokens > 0 OR archived_unpriced_tokens > 0)`
			if err := reader.NewQuery(archiveQuery).WithContext(ctx).Bind(ownerParams).
				Row(&adjustment.knownZeroTokens, &adjustment.unpriced); err != nil {
				return profileActivity{}, err
			}
		}
		if pricingSvc != nil {
			var fbRows []struct {
				Model            string `db:"model"`
				InputTokens      int64  `db:"input_tokens"`
				OutputTokens     int64  `db:"output_tokens"`
				CacheReadTokens  int64  `db:"cache_read_tokens"`
				CacheWriteTokens int64  `db:"cache_write_tokens"`
			}
			fbQuery := `SELECT
				CASE WHEN model = '' THEN 'unknown' ELSE model END AS model,
				COALESCE(SUM(input_tokens), 0) AS input_tokens,
				COALESCE(SUM(output_tokens), 0) AS output_tokens,
				COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
				COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens
				FROM usage_records
				WHERE ` + where + ` AND cost_usd <= 0
				GROUP BY model`
			if err := reader.NewQuery(fbQuery).WithContext(ctx).Bind(params).All(&fbRows); err != nil {
				return profileActivity{}, err
			}
			for _, row := range fbRows {
				tokens := row.InputTokens + row.OutputTokens + row.CacheReadTokens + row.CacheWriteTokens
				cost, quoted := pricingSvc.CalculateCostQuoted(row.Model, row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens)
				adjustment.amount += cost
				if quoted {
					adjustment.knownZeroTokens += tokens
				} else if cost == 0 && tokens > 0 {
					adjustment.unpriced = true
				}
			}
		}
		activity.totalCostUSD, activity.costUnavailable, activity.costPartial = adjustment.apply(activity.totalCostUSD, activity.totalTokens, archived)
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

func queryProfileBreakdown(ctx context.Context, app core.App, ownerID, kind, period string, now time.Time) (profileBreakdown, error) {
	col := "tool"
	if kind == "models" {
		col = "model"
	}

	reader := app.ConcurrentDB()
	if database, ok := reader.(*dbx.DB); ok {
		snapshot, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return profileBreakdown{}, err
		}
		defer snapshot.Rollback()
		reader = snapshot
	}

	ownerWhere, ownerParams := buildVisibilityWhere(false, []string{ownerID})
	rollupsReady, archived, err := profileRollupCoverage(ctx, reader, ownerWhere, ownerParams)
	if err != nil {
		return profileBreakdown{}, err
	}

	year, month, day := now.Date()
	todayLocal := time.Date(year, month, day, 0, 0, 0, 0, now.Location())
	var fromTime time.Time
	switch period {
	case "30d":
		fromTime = todayLocal.AddDate(0, 0, -29)
	case "365d":
		fromTime = todayLocal.AddDate(0, 0, 1-profileWindowDays)
	default:
		fromTime = time.Time{}
	}

	where, params := buildRangeWhere(ownerWhere, ownerParams, fromTime, now)
	source := rawUsage
	if fromTime.IsZero() {
		if rollupsReady {
			source = historicalUsage
			params["current_hour"] = now.UTC().Truncate(time.Hour).Format(sqliteTimeLayout)
		}
	} else if rollupsReady && fromTime.Equal(fromTime.UTC().Truncate(time.Hour)) {
		source = historicalUsageSince
		params["current_hour"] = now.UTC().Truncate(time.Hour).Format(sqliteTimeLayout)
		params["first_hour"] = fromTime.UTC().Format(rollupHourLayout)
	} else if archived {
		source = usageWithRetainedTimes(ownerWhere)
	}

	query := fmt.Sprintf(`SELECT COALESCE(NULLIF(TRIM(%s), ''), 'unknown') AS name,
		SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) +
			COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)) AS tokens
		FROM %s WHERE %s GROUP BY name`,
		col, source, where)
	if kind != "models" {
		query += " HAVING tokens > 0 ORDER BY tokens DESC, name ASC"
	}
	type breakdownRow struct {
		Name   string `db:"name"`
		Tokens int64  `db:"tokens"`
	}
	var rows []breakdownRow
	if err := reader.NewQuery(query).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return profileBreakdown{}, err
	}
	if kind == "models" {
		items := make([]protocol.BreakdownItem, len(rows))
		for i, row := range rows {
			items[i] = protocol.BreakdownItem{Key: row.Name, TotalTokens: row.Tokens}
		}
		rows = rows[:0]
		for _, item := range mergeModelBreakdown(items) {
			if item.TotalTokens > 0 {
				rows = append(rows, breakdownRow{Name: item.Key, Tokens: item.TotalTokens})
			}
		}
	}

	result := profileBreakdown{
		endDate: time.Date(year, month, day, 0, 0, 0, 0, time.UTC),
	}
	for _, row := range rows {
		result.totalTokens += row.Tokens
	}
	if len(rows) <= 6 {
		result.items = make([]profileBreakdownItem, 0, len(rows))
		for _, row := range rows {
			result.items = append(result.items, profileBreakdownItem{Name: row.Name, Tokens: row.Tokens})
		}
		return result, nil
	}
	result.items = make([]profileBreakdownItem, 0, 6)
	for _, row := range rows[:5] {
		result.items = append(result.items, profileBreakdownItem{Name: row.Name, Tokens: row.Tokens})
	}
	var otherTokens int64
	for _, row := range rows[5:] {
		otherTokens += row.Tokens
	}
	if otherTokens > 0 {
		result.items = append(result.items, profileBreakdownItem{Tokens: otherTokens, Other: true})
	}
	return result, nil
}
