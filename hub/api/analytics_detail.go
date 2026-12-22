package api

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
)

const (
	projectLimit        = 100
	sessionLimit        = 20
	maxSelectedProjects = 32
	validProjectSQL     = `(length(CAST(project_hash AS BLOB)) = 16 AND length(project_hash) = 16 AND project_hash NOT GLOB '*[^0-9a-f]*')`
	projectKeySQL       = `CASE WHEN ` + validProjectSQL + ` THEN project_hash ELSE 'unknown' END`
	validSessionSQL     = `(length(CAST(session_hash AS BLOB)) = 16 AND length(session_hash) = 16 AND session_hash NOT GLOB '*[^0-9a-f]*')`
	usageTokensSQL      = `COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)`
)

var detailHash = regexp.MustCompile(`^[0-9a-f]{16}$`)

type detailFilter struct {
	projects []string
	unknown  bool
	session  string
}

func parseDetailFilter(query url.Values) (detailFilter, error) {
	var filter detailFilter
	if len(query["project"]) > 1 || len(query["session"]) > 1 {
		return filter, fmt.Errorf("duplicate detail filter")
	}
	if query.Has("project") {
		value := query.Get("project")
		if value == "unknown" {
			filter.unknown = true
		} else {
			filter.projects = strings.SplitN(value, ",", maxSelectedProjects+1)
			if len(filter.projects) > maxSelectedProjects {
				return filter, fmt.Errorf("too many projects")
			}
			for _, hash := range filter.projects {
				if !detailHash.MatchString(hash) {
					return filter, fmt.Errorf("invalid project hash")
				}
			}
		}
	}
	if query.Has("session") {
		filter.session = query.Get("session")
		devices, devErr := parseDimensionQueryParam(query, "device")
		tools, toolErr := parseDimensionQueryParam(query, "tool")
		if !detailHash.MatchString(filter.session) || devErr != nil || toolErr != nil || len(devices) != 1 || len(tools) != 1 {
			return filter, fmt.Errorf("a session requires a hash, single device and single tool")
		}
	}
	return filter, nil
}

func (filter detailFilter) active() bool {
	return filter.unknown || len(filter.projects) != 0 || filter.session != ""
}

func (filter detailFilter) retainedScope(scope analyticsScope) analyticsScope {
	scope.archived = false
	scope.params = cloneParams(scope.params)
	if filter.unknown {
		scope.where += ` AND NOT COALESCE(` + validProjectSQL + `, 0)`
	} else if len(filter.projects) > 0 {
		scope.where += ` AND project_hash != '' AND ` + buildInClause("project_hash", filter.projects, "project", scope.params)
	}
	if filter.session != "" {
		scope.where += ` AND session_hash != '' AND session_hash = {:session}`
		scope.params["session"] = filter.session
	}
	return scope
}

