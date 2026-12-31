package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func cloneParams(src dbx.Params) dbx.Params {
	dst := make(dbx.Params, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func buildInClause(col string, ids []string, prefix string, params dbx.Params) string {
	if len(ids) == 0 {
		return "1=0"
	}
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		key := fmt.Sprintf("%s_%d", prefix, i)
		placeholders[i] = "{:" + key + "}"
		params[key] = id
	}
	return fmt.Sprintf("%s IN (%s)", col, strings.Join(placeholders, ", "))
}

func buildVisibilityWhere(isAll bool, visibleOwners []string) (string, dbx.Params) {
	params := dbx.Params{}
	if isAll {
		return "1=1", params
	}
	return buildInClause("owner", visibleOwners, "vis_owner", params), params
}

func addStringFilterClause(clauses []string, col string, values []string, paramPrefix string, params dbx.Params) []string {
	if len(values) == 1 {
		params[paramPrefix] = values[0]
		return append(clauses, fmt.Sprintf("%s = {:%s}", col, paramPrefix))
	}
	if len(values) > 1 {
		return append(clauses, buildInClause(col, values, paramPrefix, params))
	}
	return clauses
}

func buildDimensionWhere(visWhere string, visParams dbx.Params, ownerFilters, deviceFilters, toolFilters, modelFilters, groupDeviceIDs, groupOwnerIDs, tagDeviceIDs []string) (string, dbx.Params) {
	params := cloneParams(visParams)
	clauses := []string{visWhere}
	clauses = addStringFilterClause(clauses, "owner", ownerFilters, "owner_filter", params)
	clauses = addStringFilterClause(clauses, "device", deviceFilters, "device_filter", params)
	clauses = addStringFilterClause(clauses, "tool", toolFilters, "tool_filter", params)
	clauses = addStringFilterClause(clauses, "model", modelFilters, "model_filter", params)
	if len(groupDeviceIDs) > 0 && len(groupOwnerIDs) > 0 {
		devIn := buildInClause("device", groupDeviceIDs, "grp_dev", params)
		ownIn := buildInClause("owner", groupOwnerIDs, "grp_own", params)
		clauses = append(clauses, fmt.Sprintf("(%s OR %s)", devIn, ownIn))
	} else if len(groupDeviceIDs) > 0 {
		clauses = append(clauses, buildInClause("device", groupDeviceIDs, "grp_dev", params))
	} else if len(groupOwnerIDs) > 0 {
		clauses = append(clauses, buildInClause("owner", groupOwnerIDs, "grp_own", params))
	}
	if len(tagDeviceIDs) > 0 {
		clauses = append(clauses, buildInClause("device", tagDeviceIDs, "tag_dev", params))
	}
	return strings.Join(clauses, " AND "), params
}

const sqliteTimeLayout = "2006-01-02 15:04:05.000Z"

const rollupHourLayout = "2006-01-02 15:04:05Z"

func buildRangeWhere(dimWhere string, dimParams dbx.Params, fromTime, toTime time.Time) (string, dbx.Params) {
	params := cloneParams(dimParams)
	clauses := []string{dimWhere}
	if !fromTime.IsZero() {
		clauses = append(clauses, "recorded_at >= {:from_time}")
		params["from_time"] = fromTime.UTC().Format(sqliteTimeLayout)
	}
	if !toTime.IsZero() {
		clauses = append(clauses, "recorded_at < {:to_time}")
		params["to_time"] = toTime.UTC().Format(sqliteTimeLayout)
	}
	return strings.Join(clauses, " AND "), params
}

func queryDistinctField(ctx context.Context, app core.App, field, where string, params dbx.Params, hasArchive bool) ([]string, error) {
	switch field {
	case "tool", "model":
	default:
		return nil, fmt.Errorf("unsupported distinct field %q", field)
	}
	type row struct {
		Val string `db:"val"`
	}
	var rows []row
	source := "usage_records"
	if hasArchive {
		source = "usage_hourly_rollups"
	}
	// Keep empty tools and models as raw values for the "unknown" filter.
	q := fmt.Sprintf("SELECT DISTINCT %s AS val FROM %s WHERE %s ORDER BY %s ASC", field, source, where, field)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Val)
	}
	return out, nil
}

const rawUsage = `(SELECT *, 1 AS record_count FROM usage_records)`

