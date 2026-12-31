package protocol

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestHashOneWay(t *testing.T) {
	if got := HashOneWay(""); got != "" {
		t.Fatalf("HashOneWay(\"\") = %q, want empty string", got)
	}

	h1 := HashOneWay("/home/user/secret-project")
	h2 := HashOneWay("/home/user/secret-project")
	h3 := HashOneWay("/home/user/other-project")

	if len(h1) != 16 {
		t.Fatalf("len(HashOneWay) = %d, want 16", len(h1))
	}
	if h1 != strings.ToLower(h1) {
		t.Fatalf("HashOneWay = %q, want lowercase hex", h1)
	}
	if h1 != h2 {
		t.Fatalf("HashOneWay not deterministic: %q != %q", h1, h2)
	}
	if h1 == h3 {
		t.Fatalf("HashOneWay collision for distinct inputs: %q", h1)
	}
}

func TestMakeDedupKey(t *testing.T) {
	k1 := MakeDedupKey("dev-1", ToolClaudeCode, "sess-1", "msg-1")
	k2 := MakeDedupKey("dev-1", ToolClaudeCode, "sess-1", "msg-1")
	k3 := MakeDedupKey("dev-1", ToolClaudeCode, "sess-1", "msg-2")
	k4 := MakeDedupKey("ab", "c", "sess-1", "msg-1")
	k5 := MakeDedupKey("a", "bc", "sess-1", "msg-1")

	if len(k1) != 64 {
		t.Fatalf("len(MakeDedupKey) = %d, want 64", len(k1))
	}
	if k1 != strings.ToLower(k1) {
		t.Fatalf("MakeDedupKey = %q, want lowercase hex", k1)
	}
	if k1 != k2 {
		t.Fatalf("MakeDedupKey not deterministic: %q != %q", k1, k2)
	}
	if k1 == k3 {
		t.Fatalf("MakeDedupKey did not differentiate msgID")
	}
	if k4 == k5 {
		t.Fatalf("MakeDedupKey collided on boundary-shifted inputs")
	}
}

func TestHeartbeatRequestActiveToolsJSON(t *testing.T) {
	for _, tc := range []struct {
		tools []string
		want  string
	}{
		{nil, ""},
		{[]string{}, "[]"},
		{[]string{ToolCodex}, `["codex"]`},
	} {
		body, err := json.Marshal(HeartbeatRequest{ActiveTools: tc.tools})
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			t.Fatal(err)
		}
		if got := string(fields["active_tools"]); got != tc.want {
			t.Errorf("ActiveTools=%#v encoded as %q, want %q", tc.tools, got, tc.want)
		}
	}
}

func TestValidateCollectionHealth(test *testing.T) {
	legacy, err := json.Marshal(HeartbeatRequest{Timestamp: time.Now().UTC()})
	if err != nil || strings.Contains(string(legacy), "collection_health") {
		test.Fatalf("empty health must not change legacy heartbeat: %s, %v", legacy, err)
	}
	valid := func() *CollectionHealth {
		return &CollectionHealth{StartedAt: time.Now().UTC(), Tools: []ToolHealth{{Tool: ToolCodex, Status: HealthUnknown}}}
	}
	if err := ValidateCollectionHealth(valid()); err != nil {
		test.Fatal(err)
	}
	for name, mutate := range map[string]func(*CollectionHealth){
		"missing tools":        func(health *CollectionHealth) { health.Tools = nil },
		"bad identifier":       func(health *CollectionHealth) { health.Tools[0].Tool = "excluded-path" },
		"bad status":           func(health *CollectionHealth) { health.Tools[0].Status = "excluded-error" },
		"duplicate":            func(health *CollectionHealth) { health.Tools = append(health.Tools, health.Tools[0]) },
		"negative parse count": func(health *CollectionHealth) { health.Tools[0].ParseErrors = new(-1) },
		"negative queue":       func(health *CollectionHealth) { health.PendingRecords = -1 },
		"missing start":        func(health *CollectionHealth) { health.StartedAt = time.Time{} },
		"zero timestamp":       func(health *CollectionHealth) { health.Tools[0].LastScanAt = new(time.Time) },
		"negative interval":    func(health *CollectionHealth) { health.HeartbeatIntervalMS = -1 },
		"interval overflow":    func(health *CollectionHealth) { health.HeartbeatIntervalMS = math.MaxInt64 },
	} {
		health := valid()
		mutate(health)
		if ValidateCollectionHealth(health) == nil {
			test.Errorf("accepted %s", name)
		}
	}
}

