package protocol

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode/utf8"
)

const (
	MaxNotifyNameLen      = 64
	MaxNotifyTeamGroupLen = 64
	MaxNotifyTZLen        = 64
	MaxNotifyChannelsLink = 10
	MaxBudgetThresholds   = 5
	MinBudgetThreshold    = 1
	MaxBudgetThreshold    = 200
	MinReportMonthDay     = 1
	MaxReportMonthDay     = 28
	MaxDeviceAlertDevices = 50
	MinOfflineMinutes     = 5
	MaxOfflineMinutes     = 1440
)

// IsValidNotificationChannelType reports whether typ is a supported notification channel type.
func IsValidNotificationChannelType(typ string) bool {
	switch typ {
	case NotifyChannelWebhook, NotifyChannelTelegram, NotifyChannelFeishu,
		NotifyChannelWeCom, NotifyChannelDingTalk, NotifyChannelDiscord:
		return true
	default:
		return false
	}
}

// IsValidNotifyScope reports whether scope is a supported budget/report scope.
func IsValidNotifyScope(scope string) bool {
	switch scope {
	case NotifyScopePersonal, NotifyScopeTeam, NotifyScopeGlobal:
		return true
	default:
		return false
	}
}

// ValidateTimeZone validates an IANA timezone name using the same restrictions as analytics queries.
func ValidateTimeZone(raw string) (*time.Location, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return nil, fmt.Errorf("timezone is required")
	}
	if name == "Local" || len(name) > MaxNotifyTZLen || strings.ContainsAny(name, ".\\") || strings.HasPrefix(name, "/") {
		return nil, fmt.Errorf("invalid timezone %q", name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("invalid timezone %q: %w", name, err)
	}
	return loc, nil
}