const historicalRollups = `(
	SELECT substr(bucket_hour, 1, 19) || '.000Z' AS recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, record_count
	FROM usage_hourly_rollups WHERE bucket_hour < substr({:current_hour}, 1, 19) || 'Z'`

const currentHourUsage = `
	UNION ALL
	SELECT recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, 1
	FROM usage_records WHERE recorded_at >= substr({:current_hour}, 1, 19) || '.000Z'
)`

const historicalUsage = historicalRollups + currentHourUsage

const historicalUsageSince = historicalRollups + ` AND bucket_hour >= {:first_hour}` + currentHourUsage

const historicalUsageSpliced = `(
	SELECT recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, 1 AS record_count
	FROM usage_records WHERE recorded_at >= {:splice_from} AND recorded_at < {:first_hour_ts}
	UNION ALL
	SELECT substr(bucket_hour, 1, 19) || '.000Z' AS recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, record_count
	FROM usage_hourly_rollups WHERE bucket_hour >= {:first_hour} AND bucket_hour < substr({:current_hour}, 1, 19) || 'Z'
	UNION ALL
	SELECT recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, 1 AS record_count
	FROM usage_records WHERE recorded_at >= substr({:current_hour}, 1, 19) || '.000Z'
)`

// Period query helpers accept core.App and read through DB(). Keep all their
// reads on the same transaction without reserving PocketBase's writer.
type periodSnapshotApp struct {
	core.App
	tx *dbx.Tx
}

func (app periodSnapshotApp) DB() dbx.Builder           { return app.tx }
func (app periodSnapshotApp) ConcurrentDB() dbx.Builder { return app.tx }

func (scope analyticsScope) hasArchiveIn(ctx context.Context, window analyticsWindow) (bool, error) {
	if !scope.archived || !window.from.Before(window.to) {
		return false, nil
	}
	first, end := window.enclosingHours()
	where, params := buildRangeWhere(scope.where, scope.params, first, end)
	params["first_bucket"] = first.Format(rollupHourLayout)
	params["end_bucket"] = end.Format(rollupHourLayout)
	query := `SELECT (SELECT COALESCE(SUM(record_count), 0) FROM usage_hourly_rollups WHERE ` + scope.where + `
		AND bucket_hour >= {:first_bucket} AND bucket_hour < {:end_bucket})
		> (SELECT COUNT(*) FROM usage_records WHERE ` + where + `)`
	var found bool
	err := scope.app.DB().NewQuery(query).WithContext(ctx).Bind(params).Row(&found)
	return found, err
}

func (scope analyticsScope) periodSource(window analyticsWindow, params dbx.Params, useRollups bool) string {
	endHour := window.to.UTC().Truncate(time.Hour)
	if useRollups && window.from.IsZero() && (window.to.Equal(endHour) || window.to.Equal(scope.now)) {
		params["current_hour"] = endHour.Format(sqliteTimeLayout)
		return historicalUsage
	}
	if useRollups && !window.from.IsZero() {
		fromUTC := window.from.UTC()
		firstHour := fromUTC.Truncate(time.Hour)
		if fromUTC.Equal(firstHour) {
			if window.to.Equal(endHour) || window.to.Equal(scope.now) || !scope.archived {
				if firstHour.Before(endHour) {
					params["current_hour"] = endHour.Format(sqliteTimeLayout)
					params["first_hour"] = firstHour.Format(rollupHourLayout)
					return historicalUsageSince
				}
			}
		} else if !scope.archived {
			// Splice non-hour-aligned rolling windows: partial leading hour (raw) + interior complete hours (rollups) + trailing hour (raw).
			nextHour := firstHour.Add(time.Hour)
			if nextHour.Before(endHour) {
				params["splice_from"] = fromUTC.Format(sqliteTimeLayout)
				params["first_hour_ts"] = nextHour.Format(sqliteTimeLayout)
				params["first_hour"] = nextHour.Format(rollupHourLayout)
				params["current_hour"] = endHour.Format(sqliteTimeLayout)
				return historicalUsageSpliced
			}
		}
	}
	return scope.usageSource(window, params)
}