func TestValidateUsageRecord(t *testing.T) {
	now := time.Now().UTC()
	validCost := 0.0125
	negCost := -0.5

	valid := func() UsageRecordDTO {
		return UsageRecordDTO{
			DedupKey:         MakeDedupKey("dev-1", ToolClaudeCode, "sess-1", "msg-1"),
			Tool:             ToolClaudeCode,
			Model:            "claude-sonnet-4-20250514",
			InputTokens:      100,
			OutputTokens:     50,
			CacheReadTokens:  20,
			CacheWriteTokens: 10,
			ProjectHash:      HashOneWay("/repo"),
			SessionHash:      HashOneWay("sess-1"),
			RecordedAt:       now,
			CostUSD:          &validCost,
		}
	}

	if err := ValidateUsageRecord(valid()); err != nil {
		t.Fatalf("expected valid record to pass, got: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*UsageRecordDTO)
	}{
		{"empty dedup_key", func(r *UsageRecordDTO) { r.DedupKey = "" }},
		{"oversized dedup_key", func(r *UsageRecordDTO) { r.DedupKey = strings.Repeat("a", MaxDedupKeyLen+1) }},
		{"empty tool", func(r *UsageRecordDTO) { r.Tool = "   " }},
		{"oversized tool", func(r *UsageRecordDTO) { r.Tool = strings.Repeat("t", MaxToolLen+1) }},
		{"tool control char newline", func(r *UsageRecordDTO) { r.Tool = "claude\ncode" }},
		{"tool control char nul", func(r *UsageRecordDTO) { r.Tool = "claude\x00code" }},
		{"tool control char del", func(r *UsageRecordDTO) { r.Tool = "claude\x7fcode" }},
		{"tool invalid utf8", func(r *UsageRecordDTO) { r.Tool = "claude-\xff" }},
		{"empty model", func(r *UsageRecordDTO) { r.Model = "" }},
		{"oversized model", func(r *UsageRecordDTO) { r.Model = strings.Repeat("m", MaxModelLen+1) }},
		{"model control char cr", func(r *UsageRecordDTO) { r.Model = "gpt-4o\rbad" }},
		{"model control char tab", func(r *UsageRecordDTO) { r.Model = "gpt-4o\tbad" }},
		{"model control char del", func(r *UsageRecordDTO) { r.Model = "gpt-4o\x7f" }},
		{"model invalid utf8", func(r *UsageRecordDTO) { r.Model = "gpt-4o-\xfe" }},
		{"oversized project_hash", func(r *UsageRecordDTO) { r.ProjectHash = strings.Repeat("p", MaxHashLen+1) }},
		{"malformed project_hash", func(r *UsageRecordDTO) { r.ProjectHash = "not-a-hash" }},
		{"oversized session_hash", func(r *UsageRecordDTO) { r.SessionHash = strings.Repeat("s", MaxHashLen+1) }},
		{"malformed session_hash", func(r *UsageRecordDTO) { r.SessionHash = "NOT-LOWER-HEX" }},
		{"negative input_tokens", func(r *UsageRecordDTO) { r.InputTokens = -1 }},
		{"negative output_tokens", func(r *UsageRecordDTO) { r.OutputTokens = -1 }},
		{"negative cache_read_tokens", func(r *UsageRecordDTO) { r.CacheReadTokens = -1 }},
		{"negative cache_write_tokens", func(r *UsageRecordDTO) { r.CacheWriteTokens = -1 }},
		{"negative cost_usd", func(r *UsageRecordDTO) { r.CostUSD = &negCost }},
		{"token exceeds max bound", func(r *UsageRecordDTO) { r.InputTokens = MaxTokenCount + 1 }},
		{"NaN cost_usd", func(r *UsageRecordDTO) { v := math.NaN(); r.CostUSD = &v }},
		{"+Inf cost_usd", func(r *UsageRecordDTO) { v := math.Inf(1); r.CostUSD = &v }},
		{"-Inf cost_usd", func(r *UsageRecordDTO) { v := math.Inf(-1); r.CostUSD = &v }},
		{"zero recorded_at", func(r *UsageRecordDTO) { r.RecordedAt = time.Time{} }},
		{"recorded_at before 1970", func(r *UsageRecordDTO) { r.RecordedAt = time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC) }},
		{"recorded_at far future", func(r *UsageRecordDTO) { r.RecordedAt = time.Date(2201, 1, 1, 0, 0, 0, 0, time.UTC) }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := valid()
			tc.mutate(&rec)
			if err := ValidateUsageRecord(rec); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	if MaxTokenCount != 1_000_000_000 {
		t.Fatalf("MaxTokenCount = %d, want 1000000000", MaxTokenCount)
	}
	if MaxBatchTokenTotal != 10_000_000_000 {
		t.Fatalf("MaxBatchTokenTotal = %d, want 10000000000", MaxBatchTokenTotal)
	}
	atMax := valid()
	atMax.InputTokens = MaxTokenCount
	if err := ValidateUsageRecord(atMax); err != nil {
		t.Fatalf("expected InputTokens == MaxTokenCount to pass, got %v", err)
	}
}

func TestNormalizeVersion(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"v1.2.3", "1.2.3"},
		{"V1.2.3", "1.2.3"},
		{"  v2.0.0-rc.1  ", "2.0.0-rc.1"},
		{"1.0.0", "1.0.0"},
		{"dev", "dev"},
	}

	for _, tc := range tests {
		if got := NormalizeVersion(tc.in); got != tc.want {
			t.Errorf("NormalizeVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a    string
		b    string
		want int
	}{
		// Equal versions
		{"1.2.3", "1.2.3", 0},
		{"v1.2.3", "1.2.3", 0},
		{"V1.2.3", "v1.2.3", 0},
		{"v1.2.3+build.1", "1.2.3+build.2", 0},
		{"dev", "dev", 0},
		{"", "invalid", 0},

		// Core version ordering
		{"1.2.3", "1.2.4", -1},
		{"1.2.4", "1.2.3", 1},
		{"1.2.0", "1.10.0", -1},
		{"2.0.0", "1.9.9", 1},

		// Prerelease ordering per SemVer 2.0.0
		{"1.0.0-alpha", "1.0.0", -1},
		{"1.0.0", "1.0.0-alpha", 1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1},
		{"1.0.0-alpha.beta", "1.0.0-beta", -1},
		{"1.0.0-beta", "1.0.0-beta.2", -1},
		{"1.0.0-beta.2", "1.0.0-beta.11", -1},
		{"1.0.0-beta.11", "1.0.0-rc.1", -1},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"1.0.0-1", "1.0.0-alpha", -1},
		{"1.0.0-alpha", "1.0.0-1", 1},
		{"1.0.0-rc.1", "1.0.0-rc.1", 0},

		// git-describe dev builds ahead of a tagged release
		{"v0.3.8-7-gbea47d7", "v0.3.8", 1},
		{"v0.3.8", "v0.3.8-7-gbea47d7", -1},
		{"v0.3.8-7-gbea47d7", "v0.3.8-3-gf91d951-dirty", 1},
		{"v0.3.8-3-gf91d951-dirty", "v0.3.8", 1},
		{"v0.3.8-dirty", "v0.3.8", 0},
		{"v0.3.9", "v0.3.8-7-gbea47d7", 1},
		{"v0.3.8-rc.1-2-gabcdef1", "v0.3.8-rc.1", 1},
		{"v0.3.8", "v0.3.8-rc.1-2-gabcdef1", 1},

		// Invalid / dev versions are lower than any valid semver
		{"dev", "0.0.1", -1},
		{"0.0.1", "dev", 1},
		{"invalid", "1.0.0", -1},
		{"1.0.0", "1.0", 1},
		{"1.0.0-", "1.0.0", -1},
		{"-1.0.0", "1.0.0", -1},
	}

	for _, tc := range tests {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestIsNewerVersion(t *testing.T) {
	tests := []struct {
		latest  string
		current string
		want    bool
	}{
		{"v1.2.0", "v1.1.0", true},
		{"1.2.0", "v1.2.0", false},
		{"v1.1.0", "v1.2.0", false},
		{"v1.2.0", "dev", true},
		{"dev", "v1.2.0", false},
		{"dev", "dev", false},
		{"v1.2.0", "v1.2.0-rc.1", true},
		{"v1.2.0-rc.2", "v1.2.0-rc.1", true},
		{"v1.2.0-rc.1", "v1.2.0", false},
		{"v0.3.8", "v0.3.8-7-gbea47d7", false},
		{"v0.3.8", "v0.3.8-3-gf91d951-dirty", false},
		{"v0.3.8", "v0.3.8-dirty", false},
		{"v0.3.9", "v0.3.8-7-gbea47d7", true},
	}

	for _, tc := range tests {
		if got := IsNewerVersion(tc.latest, tc.current); got != tc.want {
			t.Errorf("IsNewerVersion(%q, %q) = %v, want %v", tc.latest, tc.current, got, tc.want)
		}
	}
}

func TestNormalizeThresholds(t *testing.T) {
	got, err := NormalizeThresholds([]int{100, 80, 80, 50})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []int{50, 80, 100}
	if len(got) != len(want) {
		t.Fatalf("len=%d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d]=%d, want %d", i, got[i], want[i])
		}
	}
	for _, bad := range [][]int{
		nil,
		{},
		{0},
		{-10},
		{201},
		{10, 20, 30, 40, 50, 60},
	} {
		if _, err := NormalizeThresholds(bad); err == nil {
			t.Errorf("expected error for %v", bad)
		}
	}
}

func TestValidateBudgetAndReportSchedule(t *testing.T) {
	validBudget := BudgetDTO{
		Name:       "Monthly Cost",
		Scope:      NotifyScopePersonal,
		Metric:     BudgetMetricCost,
		Period:     BudgetPeriodMonth,
		Limit:      50.5,
		Thresholds: []int{80, 100},
		TZ:         "Asia/Shanghai",
	}
	if err := ValidateBudget(validBudget); err != nil {
		t.Fatalf("valid budget failed: %v", err)
	}

	for name, mutate := range map[string]func(*BudgetDTO){
		"empty name":        func(b *BudgetDTO) { b.Name = "   " },
		"bad scope":         func(b *BudgetDTO) { b.Scope = "org" },
		"team no group":     func(b *BudgetDTO) { b.Scope = NotifyScopeTeam; b.TeamGroup = "" },
		"zero cost":         func(b *BudgetDTO) { b.Limit = 0 },
		"nan limit":         func(b *BudgetDTO) { b.Limit = math.NaN() },
		"fractional tokens": func(b *BudgetDTO) { b.Metric = BudgetMetricTokens; b.Limit = 10.5 },
		"bad period":        func(b *BudgetDTO) { b.Period = "year" },
		"local tz":          func(b *BudgetDTO) { b.TZ = "Local" },
		"path tz":           func(b *BudgetDTO) { b.TZ = "../UTC" },
		"bad locale":        func(b *BudgetDTO) { b.Locale = "fr" },
	} {
		b := validBudget
		mutate(&b)
		if err := ValidateBudget(b); err == nil {
			t.Errorf("ValidateBudget accepted %s", name)
		}
	}

	validReport := ReportScheduleDTO{
		Name:      "Weekly Digest",
		Scope:     NotifyScopeTeam,
		TeamGroup: "core",
		Frequency: ReportFrequencyWeekly,
		Hour:      9,
		Weekday:   1,
		TZ:        "UTC",
		Locale:    "zh",
	}
	if err := ValidateReportSchedule(validReport); err != nil {
		t.Fatalf("valid report failed: %v", err)
	}

	for name, mutate := range map[string]func(*ReportScheduleDTO){
		"bad freq":     func(r *ReportScheduleDTO) { r.Frequency = "yearly" },
		"bad hour":     func(r *ReportScheduleDTO) { r.Hour = 24 },
		"bad weekday":  func(r *ReportScheduleDTO) { r.Weekday = 0 },
		"bad locale":   func(r *ReportScheduleDTO) { r.Locale = "fr" },
		"missing team": func(r *ReportScheduleDTO) { r.TeamGroup = "" },
	} {
		r := validReport
		mutate(&r)
		if err := ValidateReportSchedule(r); err == nil {
			t.Errorf("ValidateReportSchedule accepted %s", name)
		}
	}

	// Monthly report schedule validation.
	monthly := ReportScheduleDTO{
		Name:      "Monthly Digest",
		Scope:     NotifyScopePersonal,
		Frequency: ReportFrequencyMonthly,
		Hour:      8,
		MonthDay:  1,
		TZ:        "Asia/Shanghai",
		Locale:    "zh",
	}
	if err := ValidateReportSchedule(monthly); err != nil {
		t.Fatalf("valid monthly report failed: %v", err)
	}
	for _, badDay := range []int{0, -1, 29, 31} {
		m := monthly
		m.MonthDay = badDay
		if err := ValidateReportSchedule(m); err == nil {
			t.Errorf("ValidateReportSchedule accepted monthly month_day=%d", badDay)
		}
	}

	// All 6 notification channel types supported.
	for _, chType := range []string{
		NotifyChannelWebhook, NotifyChannelTelegram, NotifyChannelFeishu,
		NotifyChannelWeCom, NotifyChannelDingTalk, NotifyChannelDiscord,
	} {
		if !IsValidNotificationChannelType(chType) {
			t.Errorf("expected channel type %q to be valid", chType)
		}
	}
	if IsValidNotificationChannelType("slack") {
		t.Errorf("unexpectedly accepted unsupported channel type")
	}

	// DeviceAlertDTO validation.
	validAlert := DeviceAlertDTO{
		Name:                "Offline Watcher",
		Scope:               NotifyScopePersonal,
		DeviceIDs:           []string{"dev-1"},
		OfflineMinutes:      15,
		NotifyRecovery:      true,
		IncludeHealthErrors: true,
		TZ:                  "UTC",
		Locale:              "en",
		ChannelIDs:          []string{"ch-1"},
		Enabled:             true,
	}
	if err := ValidateDeviceAlert(validAlert); err != nil {
		t.Fatalf("valid device alert failed: %v", err)
	}
	globalAlert := validAlert
	globalAlert.Scope = NotifyScopeGlobal
	if err := ValidateDeviceAlert(globalAlert); err != nil {
		t.Fatalf("valid global device alert failed: %v", err)
	}
	tooManyDevices := make([]string, MaxDeviceAlertDevices+1)
	for i := range tooManyDevices {
		tooManyDevices[i] = fmt.Sprintf("d%d", i)
	}
	tooManyChannels := make([]string, MaxNotifyChannelsLink+1)
	for i := range tooManyChannels {
		tooManyChannels[i] = fmt.Sprintf("c%d", i)
	}
	for name, mutate := range map[string]func(*DeviceAlertDTO){
		"empty name":        func(a *DeviceAlertDTO) { a.Name = "  " },
		"team scope":        func(a *DeviceAlertDTO) { a.Scope = NotifyScopeTeam },
		"bad scope":         func(a *DeviceAlertDTO) { a.Scope = "org" },
		"too few minutes":   func(a *DeviceAlertDTO) { a.OfflineMinutes = 4 },
		"too many minutes":  func(a *DeviceAlertDTO) { a.OfflineMinutes = 1441 },
		"too many devices":  func(a *DeviceAlertDTO) { a.DeviceIDs = tooManyDevices },
		"too many channels": func(a *DeviceAlertDTO) { a.ChannelIDs = tooManyChannels },
		"bad tz":            func(a *DeviceAlertDTO) { a.TZ = "Local" },
		"bad locale":        func(a *DeviceAlertDTO) { a.Locale = "ja" },
	} {
		a := validAlert
		mutate(&a)
		if err := ValidateDeviceAlert(a); err == nil {
			t.Errorf("ValidateDeviceAlert accepted %s", name)
		}
	}
}

func TestValidateProjectAliases(t *testing.T) {
	// Valid map: trims whitespace, supports UTF-8 runes up to 48, omits empty values.
	in := map[string]string{
		"0123456789abcdef": "  tokenpulse  ",
		"fedcba9876543210": strings.Repeat("项", MaxProjectAliasLen),
		"aaaaaaaaaaaaaaaa": "   ",
		"bbbbbbbbbbbbbbbb": "",
	}
	got, err := ValidateProjectAliases(in)
	if err != nil {
		t.Fatalf("valid aliases failed: %v", err)
	}
	if len(got) != 2 || got["0123456789abcdef"] != "tokenpulse" || got["fedcba9876543210"] != strings.Repeat("项", MaxProjectAliasLen) {
		t.Fatalf("unexpected normalized aliases: %+v", got)
	}

	// Empty / nil maps return empty non-nil map.
	if empty, err := ValidateProjectAliases(nil); err != nil || len(empty) != 0 {
		t.Fatalf("nil aliases: got=%v err=%v", empty, err)
	}

	// Invalid hash formats (even when paired with empty value).
	for _, badHash := range []string{
		"",
		"0123456789abcde",   // 15 chars
		"0123456789abcdef0", // 17 chars
		"0123456789ABCDEF",  // uppercase hex
		"0123456789abcdeg",  // non-hex
		"unknown",
	} {
		if _, err := ValidateProjectAliases(map[string]string{badHash: "ok"}); err == nil {
			t.Errorf("expected error for invalid hash %q", badHash)
		}
		if _, err := ValidateProjectAliases(map[string]string{badHash: ""}); err == nil {
			t.Errorf("expected error for invalid hash %q with empty value", badHash)
		}
	}

	// Control characters and >48 runes rejected.
	for _, badVal := range []string{
		"foo\nbar",
		"foo\rbar",
		"foo\tbar",
		"foo\x00bar",
		"foo\x7fbar",
		strings.Repeat("a", MaxProjectAliasLen+1),
		strings.Repeat("项", MaxProjectAliasLen+1),
	} {
		if _, err := ValidateProjectAliases(map[string]string{"0123456789abcdef": badVal}); err == nil {
			t.Errorf("expected error for invalid alias value %q", badVal)
		}
	}

	// Enforce MaxProjectsPerAlias (32 allowed, 33 rejected).
	shared := make(map[string]string, MaxProjectsPerAlias)
	for i := 0; i < MaxProjectsPerAlias; i++ {
		shared[fmt.Sprintf("%016x", i+1)] = "monorepo"
	}
	if _, err := ValidateProjectAliases(shared); err != nil {
		t.Fatalf("expected %d hashes per alias to pass, got %v", MaxProjectsPerAlias, err)
	}
	shared[fmt.Sprintf("%016x", MaxProjectsPerAlias+1)] = "monorepo"
	if _, err := ValidateProjectAliases(shared); err == nil {
		t.Fatalf("expected %d hashes per alias to fail", MaxProjectsPerAlias+1)
	}

	// Enforce MaxProjectAliases (128 allowed, 129 rejected).
	many := make(map[string]string, MaxProjectAliases)
	for i := 0; i < MaxProjectAliases; i++ {
		many[fmt.Sprintf("%016x", i+1)] = fmt.Sprintf("proj-%d", i)
	}
	if _, err := ValidateProjectAliases(many); err != nil {
		t.Fatalf("expected %d total aliases to pass, got %v", MaxProjectAliases, err)
	}
	many[fmt.Sprintf("%016x", MaxProjectAliases+1)] = "overflow"
	if _, err := ValidateProjectAliases(many); err == nil {
		t.Fatalf("expected %d total aliases to fail", MaxProjectAliases+1)
	}
}

func BenchmarkHashOneWay(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = HashOneWay("/home/user/workspace/tokenpulse-project")
	}
}

func BenchmarkMakeDedupKey(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = MakeDedupKey("dev-0123456789ab", ToolClaudeCode, "session-abcdef-123456", "msg-000012345")
	}
}