// NormalizeThresholds validates, deduplicates, and sorts budget alert threshold percentages.
func NormalizeThresholds(raw []int) ([]int, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("at least one threshold is required")
	}
	seen := make(map[int]struct{}, len(raw))
	out := make([]int, 0, len(raw))
	for _, v := range raw {
		if v < MinBudgetThreshold || v > MaxBudgetThreshold {
			return nil, fmt.Errorf("threshold %d out of range (%d..%d)", v, MinBudgetThreshold, MaxBudgetThreshold)
		}
		if _, exists := seen[v]; exists {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	if len(out) > MaxBudgetThresholds {
		return nil, fmt.Errorf("at most %d thresholds are allowed", MaxBudgetThresholds)
	}
	sort.Ints(out)
	return out, nil
}

// ValidateBudget validates a budget rule's domain invariants.
func ValidateBudget(b BudgetDTO) error {
	name := strings.TrimSpace(b.Name)
	if name == "" || utf8.RuneCountInString(name) > MaxNotifyNameLen {
		return fmt.Errorf("budget name must be 1..%d characters", MaxNotifyNameLen)
	}
	if !IsValidNotifyScope(b.Scope) {
		return fmt.Errorf("invalid budget scope %q", b.Scope)
	}
	teamGroup := strings.TrimSpace(b.TeamGroup)
	if b.Scope == NotifyScopeTeam && (teamGroup == "" || utf8.RuneCountInString(teamGroup) > MaxNotifyTeamGroupLen) {
		return fmt.Errorf("team_group is required for team scope")
	}
	switch b.Metric {
	case BudgetMetricTokens:
		if math.IsNaN(b.Limit) || math.IsInf(b.Limit, 0) || b.Limit < 1 || math.Trunc(b.Limit) != b.Limit || b.Limit > 1e15 {
			return fmt.Errorf("token budget limit must be a positive integer")
		}
	case BudgetMetricCost:
		if math.IsNaN(b.Limit) || math.IsInf(b.Limit, 0) || b.Limit <= 0 || b.Limit > 1e9 {
			return fmt.Errorf("cost budget limit must be a positive finite USD amount")
		}
	default:
		return fmt.Errorf("invalid budget metric %q", b.Metric)
	}
	switch b.Period {
	case BudgetPeriodDay, BudgetPeriodWeek, BudgetPeriodMonth:
	default:
		return fmt.Errorf("invalid budget period %q", b.Period)
	}
	if _, err := NormalizeThresholds(b.Thresholds); err != nil {
		return err
	}
	if _, err := ValidateTimeZone(b.TZ); err != nil {
		return err
	}
	if b.Locale != "" && b.Locale != "zh" && b.Locale != "en" {
		return fmt.Errorf("budget locale must be zh or en")
	}
	if len(b.ChannelIDs) > MaxNotifyChannelsLink {
		return fmt.Errorf("at most %d channels can be linked", MaxNotifyChannelsLink)
	}
	return nil
}

// ValidateReportSchedule validates a scheduled report's domain invariants.
func ValidateReportSchedule(r ReportScheduleDTO) error {
	name := strings.TrimSpace(r.Name)
	if name == "" || utf8.RuneCountInString(name) > MaxNotifyNameLen {
		return fmt.Errorf("report name must be 1..%d characters", MaxNotifyNameLen)
	}
	if !IsValidNotifyScope(r.Scope) {
		return fmt.Errorf("invalid report scope %q", r.Scope)
	}
	teamGroup := strings.TrimSpace(r.TeamGroup)
	if r.Scope == NotifyScopeTeam && (teamGroup == "" || utf8.RuneCountInString(teamGroup) > MaxNotifyTeamGroupLen) {
		return fmt.Errorf("team_group is required for team scope")
	}
	switch r.Frequency {
	case ReportFrequencyDaily:
	case ReportFrequencyWeekly:
		if r.Weekday < 1 || r.Weekday > 7 {
			return fmt.Errorf("weekly report weekday must be 1..7 (Monday=1)")
		}
	case ReportFrequencyMonthly:
		if r.MonthDay < MinReportMonthDay || r.MonthDay > MaxReportMonthDay {
			return fmt.Errorf("monthly report month_day must be %d..%d", MinReportMonthDay, MaxReportMonthDay)
		}
	default:
		return fmt.Errorf("invalid report frequency %q", r.Frequency)
	}
	if r.Hour < 0 || r.Hour > 23 {
		return fmt.Errorf("report hour must be 0..23")
	}
	if _, err := ValidateTimeZone(r.TZ); err != nil {
		return err
	}
	if r.Locale != "zh" && r.Locale != "en" {
		return fmt.Errorf("report locale must be zh or en")
	}
	if len(r.ChannelIDs) > MaxNotifyChannelsLink {
		return fmt.Errorf("at most %d channels can be linked", MaxNotifyChannelsLink)
	}
	return nil
}

// ValidateDeviceAlert validates a device offline and collection health alert rule.
// Only personal and global (admin) scopes are permitted; team scope is explicitly rejected.
func ValidateDeviceAlert(a DeviceAlertDTO) error {
	name := strings.TrimSpace(a.Name)
	if name == "" || utf8.RuneCountInString(name) > MaxNotifyNameLen {
		return fmt.Errorf("device alert name must be 1..%d characters", MaxNotifyNameLen)
	}
	if a.Scope != NotifyScopePersonal && a.Scope != NotifyScopeGlobal {
		return fmt.Errorf("invalid device alert scope %q (must be personal or global)", a.Scope)
	}
	if len(a.DeviceIDs) > MaxDeviceAlertDevices {
		return fmt.Errorf("at most %d devices can be targeted", MaxDeviceAlertDevices)
	}
	if a.OfflineMinutes < MinOfflineMinutes || a.OfflineMinutes > MaxOfflineMinutes {
		return fmt.Errorf("offline_minutes must be %d..%d", MinOfflineMinutes, MaxOfflineMinutes)
	}
	if _, err := ValidateTimeZone(a.TZ); err != nil {
		return err
	}
	if a.Locale != "zh" && a.Locale != "en" {
		return fmt.Errorf("device alert locale must be zh or en")
	}
	if len(a.ChannelIDs) > MaxNotifyChannelsLink {
		return fmt.Errorf("at most %d channels can be linked", MaxNotifyChannelsLink)
	}
	return nil
}
