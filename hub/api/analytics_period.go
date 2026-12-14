package api

import (
	"fmt"
	"net/url"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type analyticsWindow struct {
	from, to time.Time
	location *time.Location
	hourly   bool
}

func (window analyticsWindow) enclosingHours() (time.Time, time.Time) {
	first := window.from.UTC().Truncate(time.Hour)
	end := window.to.UTC().Add(-time.Millisecond).Truncate(time.Hour).Add(time.Hour)
	return first, end
}

func (window analyticsWindow) metadata() protocol.AnalyticsPeriod {
	period := protocol.AnalyticsPeriod{
		To: window.to.UTC().Format(time.RFC3339Nano), TZ: window.location.String(), Bucket: "day",
	}
	if !window.from.IsZero() {
		period.From = window.from.UTC().Format(time.RFC3339Nano)
	}
	if window.hourly {
		period.Bucket = "hour"
	}
	return period
}

func analyticsLocation(query url.Values) (*time.Location, error) {
	name := strings.TrimSpace(query.Get("tz"))
	if name == "" {
		minutes := parseTZOffsetMinutes(query.Get("tz_offset"))
		if minutes == 0 {
			return time.UTC, nil
		}
		return time.FixedZone(fmt.Sprintf("UTC%+dmin", minutes), minutes*60), nil
	}
	if name == "Local" || len(name) > 100 || strings.ContainsAny(name, ".\\") || strings.HasPrefix(name, "/") {
		return nil, fmt.Errorf("invalid timezone")
	}
	return time.LoadLocation(name)
}

func calendarRange(name string) bool {
	switch name {
	case "today", "yesterday", "this_week", "last_week", "this_month", "last_month", "custom":
		return true
	}
	return false
}

func calendarDay(local time.Time) time.Time {
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

func localTimeOn(day, clock time.Time, location *time.Location) time.Time {
	wall := time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), clock.Second(), clock.Nanosecond(), time.UTC)
	for cursor := wall.Add(-24 * time.Hour); ; {
		local := cursor.In(location)
		_, offset := local.Zone()
		_, end := local.ZoneBounds()
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		if candidate.Before(cursor) {
			return cursor
		}
		if end.IsZero() || candidate.Before(end) || !end.After(cursor) {
			return candidate
		}
		cursor = end.UTC()
	}
}

func (window analyticsWindow) zonedCaseSQL(exprFor func(shifted string, zoneStart time.Time, offset int) string) (string, bool) {
	start := window.from
	if start.IsZero() {
		start = time.Unix(0, 0).UTC()
	}
	var pieces strings.Builder
	wholeHours := true
	for cursor := start; ; {
		local := cursor.In(window.location)
		_, offset := local.Zone()
		zoneStart, zoneEnd := local.ZoneBounds()
		wholeHours = wholeHours && offset%3600 == 0
		shifted := "recorded_at"
		if offset != 0 {
			shifted = fmt.Sprintf("datetime(recorded_at, '%+d seconds')", offset)
		}
		expression := exprFor(shifted, zoneStart, offset)
		if zoneEnd.IsZero() || window.to.IsZero() || !zoneEnd.Before(window.to) || !zoneEnd.After(cursor) {
			if pieces.Len() == 0 {
				return expression, wholeHours
			}
			return "CASE " + pieces.String() + "ELSE " + expression + " END", wholeHours
		}
		fmt.Fprintf(&pieces, "WHEN recorded_at < '%s' THEN %s ", zoneEnd.UTC().Format(sqliteTimeLayout), expression)
		cursor = zoneEnd.UTC()
	}
}

func (window analyticsWindow) bucketSQL() (string, bool) {
	return window.zonedCaseSQL(func(shifted string, zoneStart time.Time, offset int) string {
		if !window.hourly {
			return "substr(" + shifted + ", 1, 10)"
		}
		expression := fmt.Sprintf("strftime('%%Y-%%m-%%dT%%H:%%MZ', substr(%s, 1, 13) || ':00:00', '%+d seconds')", shifted, -offset)
		if !zoneStart.IsZero() && zoneStart.Minute() != 0 {
			expression = fmt.Sprintf("MAX('%s', %s)", zoneStart.UTC().Format("2006-01-02T15:04Z"), expression)
		}
		return expression
	})
}