func (scope analyticsScope) addUsageDetails(ctx context.Context, base analyticsScope, current analyticsWindow, prior *analyticsWindow, response *protocol.AnalyticsResponse) error {
	detail := &protocol.UsageDetail{Archived: response.Period.Approximate}
	response.Detail = detail
	var err error
	retainedOnly := base.archived && !scope.archived
	if retainedOnly {
		detail.Archived, err = base.hasArchiveIn(ctx, current)
		if err != nil {
			return err
		}
		if prior != nil {
			detail.PreviousArchived, err = base.hasArchiveIn(ctx, *prior)
			if err != nil {
				return err
			}
		}
	}

	needSessions := scope.rankings && response.KPI.RecordCount > 0 && scope.rhythm
	if scope.rankings && response.KPI.RecordCount > 0 {
		projects := response.ByProject
		limit := projectLimit
		if len(projects) != 0 && projects[0].Key == "unknown" {
			limit++
		}
		detail.ProjectsTruncated = len(projects) > limit
		projects = projects[:min(len(projects), limit)]
		for index, project := range projects {
			if project.Key != "unknown" {
				projects[index].Label = "proj:" + project.Key[:8]
			}
		}
		sort.Slice(projects, func(left, right int) bool {
			if projects[left].TotalTokens == projects[right].TotalTokens {
				return projects[left].Key < projects[right].Key
			}
			return projects[left].TotalTokens > projects[right].TotalTokens
		})
		response.ByProject = projects
	}

	// Execute independent pricing coverage and session queries concurrently.
	qCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg            sync.WaitGroup
		errMu         sync.Mutex
		firstErr      error
		curCoverage   *protocol.PricingCoverage
		priorCoverage *protocol.PricingCoverage
		sessions      []protocol.SessionUsage
		sessDetail    protocol.UsageDetail
	)
	setErr := func(e error) {
		if e == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = e
			cancel()
		}
		errMu.Unlock()
	}

	if prior != nil {
		priorScope := scope
		priorScope.archived = response.Previous.Period.Approximate
		wg.Add(1)
		go func() {
			defer wg.Done()
			cov, e := priorScope.queryPricingCoverage(qCtx, *prior, response.Previous.KPI.TotalTokens)
			if e != nil {
				setErr(e)
				return
			}
			priorCoverage = cov
		}()
	}

	curScope := scope
	curScope.archived = response.Period.Approximate
	wg.Add(1)
	go func() {
		defer wg.Done()
		cov, e := curScope.queryPricingCoverage(qCtx, current, response.KPI.TotalTokens)
		if e != nil {
			setErr(e)
			return
		}
		curCoverage = cov
	}()

	if needSessions {
		where, params := buildRangeWhere(curScope.where, curScope.params, current.from, current.to)
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, e := curScope.querySessions(qCtx, where, params, &sessDetail)
			if e != nil {
				setErr(e)
				return
			}
			sessions = rows
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if prior != nil {
		response.Previous.PricingCoverage = priorCoverage
		if retainedOnly && (detail.Archived || detail.PreviousArchived) {
			response.Previous.Available = false
		}
	}
	response.PricingCoverage = curCoverage
	if needSessions {
		detail.FirstAt = sessDetail.FirstAt
		detail.LastAt = sessDetail.LastAt
		detail.UnidentifiedSessionTokens = sessDetail.UnidentifiedSessionTokens
		detail.SessionsTruncated = sessDetail.SessionsTruncated
		response.BySession = sessions
	}
	return nil
}

func (scope analyticsScope) querySessions(ctx context.Context, where string, params dbx.Params, detail *protocol.UsageDetail) ([]protocol.SessionUsage, error) {
	const bounds = `COALESCE(strftime('%Y-%m-%dT%H:%M:%fZ', MIN(recorded_at)), '') AS first_at,
		COALESCE(strftime('%Y-%m-%dT%H:%M:%fZ', MAX(recorded_at)), '') AS last_at`
	summary := `SELECT ` + bounds + `, COALESCE(SUM(CASE WHEN ` + validSessionSQL + ` THEN 0 ELSE ` + usageTokensSQL + ` END), 0)
		FROM usage_records WHERE ` + where
	if err := scope.app.DB().NewQuery(summary).WithContext(ctx).Bind(params).Row(&detail.FirstAt, &detail.LastAt, &detail.UnidentifiedSessionTokens); err != nil {
		return nil, err
	}
	query := `SELECT session_hash AS key, device AS device_id, tool, SUM(` + usageTokensSQL + `) AS total_tokens,
		COUNT(*) AS record_count, ` + bounds + `
		FROM usage_records WHERE ` + where + ` AND session_hash != '' AND ` + validSessionSQL + `
		GROUP BY device, tool, session_hash
		ORDER BY total_tokens DESC, session_hash, device, tool LIMIT {:session_limit}`
	params["session_limit"] = sessionLimit + 1
	var rows []protocol.SessionUsage
	if err := scope.app.DB().NewQuery(query).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	detail.SessionsTruncated = len(rows) > sessionLimit
	return rows[:min(len(rows), sessionLimit)], nil
}