func (scope analyticsScope) usageSource(window analyticsWindow, params dbx.Params) string {
	if !scope.archived {
		return rawUsage
	}
	if window.from.IsZero() {
		return usageWithRetainedTimes(scope.where)
	}
	first, end := window.enclosingHours()
	params["first_hour"] = first.Format(rollupHourLayout)
	params["end_hour"] = end.Format(rollupHourLayout)
	return retainedUsageSQL(scope.where,
		` AND recorded_at >= substr({:first_hour}, 1, 19) || '.000Z' AND recorded_at < substr({:end_hour}, 1, 19) || '.000Z'`,
		` AND bucket_hour >= {:first_hour} AND bucket_hour < {:end_hour}`)
}

func usageWithRetainedTimes(dimWhere string) string {
	return retainedUsageSQL(dimWhere, "", "")
}

func retainedUsageSQL(dimWhere, recordWindow, rollupWindow string) string {
	return `(
		WITH retained AS (
			SELECT substr(recorded_at, 1, 13) || ':00:00Z' AS bucket_hour, owner, device, tool, model,
				SUM(input_tokens) AS input_tokens, SUM(output_tokens) AS output_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(cache_write_tokens) AS cache_write_tokens,
				SUM(cost_usd) AS cost_usd, COUNT(*) AS record_count
			FROM usage_records WHERE (` + dimWhere + `)` + recordWindow + `
			GROUP BY bucket_hour, owner, device, tool, model
		)
		SELECT recorded_at, owner, device, tool, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_usd, 1 AS record_count
		FROM usage_records WHERE (` + dimWhere + `)` + recordWindow + `
		UNION ALL
		SELECT substr(bucket_hour, 1, 19) || '.000Z', owner, device, tool, model,
			totals.input_tokens - COALESCE(retained.input_tokens, 0),
			totals.output_tokens - COALESCE(retained.output_tokens, 0),
			totals.cache_read_tokens - COALESCE(retained.cache_read_tokens, 0),
			totals.cache_write_tokens - COALESCE(retained.cache_write_tokens, 0),
			MAX(0, totals.cost_usd - COALESCE(retained.cost_usd, 0)),
			totals.record_count - COALESCE(retained.record_count, 0)
		FROM (
			SELECT bucket_hour, owner, device, tool, model, input_tokens, output_tokens,
				cache_read_tokens, cache_write_tokens, cost_usd, record_count
			FROM usage_hourly_rollups WHERE (` + dimWhere + `)` + rollupWindow + `
		) AS totals LEFT JOIN retained USING (bucket_hour, owner, device, tool, model)
		WHERE totals.record_count > COALESCE(retained.record_count, 0)
	)`
}

func rollupCoverage(ctx context.Context, app core.App) (ready, archived bool, err error) {
	var countDelta int64
	var costDelta float64
	err = app.DB().NewQuery(`SELECT rollup_count - raw_count, rollup_cost_usd - raw_cost_usd
		FROM usage_table_stats WHERE id = 1`).
		WithContext(ctx).Row(&countDelta, &costDelta)
	if errors.Is(err, sql.ErrNoRows) {
		err = app.DB().NewQuery(`SELECT rollups.total - raw.total, rollups.cost - raw.cost FROM
			(SELECT COALESCE(SUM(record_count), 0) AS total, COALESCE(SUM(cost_usd), 0) AS cost FROM usage_hourly_rollups) AS rollups,
			(SELECT COUNT(*) AS total, COALESCE(SUM(cost_usd), 0) AS cost FROM usage_records) AS raw`).
			WithContext(ctx).Row(&countDelta, &costDelta)
	}
	if err != nil {
		return false, false, err
	}
	return countDelta > 0 || (countDelta == 0 && math.Abs(costDelta) < 1e-6), countDelta > 0, nil
}

func queryEarliestRecordedAt(ctx context.Context, app core.App, source, rangeWhere string, rangeParams dbx.Params) (time.Time, error) {
	var row struct {
		MinAt sql.NullString `db:"min_at"`
	}
	q := fmt.Sprintf("SELECT MIN(recorded_at) AS min_at FROM %s WHERE %s", source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).One(&row); err != nil {
		return time.Time{}, err
	}
	if !row.MinAt.Valid || row.MinAt.String == "" {
		return time.Time{}, nil
	}
	return parseSQLiteTime(row.MinAt.String)
}

func parseSQLiteTime(raw string) (time.Time, error) {
	formats := []string{
		"2006-01-02 15:04:05.000Z",
		"2006-01-02 15:04:05Z",
		"2006-01-02 15:04:05",
		time.RFC3339Nano,
		time.RFC3339,
	}
	for _, layout := range formats {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized recorded_at timestamp: %q", raw)
}