func (window analyticsWindow) rhythmSlotSQL() (string, bool) {
	return window.zonedCaseSQL(func(shifted string, _ time.Time, _ int) string {
		return fmt.Sprintf("((CAST(strftime('%%w', %s) AS INTEGER) + 6) %% 7) * 24 + CAST(strftime('%%H', %s) AS INTEGER)", shifted, shifted)
	})
}

func resolveAnalyticsPeriods(query url.Values, now time.Time) (analyticsWindow, *analyticsWindow, error) {
	location, err := analyticsLocation(query)
	if err != nil {
		return analyticsWindow{}, nil, err
	}
	name := strings.TrimSpace(query.Get("range"))
	from, to := strings.TrimSpace(query.Get("from")), strings.TrimSpace(query.Get("to"))
	compare := query.Get("compare")
	if compare != "" && (compare != "previous" || name == "all") {
		return analyticsWindow{}, nil, fmt.Errorf("invalid comparison")
	}
	now = now.UTC().Truncate(time.Millisecond)
	current := analyticsWindow{location: location}
	prior := analyticsWindow{location: location}
	if calendarRange(name) {
		if name != "custom" && (from != "" || to != "") {
			return current, nil, fmt.Errorf("unexpected date with preset")
		}
		current, prior, err = calendarWindows(name, from, to, now.In(location))
		if err != nil {
			return current, nil, err
		}
	} else {
		current.from, current.to, err = resolveTimeWindow(name, from, to, now)
		if err != nil {
			return current, nil, err
		}
		if to != "" {
			current.to = current.to.Truncate(time.Millisecond).Add(time.Millisecond)
			if current.to.Year() > 9999 {
				return current, nil, fmt.Errorf("end date exceeds timestamp precision")
			}
		}
		current.hourly = !current.from.IsZero() && current.to.Sub(current.from) <= 48*time.Hour
		if compare != "" && (current.from.IsZero() || from != "" || to != "") {
			return current, nil, fmt.Errorf("use range=custom for date comparisons")
		}
		prior.to = current.from
		prior.from = current.from.Add(-current.to.Sub(current.from))
		prior.hourly = current.hourly
	}
	if compare == "" {
		return current, nil, nil
	}
	return current, &prior, nil
}

func calendarWindows(name, from, to string, now time.Time) (analyticsWindow, analyticsWindow, error) {
	location := now.Location()
	today := calendarDay(now)
	start, end := today, today
	var previousStart time.Time
	partial := false
	hourly := false
	switch name {
	case "today", "yesterday":
		hourly = true
		partial = name == "today"
		if !partial {
			start = start.AddDate(0, 0, -1)
		}
		previousStart = start.AddDate(0, 0, -1)
	case "this_week", "last_week":
		end = today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
		start = end
		partial = name == "this_week"
		if !partial {
			start = end.AddDate(0, 0, -7)
		}
		previousStart = start.AddDate(0, 0, -7)
	case "this_month", "last_month":
		end = today.AddDate(0, 0, 1-today.Day())
		start = end
		partial = name == "this_month"
		if !partial {
			start = end.AddDate(0, -1, 0)
		}
		previousStart = start.AddDate(0, -1, 0)
	case "custom":
		first, firstErr := time.Parse(time.DateOnly, from)
		last, lastErr := time.Parse(time.DateOnly, to)
		if firstErr != nil || lastErr != nil || first.Year() < 1970 || first.After(last) || last.After(today) {
			return analyticsWindow{}, analyticsWindow{}, fmt.Errorf("invalid custom dates")
		}
		start, end = first, last.AddDate(0, 0, 1)
		days := int(end.Sub(start) / (24 * time.Hour))
		previousStart = start.AddDate(0, 0, -days)
		partial, hourly = last.Equal(today), days <= 2
	}
	current := analyticsWindow{location: location, hourly: hourly, from: localTimeOn(start, start, location), to: localTimeOn(end, end, location)}
	prior := analyticsWindow{location: location, hourly: hourly, from: localTimeOn(previousStart, previousStart, location), to: current.from}
	if partial {
		current.to = now.UTC()
		progress := previousStart.Add(today.Sub(start))
		if progress.Before(start) {
			prior.to = localTimeOn(progress, now, location)
		}
	}
	return current, prior, nil
}