func TestProtocolBoundaryValidation(t *testing.T) {
	record := UsageRecordDTO{
		DedupKey:   MakeDedupKey("device", ToolCodex, "session", "message"),
		Tool:       ToolCodex,
		Model:      "model",
		RecordedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	for _, key := range []string{"bad\nkey", "bad\x00key", string([]byte{'b', 'a', 'd', 0xff})} {
		record.DedupKey = key
		if err := ValidateUsageRecord(record); err == nil {
			t.Errorf("ValidateUsageRecord accepted invalid dedup key %q", key)
		}
	}
	for name, mutate := range map[string]func(*UsageRecordDTO){
		"dedup key C1 control": func(record *UsageRecordDTO) { record.DedupKey = "bad\u009bkey" },
		"tool C1 control":      func(record *UsageRecordDTO) { record.Tool = "tool\u009bname" },
		"model C1 control":     func(record *UsageRecordDTO) { record.Model = "model\u009bname" },
	} {
		candidate := record
		mutate(&candidate)
		if err := ValidateUsageRecord(candidate); err == nil {
			t.Errorf("ValidateUsageRecord accepted %s", name)
		}
	}

	if _, err := ValidateProjectAliases(map[string]string{"0123456789abcdef": string([]byte{'p', 'r', 'o', 'j', 0xff})}); err == nil {
		t.Fatal("ValidateProjectAliases accepted invalid UTF-8")
	}
	if _, err := ValidateProjectAliases(map[string]string{"0123456789abcdef": "project\u009bname"}); err == nil {
		t.Fatal("ValidateProjectAliases accepted a C1 control character")
	}
	aliases, err := ValidateProjectAliases(map[string]string{"0123456789abcdef": "\u0085project\u0085"})
	if err != nil || aliases["0123456789abcdef"] != "project" {
		t.Fatalf("ValidateProjectAliases did not trim U+0085 at the edges: %v, %#v", err, aliases)
	}
}

func TestValidateCollectionHealthRejectsOutOfRangeTimes(t *testing.T) {
	base := CollectionHealth{
		StartedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Tools:     []ToolHealth{{Tool: ToolCodex, Status: HealthOK}},
	}
	for name, stamp := range map[string]time.Time{
		"before lower bound": time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC),
		"after upper bound":  time.Date(2201, 1, 1, 0, 0, 0, 0, time.UTC),
	} {
		health := base
		health.StartedAt = stamp
		if err := ValidateCollectionHealth(&health); err == nil {
			t.Errorf("ValidateCollectionHealth accepted %s", name)
		}
	}
	for name, stamp := range map[string]time.Time{
		"last upload before lower bound": time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC),
		"last upload after upper bound":  time.Date(2201, 1, 1, 0, 0, 0, 0, time.UTC),
	} {
		health := base
		health.LastUploadAt = &stamp
		if err := ValidateCollectionHealth(&health); err == nil {
			t.Errorf("ValidateCollectionHealth accepted %s", name)
		}
	}
	for _, stamp := range []time.Time{
		time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2200, 12, 31, 23, 59, 59, 0, time.UTC),
	} {
		lastUpload := stamp
		health := base
		health.StartedAt = stamp
		health.LastUploadAt = &lastUpload
		if err := ValidateCollectionHealth(&health); err != nil {
			t.Errorf("ValidateCollectionHealth rejected boundary time %s: %v", stamp, err)
		}
	}
}

func TestProtocolTimeBoundariesUseUTCYear(t *testing.T) {
	east := time.FixedZone("fixed-east", 4*60*60)
	west := time.FixedZone("fixed-west", -5*60*60)

	record := UsageRecordDTO{
		DedupKey: MakeDedupKey("device", ToolCodex, "session", "message"),
		Tool:     ToolCodex,
		Model:    "model",
	}
	recordCases := []struct {
		name  string
		stamp time.Time
		valid bool
	}{
		{"zero", time.Time{}, false},
		{"lower endpoint", time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC), true},
		{"upper endpoint", time.Date(2200, 12, 31, 23, 59, 59, 0, time.UTC), true},
		{"local 1969, UTC 1970", time.Date(1969, 12, 31, 20, 0, 0, 0, west), true},
		{"local 1970, UTC 1969", time.Date(1970, 1, 1, 0, 0, 0, 0, east), false},
		{"local 2200, UTC 2201", time.Date(2200, 12, 31, 23, 0, 0, 0, west), false},
		{"local 2201, UTC 2200", time.Date(2201, 1, 1, 0, 0, 0, 0, east), true},
	}
	for _, tc := range recordCases {
		record.RecordedAt = tc.stamp
		err := ValidateUsageRecord(record)
		if (err == nil) != tc.valid {
			t.Errorf("ValidateUsageRecord %s: valid=%t, err=%v", tc.name, tc.valid, err)
		}
	}

	newHealth := func() *CollectionHealth {
		return &CollectionHealth{
			StartedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			Tools:     []ToolHealth{{Tool: ToolCodex, Status: HealthOK}},
		}
	}
	healthCases := []struct {
		name  string
		stamp time.Time
		valid bool
	}{
		{"zero", time.Time{}, false},
		{"lower endpoint", time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC), true},
		{"upper endpoint", time.Date(2200, 12, 31, 23, 59, 59, 0, time.UTC), true},
		{"local 1969, UTC 1970", time.Date(1969, 12, 31, 20, 0, 0, 0, west), true},
		{"local 1970, UTC 1969", time.Date(1970, 1, 1, 0, 0, 0, 0, east), false},
		{"local 2200, UTC 2201", time.Date(2200, 12, 31, 23, 0, 0, 0, west), false},
		{"local 2201, UTC 2200", time.Date(2201, 1, 1, 0, 0, 0, 0, east), true},
	}
	for _, field := range []struct {
		name string
		set  func(*CollectionHealth, time.Time)
	}{
		{"started_at", func(health *CollectionHealth, stamp time.Time) { health.StartedAt = stamp }},
		{"last_scan_at", func(health *CollectionHealth, stamp time.Time) { health.Tools[0].LastScanAt = &stamp }},
		{"last_collected_at", func(health *CollectionHealth, stamp time.Time) { health.Tools[0].LastCollectedAt = &stamp }},
	} {
		for _, tc := range healthCases {
			health := newHealth()
			field.set(health, tc.stamp)
			err := ValidateCollectionHealth(health)
			if (err == nil) != tc.valid {
				t.Errorf("ValidateCollectionHealth %s %s: valid=%t, err=%v", field.name, tc.name, tc.valid, err)
			}
		}
	}
}

func TestCompareVersionsStrictSemverBoundaries(t *testing.T) {
	for _, invalid := range []string{
		"01.2.3",
		"1.02.3",
		"1.2.03",
		"1.2.3-alpha.01",
		"1.2.3-alpha_beta",
		"1.2.3+build+extra",
	} {
		if got := CompareVersions(invalid, "1.2.3"); got >= 0 {
			t.Errorf("CompareVersions(%q, valid version) = %d, want lower", invalid, got)
		}
	}
	for _, invalid := range []string{"", "dev", "1.2", "1.2.3-", "1.2.3+", "1.2.3+build+extra", "01.2.3", "1.2.3-alpha.01", "1.2.3-alpha_beta"} {
		if _, ok := parseSemver(invalid); ok {
			t.Errorf("parseSemver(%q) = ok, want false", invalid)
		}
	}

	if got := CompareVersions("1.2.3-999999999999999999999", "1.2.3-alpha"); got >= 0 {
		t.Fatalf("numeric prerelease identifier compared as non-numeric: got %d", got)
	}
	if got := CompareVersions("1.2.3-999999999999999999999", "1.2.3-1000000000000000000000"); got >= 0 {
		t.Fatalf("larger numeric prerelease identifier sorted before smaller one: got %d", got)
	}
	if got := CompareVersions("1.2.3-1000000000000000000000", "1.2.3-999999999999999999999"); got <= 0 {
		t.Fatalf("numeric prerelease comparison is not symmetric: got %d", got)
	}
	if got := CompareVersions("1.2.3+build.1", "1.2.3+build.2"); got != 0 {
		t.Fatalf("build metadata affected precedence: got %d", got)
	}
	if got := CompareVersions("1.2.3-alpha+001", "1.2.3-alpha"); got != 0 {
		t.Fatalf("valid build metadata changed precedence: got %d", got)
	}
	if _, ok := parseSemver("1.2.3+build-7-gabcde"); !ok {
		t.Fatal("parseSemver rejected valid build metadata with a git-describe-shaped suffix")
	}
	if got := CompareVersions("1.2.3+build-7-gabcde", "1.2.3"); got != 0 {
		t.Fatalf("build metadata with a git-describe-shaped suffix affected precedence: got %d", got)
	}
	if _, ok := parseSemver("999999999999999999999.0.0"); !ok {
		t.Fatal("parseSemver rejected an oversized valid core version")
	}
	if got := CompareVersions("999999999999999999999.0.0", "1.0.0"); got <= 0 {
		t.Fatalf("oversized major version sorted before 1.0.0: got %d", got)
	}
	if got := CompareVersions("1000000000000000000000.0.0", "999999999999999999999.0.0"); got <= 0 {
		t.Fatalf("oversized major versions compared incorrectly: got %d", got)
	}
	if got := CompareVersions("1.2.3-999999999999999999999-gabcde", "1.2.3"); got <= 0 {
		t.Fatalf("oversized git-describe commit count was not retained: got %d", got)
	}
}

func TestSanitizeOSDistro(t *testing.T) {
	cases := map[string]string{
		"":                        "",
		"   ":                     "",
		"Ubuntu":                  "ubuntu",
		` "openSUSE-Tumbleweed" `: "opensuse-tumbleweed",
		"debian/12\n":             "debian12",
		"---arch---":              "arch",
		strings.Repeat("a", 50):   strings.Repeat("a", MaxOSDistroLen),
		"!!!":                     "",
	}
	for in, want := range cases {
		if got := SanitizeOSDistro(in); got != want {
			t.Errorf("SanitizeOSDistro(%q) = %q, want %q", in, got, want)
		}
	}
}
