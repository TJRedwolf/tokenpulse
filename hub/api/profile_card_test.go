package api

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	statsCardPath       = "/api/tokenpulse/me/card.svg?kind=stats&locale=en&theme=light&tz="
	profileSettingsPath = "/api/tokenpulse/me/page"
)

func (env *testEnv) expectProfileStats(test *testing.T, token, zone, total string, active, current, longest int) string {
	test.Helper()
	response := env.doJSON(test, http.MethodGet, statsCardPath+url.QueryEscape(zone), token, nil)
	var card struct {
		XMLName xml.Name `xml:"http://www.w3.org/2000/svg svg"`
		Text    []string `xml:"text"`
	}
	if response.Code != http.StatusOK || xml.Unmarshal(response.Body.Bytes(), &card) != nil {
		test.Fatalf("expected SVG: HTTP %d, %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Content-Type") != "image/svg+xml; charset=utf-8" ||
		response.Header().Get("Cache-Control") != "private, no-store" || response.Header().Get("X-Content-Type-Options") != "nosniff" {
		test.Fatalf("unexpected profile card headers: %v", response.Header())
	}
	for label, expected := range map[string]string{
		"All-time tokens": total, "Active days": strconv.Itoa(active),
		"Current streak": strconv.Itoa(current), "Longest streak": strconv.Itoa(longest),
	} {
		index := slices.Index(card.Text, label)
		if index < 0 || index+1 >= len(card.Text) || card.Text[index+1] != expected {
			test.Fatalf("%s: want %s = %s, got %v", zone, label, expected, card.Text)
		}
	}
	return response.Body.String()
}

func TestProfileNameConflictDetection(t *testing.T) {
	if !isProfileNameConflict(errors.New("UNIQUE constraint failed: profile_pages.username")) {
		t.Fatal("expected SQLite username unique constraint error to be recognized")
	}
	if !isProfileNameConflict(errors.New("index idx_profile_pages_username failed")) {
		t.Fatal("expected username index error to be recognized")
	}
	if isProfileNameConflict(nil) || isProfileNameConflict(errors.New("database is locked")) {
		t.Fatal("unrelated errors must not be reported as username conflicts")
	}
}

func TestProfileCardsArePrivate(test *testing.T) {
	env := newTestEnv(test)
	member, token := env.createUser(test, "member@example.invalid", "member", "fixture-team", true)
	admin, adminToken := env.createUser(test, "admin@example.invalid", "admin", "fixture-team", true)
	member.Set("name", "fixture-name")
	if err := env.app.Save(member); err != nil {
		test.Fatal(err)
	}
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	env.expectProfileStats(test, token, "UTC", "0", 0, 0, 0)
	cost := 123.456
	record := protocol.UsageRecordDTO{
		RecordedAt: time.Now().UTC(), InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 30, CacheWriteTokens: 4,
		ProjectHash: protocol.HashOneWay("fixture-project"), SessionHash: protocol.HashOneWay("fixture-session"), CostUSD: &cost,
	}
	device := env.addDeviceUsage(test, token, record)
	env.addDeviceUsage(test, adminToken, protocol.UsageRecordDTO{RecordedAt: record.RecordedAt.AddDate(0, 0, -5), InputTokens: 77})
	heatmapPath := "/api/tokenpulse/me/card.svg?kind=heatmap&locale=zh&theme=dark&tz=Asia%2FShanghai"
	for _, public := range []string{"false", "true"} {
		test.Setenv("TOKENPULSE_PUBLIC_READONLY", public)
		for _, path := range []string{statsCardPath + "UTC", heatmapPath} {
			for _, invalidAuth := range []string{"", device.DeviceToken} {
				if response := env.doJSON(test, http.MethodGet, path, invalidAuth, nil); response.Code != http.StatusUnauthorized {
					test.Fatalf("guest/device must not see cards (public=%s): HTTP %d", public, response.Code)
				}
			}
		}
	}
	stats := env.expectProfileStats(test, token, "UTC", "1,234", 1, 1, 1)
	env.expectProfileStats(test, adminToken, "UTC", "77", 1, 0, 1)
	heatmap := env.doJSON(test, http.MethodGet, heatmapPath, token, nil)
	var rendered struct {
		Title string `xml:"title"`
		Rects []struct {
			Fill string `xml:"fill,attr"`
		} `xml:"rect"`
	}
	if heatmap.Code != http.StatusOK || xml.Unmarshal(heatmap.Body.Bytes(), &rendered) != nil || !strings.Contains(rendered.Title, "热力图") || len(rendered.Rects) != 1+365+5 {
		test.Fatalf("expected a Chinese, 365-day SVG heatmap: HTTP %d, %q, %d rectangles", heatmap.Code, rendered.Title, len(rendered.Rects))
	}
	if rendered.Rects[0].Fill != "#111113" || rendered.Rects[365].Fill != rendered.Rects[370].Fill || !strings.Contains(heatmap.Body.String(), "活跃 1 天") {
		test.Fatal("expected a dark heatmap with only today active at peak intensity")
	}
	for _, excluded := range []string{member.Id, admin.Id, device.DeviceID, "@", "fixture-", "123.456", "USD", "费用", record.ProjectHash, record.SessionHash, "Asia/Shanghai", "href=", "<script", "<image", "<foreignObject"} {
		if strings.Contains(stats, excluded) || strings.Contains(heatmap.Body.String(), excluded) {
			test.Fatalf("unexpected private or external content: %q", excluded)
		}
	}
	for _, invalid := range []string{"", "Local", "Missing%2FZone", "UTC&owner=" + member.Id, "UTC&tz=UTC", "UTC&include_cost=true"} {
		if response := env.doJSON(test, http.MethodGet, statsCardPath+invalid, adminToken, nil); response.Code != http.StatusBadRequest {
			test.Fatalf("unexpected response for option %q: HTTP %d", invalid, response.Code)
		}
	}
	superusers, err := env.app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		test.Fatal(err)
	}
	superuser := core.NewRecord(superusers)
	superuser.SetEmail("superuser@example.invalid")
	superuser.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	if err := env.app.Save(superuser); err != nil {
		test.Fatal(err)
	}
	superToken, err := superuser.NewAuthToken()
	if err != nil {
		test.Fatal(err)
	}
	for _, path := range []string{heatmapPath, profileSettingsPath} {
		if response := env.doJSON(test, http.MethodGet, path, superToken, nil); response.Code != http.StatusForbidden {
			test.Fatalf("expected non-users collection to be rejected at %s, got HTTP %d", path, response.Code)
		}
	}
	autoResp := env.doJSON(test, http.MethodGet, "/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC", token, nil)
	if autoResp.Code != http.StatusOK {
		test.Fatalf("auto card preview failed: HTTP %d %s", autoResp.Code, autoResp.Body.String())
	}
	if csp := autoResp.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "style-src 'unsafe-inline'") || !strings.Contains(csp, "default-src 'none'") {
		test.Fatalf("unexpected SVG CSP: %q", csp)
	}
	if !strings.Contains(autoResp.Body.String(), "@media (prefers-color-scheme:dark)") {
		test.Fatal("expected authenticated auto card SVG to contain dark media query")
	}
}

func TestProfilePageSettings(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	test.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(test)
	_, token := env.createUser(test, "page@example.invalid", "member", "", false)
	device := env.addDeviceUsage(test, token, protocol.UsageRecordDTO{RecordedAt: time.Now().UTC(), InputTokens: 1})
	page := protocol.ProfilePageSettings{Enabled: true, Username: "public-page", TimeZone: "UTC", Stats: true}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		for _, auth := range []string{"", device.DeviceToken} {
			if response := env.doJSON(test, method, profileSettingsPath, auth, page); response.Code != http.StatusUnauthorized {
				test.Fatalf("guest/device %s settings: HTTP %d", method, response.Code)
			}
		}
	}
	if response := env.doJSON(test, http.MethodPut, profileSettingsPath, token, map[string]any{
		"enabled": true, "username": "demo", "tz": "UTC", "stats": true, "owner": "other",
	}); response.Code != http.StatusBadRequest {
		test.Fatalf("profile owner cannot be supplied by a client: HTTP %d", response.Code)
	}
	for field, change := range map[string]func(*protocol.ProfilePageSettings){
		"disabled": func(value *protocol.ProfilePageSettings) { value.Enabled = false },
		"no cards": func(value *protocol.ProfilePageSettings) { value.Stats = false },
		"short":    func(value *protocol.ProfilePageSettings) { value.Username = "ab" },
		"prefix":   func(value *protocol.ProfilePageSettings) { value.Username = "-not-valid" },
		"long":     func(value *protocol.ProfilePageSettings) { value.Username = strings.Repeat("a", 33) },
		"nickname": func(value *protocol.ProfilePageSettings) { value.Nickname = strings.Repeat("名", 41) },
		"bio":      func(value *protocol.ProfilePageSettings) { value.Bio = strings.Repeat("文", 161) },
		"httpUrl":  func(value *protocol.ProfilePageSettings) { value.Website = "http://example.com" },
		"jsUrl":    func(value *protocol.ProfilePageSettings) { value.Website = "javascript:alert(1)" },
		"userUrl":  func(value *protocol.ProfilePageSettings) { value.Website = "https://user:pass@example.com" },
		"noDotUrl": func(value *protocol.ProfilePageSettings) { value.Website = "https://localhost" },
		"longUrl": func(value *protocol.ProfilePageSettings) {
			value.Website = "https://example.com/" + strings.Repeat("a", 190)
		},
		"badRange": func(value *protocol.ProfilePageSettings) { value.BreakdownRange = "7d" },
		"timezone": func(value *protocol.ProfilePageSettings) { value.TimeZone = "Missing/Zone" },
	} {
		invalid := page
		change(&invalid)
		if response := env.doJSON(test, http.MethodPut, profileSettingsPath, token, invalid); response.Code != http.StatusBadRequest {
			test.Errorf("invalid %s: HTTP %d", field, response.Code)
		}
	}
	response := env.doJSON(test, http.MethodGet, profileSettingsPath, token, nil)
	var settings protocol.ProfilePageSettings
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &settings) != nil || !reflect.DeepEqual(settings, protocol.ProfilePageSettings{}) {
		test.Fatalf("invalid publication must leave initial settings private: %s", response.Body.String())
	}
}

func TestProfilePagePublishing(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	test.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(test)
	member, token := env.createUser(test, "publisher@example.invalid", "member", "fixture-team", true)
	admin, peer := env.createUser(test, "other@example.invalid", "admin", "fixture-team", true)
	midnight := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -10).Add(16 * time.Hour)
	cost := 123.456
	record := protocol.UsageRecordDTO{
		RecordedAt: midnight.Add(-time.Minute), InputTokens: 1200, CostUSD: &cost,
		ProjectHash: protocol.HashOneWay("fixture-project"), SessionHash: protocol.HashOneWay("fixture-session"),
	}
	device := env.addDeviceUsage(test, token, record, protocol.UsageRecordDTO{RecordedAt: midnight, CacheReadTokens: 34})
	env.addDeviceUsage(test, peer, protocol.UsageRecordDTO{RecordedAt: midnight, InputTokens: 88})
	page := protocol.ProfilePageSettings{
		Enabled: true, Username: "demo_1", Nickname: "A & B", Bio: "测试 <sample>", TimeZone: "Asia/Shanghai", Stats: true, BreakdownRange: "all",
	}
	settings := func(method string, body any, want protocol.ProfilePageSettings) {
		test.Helper()
		response := env.doJSON(test, method, profileSettingsPath, token, body)
		var got protocol.ProfilePageSettings
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, want) {
			test.Fatalf("%s settings: HTTP %d, got %s, want %+v", method, response.Code, response.Body.String(), want)
		}
	}
	read := func(path, viewer string, status int) string {
		test.Helper()
		response := env.doJSON(test, http.MethodGet, path, viewer, nil)
		if response.Code != status || !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
			test.Fatalf("%s: HTTP %d (want %d), headers: %v", path, response.Code, status, response.Header())
		}
		body := response.Body.String()
		for _, private := range []string{member.Id, admin.Id, device.DeviceID, "@example.invalid", "fixture-", record.ProjectHash, record.SessionHash, "123.456", "<script"} {
			if strings.Contains(body, private) {
				test.Fatalf("unexpected private or executable content in %s: %q", path, private)
			}
		}
		return body
	}
	const path = "/u/demo_1"
	read(path, "", http.StatusNotFound)
	settings(http.MethodPut, page, page)
	if response := env.doJSON(test, http.MethodPut, profileSettingsPath, peer, page); response.Code != http.StatusConflict {
		test.Fatalf("duplicate public address: HTTP %d", response.Code)
	}
	settings(http.MethodGet, nil, page)
	home := read(path, "", http.StatusOK)
	if !strings.Contains(home, `class="auto"`) || !strings.Contains(home, "<picture>") || !strings.Contains(home, "A &amp; B") || !strings.Contains(home, "测试 &lt;sample&gt;") || !strings.Contains(home, path+"/stats.svg") || strings.Contains(home, "heatmap.svg") || !strings.Contains(home, `href="https://github.com/TJRedwolf/tokenpulse"`) || !strings.Contains(home, `rel="noopener noreferrer"`) {
		test.Fatal("expected auto-themed page with escaped public fields, footer repo link and only the selected stats card")
	}
	autoStats := read(path+"/stats.svg", "", http.StatusOK)
	if !strings.Contains(autoStats, "@media (prefers-color-scheme:dark)") || !strings.Contains(autoStats, `width="760"`) || strings.Contains(autoStats, "github.com") {
		test.Fatal("expected default public stats card to use auto theme, unified 760px width, and no repo link")
	}
	read(path+"/heatmap.svg", "", http.StatusNotFound)
	preview := env.expectProfileStats(test, token, page.TimeZone, "1,234", 2, 0, 2)
	for _, viewer := range []string{"", peer} {
		if read(path+"/stats.svg?locale=en&theme=light", viewer, http.StatusOK) != preview {
			test.Fatal("public stats must match the owner's preview regardless of viewer or team sharing")
		}
	}
	if count, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 7); err != nil || count != 3 {
		test.Fatalf("prune published activity: %d, %v", count, err)
	}
	env.addDeviceUsage(test, token, protocol.UsageRecordDTO{RecordedAt: midnight.Add(time.Hour), OutputTokens: 1})
	if read(path+"/stats.svg?locale=en&theme=light", "", http.StatusOK) != env.expectProfileStats(test, token, page.TimeZone, "1,235", 2, 0, 2) {
		test.Fatal("existing card link must reflect both archived and newly received activity")
	}
	for _, suffix := range []string{"?owner=" + admin.Id, "/stats.svg?tz=UTC", "/stats.svg?theme=other", "?locale=en&locale=zh"} {
		read(path+suffix, "", http.StatusBadRequest)
	}
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	page.Username, page.Stats, page.Heatmap, page.Bio = "demo-2", false, true, ""
	settings(http.MethodPut, page, page)
	read(path, "", http.StatusNotFound)
	read(path+"/stats.svg", "", http.StatusNotFound)
	const renamed = "/u/demo-2"
	home = read(renamed, "", http.StatusOK)
	if !strings.Contains(home, renamed+"/heatmap.svg") || strings.Contains(home, "stats.svg") || strings.Contains(home, "sample") {
		test.Fatal("changed profile still contains withdrawn fields or is missing the selected heatmap")
	}
	read(renamed+"/stats.svg", peer, http.StatusNotFound)
	heatmap := read(renamed+"/heatmap.svg?theme=dark", "", http.StatusOK)
	if !strings.Contains(heatmap, "活跃 2 天") || !strings.Contains(heatmap, "#111113") || strings.Contains(heatmap, "1,235") {
		test.Fatal("expected dark heatmap without the private stats total")
	}
	page.Enabled = false
	settings(http.MethodDelete, nil, page)
	settings(http.MethodGet, nil, page)
	read(renamed, "", http.StatusNotFound)
	read(renamed+"/heatmap.svg?theme=dark", "", http.StatusNotFound)
	page.Enabled = true
	if response := env.doJSON(test, http.MethodPut, profileSettingsPath, peer, page); response.Code != http.StatusConflict {
		test.Fatalf("withdrawn address is still reserved: HTTP %d", response.Code)
	}
	page.Stats = true
	settings(http.MethodPut, page, page)
	read(renamed+"/stats.svg", "", http.StatusOK)
	read(renamed+"/heatmap.svg", "", http.StatusOK)
	page.Heatmap = false
	settings(http.MethodPut, page, page)
	read(renamed+"/heatmap.svg", "", http.StatusNotFound)
	read(renamed+"/stats.svg", "", http.StatusOK)
}

func TestProfileCardTimeWindowsAndTimeZones(test *testing.T) {
	env := newTestEnv(test)

	test.Run("calendar_window", func(test *testing.T) {
		_, token := env.createUser(test, "window@example.invalid", "member", "", false)
		now := time.Now().UTC()
		today := now.Truncate(24 * time.Hour)
		var records []protocol.UsageRecordDTO
		for _, ago := range []int{365, 364, 363, 362, 2, 1} {
			records = append(records, protocol.UsageRecordDTO{RecordedAt: today.AddDate(0, 0, -ago), CacheReadTokens: 1})
		}
		records = append(records, protocol.UsageRecordDTO{RecordedAt: today}, protocol.UsageRecordDTO{RecordedAt: now.Add(time.Minute), OutputTokens: 100})
		env.addDeviceUsage(test, token, records...)
		env.expectProfileStats(test, token, "UTC", "6", 5, 2, 3)
		env.addDeviceUsage(test, token, protocol.UsageRecordDTO{RecordedAt: now, CacheWriteTokens: 10})
		env.expectProfileStats(test, token, "UTC", "16", 6, 3, 3)
	})

	test.Run("historical_dst_offsets", func(test *testing.T) {
		_, token := env.createUser(test, "dst@example.invalid", "member", "", false)
		location, err := time.LoadLocation("America/New_York")
		if err != nil {
			test.Fatal(err)
		}
		now := time.Now().In(location)
		var records []protocol.UsageRecordDTO
		for monthsAgo := time.Month(1); monthsAgo <= 11; monthsAgo++ {
			midnight := time.Date(now.Year(), now.Month()-monthsAgo, 15, 0, 0, 0, 0, location)
			records = append(records,
				protocol.UsageRecordDTO{RecordedAt: midnight.Add(-time.Millisecond), InputTokens: 1},
				protocol.UsageRecordDTO{RecordedAt: midnight, OutputTokens: 1})
		}
		env.addDeviceUsage(test, token, records...)
		env.expectProfileStats(test, token, location.String(), "22", 22, 0, 2)
		env.expectProfileStats(test, token, "UTC", "22", 11, 0, 1)
		if count, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 7); err != nil || count < 22 {
			test.Fatalf("prune DST fixtures: %d, %v", count, err)
		}
		env.expectProfileStats(test, token, location.String(), "22", 22, 0, 2)
	})

	test.Run("fractional_midnight", func(test *testing.T) {
		_, token := env.createUser(test, "midnight@example.invalid", "member", "", false)
		midnight := time.Now().UTC().AddDate(0, 0, -10).Truncate(24 * time.Hour).Add(18*time.Hour + 15*time.Minute)
		env.addDeviceUsage(test, token,
			protocol.UsageRecordDTO{RecordedAt: midnight.Add(-time.Millisecond), InputTokens: 4},
			protocol.UsageRecordDTO{RecordedAt: midnight, OutputTokens: 5})
		env.expectProfileStats(test, token, "Asia/Kathmandu", "9", 2, 0, 2)
		env.expectProfileStats(test, token, "UTC", "9", 1, 0, 1)
	})
}

func TestProfileCardAutoThemeAndLayout(test *testing.T) {
	firstDay := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
	activity := profileActivity{
		firstDay:      firstDay,
		totalTokens:   1234567890,
		activeDays:    120,
		currentStreak: 14,
		longestStreak: 30,
	}
	activity.days[0] = 100
	activity.days[profileWindowDays-1] = 500

	for _, kind := range []string{"stats", "heatmap"} {
		autoBytes := renderProfileCard(protocol.ProfileCardQuery{
			Kind: kind, Locale: "zh", Theme: "auto", TimeZone: "UTC",
		}, activity)
		autoSVG := string(autoBytes)
		var parsed struct {
			XMLName             xml.Name `xml:"http://www.w3.org/2000/svg svg"`
			Width               string   `xml:"width,attr"`
			ViewBox             string   `xml:"viewBox,attr"`
			PreserveAspectRatio string   `xml:"preserveAspectRatio,attr"`
			Texts               []struct {
				X int `xml:"x,attr"`
				Y int `xml:"y,attr"`
			} `xml:"text"`
		}
		if err := xml.Unmarshal(autoBytes, &parsed); err != nil {
			test.Fatalf("parse %s auto SVG: %v", kind, err)
		}
		if parsed.Width != "760" || !strings.HasPrefix(parsed.ViewBox, "0 0 760 ") || parsed.PreserveAspectRatio != "xMidYMid meet" {
			test.Fatalf("%s unexpected dimensions: width=%q viewBox=%q par=%q", kind, parsed.Width, parsed.ViewBox, parsed.PreserveAspectRatio)
		}
		if !strings.Contains(autoSVG, "@media (prefers-color-scheme:dark)") || !strings.Contains(autoSVG, "tabular-nums") {
			test.Fatalf("%s auto SVG missing dark media query or tabular-nums", kind)
		}
		if kind == "heatmap" {
			prevX := -1000
			for _, item := range parsed.Texts {
				if item.Y != 72 {
					continue
				}
				if item.X > profileCardWidth-profileMonthLabelRightPad {
					test.Fatalf("heatmap month label overflows right edge: x=%d", item.X)
				}
				if item.X-prevX < profileMonthLabelMinGap {
					test.Fatalf("heatmap month labels overlap: prev=%d curr=%d", prevX, item.X)
				}
				prevX = item.X
			}
		}

		for _, fixed := range []string{"light", "dark"} {
			fixedSVG := string(renderProfileCard(protocol.ProfileCardQuery{
				Kind: kind, Locale: "en", Theme: fixed, TimeZone: "UTC",
			}, activity))
			if strings.Contains(fixedSVG, "@media") {
				test.Fatalf("%s %s SVG should not emit @media rules", kind, fixed)
			}
		}
	}

	// All 6 skins render valid XML across auto, light, and dark.
	for _, skin := range []string{"default", "github", "tokyo", "dracula", "nord", "catppuccin"} {
		for _, theme := range []string{"auto", "light", "dark"} {
			svg := renderProfileCard(protocol.ProfileCardQuery{
				Kind: "stats", Locale: "zh", Theme: theme, Skin: skin, TimeZone: "UTC",
			}, activity)
			var parsed struct {
				XMLName xml.Name `xml:"http://www.w3.org/2000/svg svg"`
			}
			if err := xml.Unmarshal(svg, &parsed); err != nil {
				test.Fatalf("skin=%s theme=%s invalid SVG: %v", skin, theme, err)
			}
		}
	}
}

func TestProfileExtendedCardsAndOptions(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	test.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(test)
	_, token := env.createUser(test, "extended@example.invalid", "member", "", false)

	now := time.Now().UTC()
	recent := now.Add(-2 * time.Hour)
	old60d := now.AddDate(0, 0, -60)
	cost := 123.456
	zeroCost := 0.0

	records := []protocol.UsageRecordDTO{
		{RecordedAt: recent, Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 6000, CostUSD: &cost},
		{RecordedAt: recent, Tool: "cursor", Model: "gpt-4o", InputTokens: 3000, CostUSD: &zeroCost},
		{RecordedAt: recent, Tool: "codex", Model: "o3", InputTokens: 2000, CostUSD: &zeroCost},
		{RecordedAt: recent, Tool: "gemini-cli", Model: "gemini-2.5-pro", InputTokens: 1500, CostUSD: &zeroCost},
		{RecordedAt: recent, Tool: "opencode", Model: "deepseek-r1", InputTokens: 1000, CostUSD: &zeroCost},
		{RecordedAt: recent, Tool: "cline", Model: "qwen3-coder", InputTokens: 500, CostUSD: &zeroCost},
		{RecordedAt: recent, Tool: "zed", Model: "llama-4-very-long-model-identifier-extra", InputTokens: 200, CostUSD: &zeroCost},
		{RecordedAt: old60d, Tool: "legacy-tool", Model: "legacy-model", InputTokens: 50000, CostUSD: &zeroCost},
	}
	env.addDeviceUsage(test, token, records...)

	// Publish initially with stats + trend + tools + models, breakdown_range=30d, show_cost=false, website set.
	page := protocol.ProfilePageSettings{
		Enabled:        true,
		Username:       "ext_user",
		Nickname:       "Ext User",
		Website:        "https://github.com/ext-user/",
		TimeZone:       "UTC",
		Stats:          true,
		Trend:          true,
		Tools:          true,
		Models:         true,
		BreakdownRange: "30d",
		ShowCost:       false,
	}
	resp := env.doJSON(test, http.MethodPut, profileSettingsPath, token, page)
	if resp.Code != http.StatusOK {
		test.Fatalf("publish extended profile: HTTP %d %s", resp.Code, resp.Body.String())
	}

	// HTML profile renders website and enabled cards, omits disabled heatmap.
	htmlResp := env.doJSON(test, http.MethodGet, "/u/ext_user?locale=en", "", nil)
	if htmlResp.Code != http.StatusOK {
		test.Fatalf("GET /u/ext_user: HTTP %d", htmlResp.Code)
	}
	htmlBody := htmlResp.Body.String()
	for _, want := range []string{
		`href="https://github.com/ext-user/"`,
		`github.com/ext-user`,
		`/u/ext_user/stats.svg`,
		`/u/ext_user/trend.svg`,
		`/u/ext_user/tools.svg`,
		`/u/ext_user/models.svg`,
	} {
		if !strings.Contains(htmlBody, want) {
			test.Fatalf("profile HTML missing %q", want)
		}
	}
	if strings.Contains(htmlBody, "heatmap.svg") {
		test.Fatal("disabled heatmap should not appear in profile HTML")
	}
	if r := env.doJSON(test, http.MethodGet, "/u/ext_user/heatmap.svg", "", nil); r.Code != http.StatusNotFound {
		test.Fatalf("disabled heatmap route should return 404, got %d", r.Code)
	}

	// Visitors cannot override show_cost or range on public cards.
	for _, forbidden := range []string{
		"/u/ext_user/stats.svg?show_cost=1",
		"/u/ext_user/tools.svg?range=all",
		"/u/ext_user/tools.svg?bg=red",
		"/u/ext_user/tools.svg?hide_border=maybe",
	} {
		if r := env.doJSON(test, http.MethodGet, forbidden, "", nil); r.Code != http.StatusBadRequest {
			test.Fatalf("expected 400 for %s, got %d", forbidden, r.Code)
		}
	}

	// With show_cost=false, stats.svg must NOT leak any cost.
	statsNoCost := env.doJSON(test, http.MethodGet, "/u/ext_user/stats.svg?locale=en&theme=light", "", nil)
	if statsNoCost.Code != http.StatusOK || strings.Contains(statsNoCost.Body.String(), "$") || strings.Contains(statsNoCost.Body.String(), "Est. cost") {
		test.Fatalf("show_cost=false leaked cost or failed: HTTP %d", statsNoCost.Code)
	}

	// 30d tools card excludes 60d-old legacy-tool and groups 7 recent tools into Top 5 + Other.
	tools30 := env.doJSON(test, http.MethodGet, "/u/ext_user/tools.svg?locale=en&theme=light&hide_border=1&bg=transparent", "", nil)
	if tools30.Code != http.StatusOK {
		test.Fatalf("tools.svg 30d: HTTP %d %s", tools30.Code, tools30.Body.String())
	}
	toolsSVG := tools30.Body.String()
	for _, want := range []string{`width="760"`, `fill="none" stroke="none"`, "Last 30 days", "claude-code", "Other"} {
		if !strings.Contains(toolsSVG, want) {
			test.Fatalf("tools.svg missing %q", want)
		}
	}
	if strings.Contains(toolsSVG, "legacy-tool") {
		test.Fatal("30d tools card must not include 60d-old legacy-tool")
	}

	// Models card renders cleanly and trend card renders 30 bars.
	modelsResp := env.doJSON(test, http.MethodGet, "/u/ext_user/models.svg?locale=zh", "", nil)
	if modelsResp.Code != http.StatusOK || !strings.Contains(modelsResp.Body.String(), "claude-sonnet-4") || !strings.Contains(modelsResp.Body.String(), "其他") {
		test.Fatalf("models.svg unexpected: HTTP %d", modelsResp.Code)
	}
	trendResp := env.doJSON(test, http.MethodGet, "/u/ext_user/trend.svg?locale=zh&theme=dark", "", nil)
	var trendParsed struct {
		Rects []struct {
			Width int `xml:"width,attr"`
		} `xml:"rect"`
	}
	if trendResp.Code != http.StatusOK || xml.Unmarshal(trendResp.Body.Bytes(), &trendParsed) != nil || len(trendParsed.Rects) != 1+30 {
		test.Fatalf("trend.svg expected 1 background + 30 day bars, got HTTP %d rects=%d", trendResp.Code, len(trendParsed.Rects))
	}

	// Prune records older than 7 days, switch breakdown_range=all & show_cost=true -> archived legacy-tool and cost appear.
	if _, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 7); err != nil {
		test.Fatalf("prune records: %v", err)
	}
	page.BreakdownRange = "all"
	page.ShowCost = true
	if r := env.doJSON(test, http.MethodPut, profileSettingsPath, token, page); r.Code != http.StatusOK {
		test.Fatalf("update profile to all+show_cost: HTTP %d %s", r.Code, r.Body.String())
	}
	toolsAll := env.doJSON(test, http.MethodGet, "/u/ext_user/tools.svg?locale=en", "", nil)
	if toolsAll.Code != http.StatusOK || !strings.Contains(toolsAll.Body.String(), "legacy-tool") || !strings.Contains(toolsAll.Body.String(), "All time") {
		test.Fatalf("all-time tools card should include archived legacy-tool: HTTP %d", toolsAll.Code)
	}
	wantExtCost := formatProfileUSD(
		env.pricingSvc.CalculateCost("claude-sonnet-4", 6000, 0, 0, 0) +
			env.pricingSvc.CalculateCost("gpt-4o", 3000, 0, 0, 0) +
			env.pricingSvc.CalculateCost("o3", 2000, 0, 0, 0) +
			env.pricingSvc.CalculateCost("gemini-2.5-pro", 1500, 0, 0, 0) +
			env.pricingSvc.CalculateCost("deepseek-r1", 1000, 0, 0, 0) +
			env.pricingSvc.CalculateCost("qwen3-coder", 500, 0, 0, 0),
	)
	statsWithCost := env.doJSON(test, http.MethodGet, "/u/ext_user/stats.svg?locale=en&theme=light", "", nil)
	if statsWithCost.Code != http.StatusOK || !strings.Contains(statsWithCost.Body.String(), "Est. cost") || !strings.Contains(statsWithCost.Body.String(), wantExtCost) {
		test.Fatalf("show_cost=true stats card missing formatted cost %q: HTTP %d\n%s", wantExtCost, statsWithCost.Code, statsWithCost.Body.String())
	}

	// Authenticated preview endpoint supports range/show_cost/hide_border/bg with strict validation.
	authPreview := env.doJSON(test, http.MethodGet, "/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&show_cost=1&hide_border=1&bg=transparent", token, nil)
	if authPreview.Code != http.StatusOK || !strings.Contains(authPreview.Body.String(), "估算费用") || !strings.Contains(authPreview.Body.String(), `fill="none" stroke="none"`) {
		test.Fatalf("authenticated preview options failed: HTTP %d", authPreview.Code)
	}
	for _, invalid := range []string{
		"/api/tokenpulse/me/card.svg?kind=heatmap&locale=zh&theme=auto&tz=UTC&show_cost=1",
		"/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&range=30d",
		"/api/tokenpulse/me/card.svg?kind=tools&locale=zh&theme=auto&tz=UTC&range=7d",
		"/api/tokenpulse/me/card.svg?kind=tools&locale=zh&theme=auto&tz=UTC&bg=white",
	} {
		if r := env.doJSON(test, http.MethodGet, invalid, token, nil); r.Code != http.StatusBadRequest {
			test.Fatalf("expected 400 for invalid auth card query %s, got %d", invalid, r.Code)
		}
	}
}

func TestProfileCardBreakdownRankings(test *testing.T) {
	env := newTestEnv(test)
	user, auth := env.createUser(test, "ranking@example.invalid", "member", "", false)
	now := time.Now().UTC()
	recent, older := now.AddDate(0, 0, -1), now.AddDate(0, 0, -60)
	// Both aliases rank below the raw top five, but together they lead the model ranking.
	env.addDeviceUsage(test, auth,
		protocol.UsageRecordDTO{RecordedAt: recent, Tool: "tool-a", Model: "beta", InputTokens: 90},
		protocol.UsageRecordDTO{RecordedAt: recent, Tool: "tool-b", Model: "gamma", OutputTokens: 80},
		protocol.UsageRecordDTO{RecordedAt: recent, Tool: "tool-c", Model: "delta", InputTokens: 70},
		protocol.UsageRecordDTO{RecordedAt: recent, Tool: "tool-d", Model: "epsilon", InputTokens: 60},
		protocol.UsageRecordDTO{RecordedAt: recent, Tool: "idle", Model: "idle"},
		protocol.UsageRecordDTO{RecordedAt: older, Tool: "tool-e", Model: "zeta", InputTokens: 55},
		protocol.UsageRecordDTO{RecordedAt: older, Tool: "tool-f", Model: "vendor/ALPHA-latest", CacheReadTokens: 51},
		protocol.UsageRecordDTO{RecordedAt: older, Tool: "tool-g", Model: "alpha-20260101", CacheWriteTokens: 44},
		protocol.UsageRecordDTO{RecordedAt: now.AddDate(0, 0, -400), Tool: "tool-h", Model: "eta", InputTokens: 50},
	)
	stats, err := queryProfileActivity(test.Context(), env.app, env.pricingSvc, user.Id, now)
	if err != nil {
		test.Fatal(err)
	}
	if stats.totalTokens != 500 {
		test.Fatalf("stats total = %d, want 500", stats.totalTokens)
	}
	check := func(kind, period string, total int64, want []profileBreakdownItem) profileBreakdown {
		test.Helper()
		got, err := queryProfileBreakdown(test.Context(), env.app, user.Id, kind, period, now)
		if err != nil {
			test.Fatal(err)
		}
		if got.totalTokens != total || !slices.Equal(got.items, want) {
			test.Fatalf("%s/%s = %d %+v, want %d %+v", kind, period, got.totalTokens, got.items, total, want)
		}
		return got
	}

	six := []profileBreakdownItem{
		{Name: "alpha", Tokens: 95}, {Name: "beta", Tokens: 90}, {Name: "gamma", Tokens: 80},
		{Name: "delta", Tokens: 70}, {Name: "epsilon", Tokens: 60}, {Name: "zeta", Tokens: 55},
	}
	check("models", "365d", 450, six)
	models := check("models", "all", stats.totalTokens, append(slices.Clone(six[:5]), profileBreakdownItem{Other: true, Tokens: 105}))
	// Other exceeds the leading model but must remain the last row.
	modelSVG := string(renderProfileBreakdownCard(protocol.ProfileCardQuery{Kind: "models", Locale: "en", Range: "all"}, models))
	for _, want := range []string{
		"alpha", "19.0% · 95", "beta", "18.0% · 90", "gamma", "16.0% · 80",
		"delta", "14.0% · 70", "epsilon", "12.0% · 60", "Other", "21.0% · 105", "Total 500 tokens",
	} {
		var found bool
		_, modelSVG, found = strings.Cut(modelSVG, ">"+want+"</text>")
		if !found {
			test.Fatalf("models SVG missing or out of order: %q", want)
		}
	}

	four := []profileBreakdownItem{
		{Name: "tool-a", Tokens: 90}, {Name: "tool-b", Tokens: 80},
		{Name: "tool-c", Tokens: 70}, {Name: "tool-d", Tokens: 60},
	}
	recentTools := check("tools", "30d", 300, four)
	tools := check("tools", "all", stats.totalTokens, append(four,
		profileBreakdownItem{Name: "tool-e", Tokens: 55}, profileBreakdownItem{Other: true, Tokens: 145}))
	for _, breakdown := range []profileBreakdown{models, tools} {
		got := collapseBreakdownItems(breakdown.items, 4)
		if len(got) != 4 || !slices.Equal(got[:3], breakdown.items[:3]) || !got[3].Other {
			test.Fatalf("expected top three + Other for %+v, got %+v", breakdown.items, got)
		}
		var total int64
		for _, item := range got {
			total += item.Tokens
		}
		if total != stats.totalTokens {
			test.Fatalf("folded total = %d, stats = %d for %+v", total, stats.totalTokens, got)
		}
	}
	options := protocol.ProfileCardQuery{Kind: "overview", Locale: "en", Range: "30d"}
	svg := string(renderProfileOverviewCard(options, stats, recentTools))
	for _, tool := range four {
		if !strings.Contains(svg, ">"+tool.Name+"</text>") {
			test.Errorf("four-tool overview missing %s", tool.Name)
		}
	}
	if strings.Contains(svg, ">Other</text>") {
		test.Error("four-tool overview should not have Other")
	}
	options.Range = "all"
	svg = string(renderProfileOverviewCard(options, stats, tools))
	for _, want := range []string{">500</text>", ">tool-a</text>", ">tool-b</text>", ">tool-c</text>", ">Other</text>", ">52.0%</text>"} {
		if !strings.Contains(svg, want) {
			test.Errorf("overview missing %q", want)
		}
	}
	if strings.Contains(svg, "tool-d") {
		test.Error("overview should fold the fourth tool into Other")
	}
}

func TestProfileOverviewBadgeSkinsAndAppearance(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	test.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(test)
	_, token := env.createUser(test, "skins@example.invalid", "member", "", false)

	now := time.Now().UTC()
	recent := now.Add(-1 * time.Hour)
	cost := 42.5
	env.addDeviceUsage(test, token,
		protocol.UsageRecordDTO{RecordedAt: recent, Tool: "claude-code", Model: "claude-sonnet-4-20250514", InputTokens: 5000, OutputTokens: 2000, CacheReadTokens: 5000, CacheWriteTokens: 0, CostUSD: &cost},
		protocol.UsageRecordDTO{RecordedAt: now.AddDate(0, 0, -40), Tool: "old-tool", Model: "old-model", InputTokens: 9000},
	)

	// Publish overview + badge + stats + tools with 30d range and show_cost=false.
	page := protocol.ProfilePageSettings{
		Enabled:        true,
		Username:       "showcase_1",
		Nickname:       "Showcase",
		TimeZone:       "UTC",
		Overview:       true,
		Stats:          true,
		Tools:          true,
		Badge:          true,
		BreakdownRange: "30d",
		ShowCost:       false,
	}
	if r := env.doJSON(test, http.MethodPut, profileSettingsPath, token, page); r.Code != http.StatusOK {
		test.Fatalf("publish showcase profile: HTTP %d %s", r.Code, r.Body.String())
	}

	// Public HTML page respects skin parameter and renders badge row + overview without fixed height distortion.
	pageResp := env.doJSON(test, http.MethodGet, "/u/showcase_1?locale=en&theme=dark&skin=tokyo", "", nil)
	if pageResp.Code != http.StatusOK {
		test.Fatalf("GET public page with skin=tokyo: HTTP %d", pageResp.Code)
	}
	pageHTML := pageResp.Body.String()
	for _, want := range []string{`#16161e`, `/u/showcase_1/badge.svg?locale=en&amp;theme=dark&amp;metric=tokens&amp;skin=tokyo`, `/u/showcase_1/overview.svg?locale=en&amp;theme=dark&amp;skin=tokyo`} {
		if !strings.Contains(pageHTML, want) {
			test.Fatalf("public profile HTML missing %q", want)
		}
	}

	// Overview card hides cost when show_cost=false, locks 30d tool range, and changes height with compact=1.
	ovStd := env.doJSON(test, http.MethodGet, "/u/showcase_1/overview.svg?locale=en&theme=dark&skin=dracula&accent=3b82f6", "", nil)
	if ovStd.Code != http.StatusOK {
		test.Fatalf("overview.svg failed: HTTP %d %s", ovStd.Code, ovStd.Body.String())
	}
	ovBody := ovStd.Body.String()
	var ovParsed struct {
		Width  int `xml:"width,attr"`
		Height int `xml:"height,attr"`
	}
	if err := xml.Unmarshal(ovStd.Body.Bytes(), &ovParsed); err != nil || ovParsed.Width != 760 || ovParsed.Height != profileOverviewHeight {
		test.Fatalf("unexpected overview SVG dimensions: %+v err=%v", ovParsed, err)
	}
	for _, want := range []string{"#282a36", "#3b82f6", "claude-code", "Cache 26.3%"} {
		if !strings.Contains(ovBody, want) {
			test.Fatalf("overview.svg missing %q", want)
		}
	}
	for _, forbidden := range []string{"$", "Est. cost", "old-tool", `font-weight="650"`, "Trial", "试行"} {
		if strings.Contains(ovBody, forbidden) {
			test.Fatalf("overview.svg should not contain %q", forbidden)
		}
	}

	ovCompact := env.doJSON(test, http.MethodGet, "/u/showcase_1/overview.svg?locale=zh&theme=light&compact=1", "", nil)
	if ovCompact.Code != http.StatusOK || xml.Unmarshal(ovCompact.Body.Bytes(), &ovParsed) != nil || ovParsed.Height != profileOverviewCompactH {
		test.Fatalf("compact overview.svg unexpected: HTTP %d height=%d", ovCompact.Code, ovParsed.Height)
	}

	// Stats card includes composition and accurate cache hit rate (5000 / (5000+9000+5000) = 26.3%).
	statsResp := env.doJSON(test, http.MethodGet, "/u/showcase_1/stats.svg?locale=en&theme=light", "", nil)
	if statsResp.Code != http.StatusOK || !strings.Contains(statsResp.Body.String(), "Token composition") || !strings.Contains(statsResp.Body.String(), "Cache hit 26.3%") {
		test.Fatalf("stats.svg missing composition or cache hit rate: HTTP %d", statsResp.Code)
	}

	// Breakdown card adapts height to item count (1 item in 30d vs 2 items in all-time).
	tools1 := env.doJSON(test, http.MethodGet, "/api/tokenpulse/me/card.svg?kind=tools&locale=en&theme=light&tz=UTC&range=30d", token, nil)
	tools2 := env.doJSON(test, http.MethodGet, "/api/tokenpulse/me/card.svg?kind=tools&locale=en&theme=light&tz=UTC&range=all", token, nil)
	var h1, h2 struct {
		Height int `xml:"height,attr"`
	}
	if tools1.Code != http.StatusOK || tools2.Code != http.StatusOK || xml.Unmarshal(tools1.Body.Bytes(), &h1) != nil || xml.Unmarshal(tools2.Body.Bytes(), &h2) != nil || h1.Height >= h2.Height {
		test.Fatalf("expected tools.svg height to scale with item count: h1=%d h2=%d", h1.Height, h2.Height)
	}

	// Badge card supports all 4 metrics, compact height, and never exposes cost.
	for _, metric := range []string{"tokens", "30d", "streak", "active"} {
		resp := env.doJSON(test, http.MethodGet, "/u/showcase_1/badge.svg?locale=en&theme=auto&metric="+metric, "", nil)
		var bParsed struct {
			Width  int `xml:"width,attr"`
			Height int `xml:"height,attr"`
		}
		if resp.Code != http.StatusOK || xml.Unmarshal(resp.Body.Bytes(), &bParsed) != nil || bParsed.Height != profileBadgeHeight || bParsed.Width < 80 {
			test.Fatalf("badge.svg metric=%s failed: HTTP %d parsed=%+v", metric, resp.Code, bParsed)
		}
		if strings.Contains(resp.Body.String(), "$") || strings.Contains(resp.Body.String(), "42.5") {
			test.Fatalf("badge.svg metric=%s leaked cost", metric)
		}
	}
	badgeCompact := env.doJSON(test, http.MethodGet, "/u/showcase_1/badge.svg?locale=zh&theme=dark&skin=nord&compact=1", "", nil)
	var bcParsed struct {
		Height int `xml:"height,attr"`
	}
	if badgeCompact.Code != http.StatusOK || xml.Unmarshal(badgeCompact.Body.Bytes(), &bcParsed) != nil || bcParsed.Height != profileBadgeCompactHeight {
		test.Fatalf("compact badge.svg unexpected: HTTP %d height=%d", badgeCompact.Code, bcParsed.Height)
	}

	// Enabling show_cost reveals formatted USD cost on overview.svg.
	// Persisting appearance defaults (skin, accent, theme, compact, hide_border, transparent_bg) and multi-selected badge_metrics applies automatically to /u/:username and /u/:username/:card.svg without query params.
	page.ShowCost = true
	page.Theme = "dark"
	page.Skin = "nord"
	page.Accent = "ec4899"
	page.Compact = true
	page.HideBorder = true
	page.TransparentBg = true
	page.BadgeMetrics = []string{"active", "tokens"}
	if r := env.doJSON(test, http.MethodPut, profileSettingsPath, token, page); r.Code != http.StatusOK {
		test.Fatalf("update persisted appearance and badge_metrics: HTTP %d %s", r.Code, r.Body.String())
	}
	var persisted protocol.ProfilePageSettings
	if r := env.doJSON(test, http.MethodGet, profileSettingsPath, token, nil); r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &persisted) != nil {
		test.Fatalf("read persisted settings: HTTP %d", r.Code)
	}
	if persisted.Theme != "dark" || persisted.Skin != "nord" || persisted.Accent != "ec4899" || !persisted.Compact || !persisted.HideBorder || !persisted.TransparentBg || !reflect.DeepEqual(persisted.BadgeMetrics, []string{"tokens", "active"}) {
		test.Fatalf("unexpected persisted appearance/badge settings: %+v", persisted)
	}
	defaultPage := env.doJSON(test, http.MethodGet, "/u/showcase_1", "", nil)
	if defaultPage.Code != http.StatusOK {
		test.Fatalf("GET /u/showcase_1 with persisted defaults: HTTP %d", defaultPage.Code)
	}
	defaultHTML := defaultPage.Body.String()
	for _, want := range []string{`class="dark"`, `#242933`, `#ec4899`, `metric=tokens`, `metric=active`, `height="22"`} {
		if !strings.Contains(defaultHTML, want) {
			test.Fatalf("persisted default profile HTML missing %q", want)
		}
	}
	for _, absent := range []string{`metric=30d`, `metric=streak`} {
		if strings.Contains(defaultHTML, absent) {
			test.Fatalf("unselected badge metric %q should not appear on public page", absent)
		}
	}
	ovCost := env.doJSON(test, http.MethodGet, "/u/showcase_1/overview.svg?locale=en", "", nil)
	if ovCost.Code != http.StatusOK {
		test.Fatalf("overview.svg with persisted defaults failed: HTTP %d", ovCost.Code)
	}
	ovCostBody := ovCost.Body.String()
	wantShowcaseCost := formatProfileUSD(env.pricingSvc.CalculateCost("claude-sonnet-4-20250514", 5000, 2000, 5000, 0))
	for _, want := range []string{wantShowcaseCost, "#ec4899", `fill="none" stroke="none"`} {
		if !strings.Contains(ovCostBody, want) {
			test.Fatalf("overview.svg missing persisted default %q", want)
		}
	}
	var ovCompactParsed struct {
		Height int `xml:"height,attr"`
	}
	if xml.Unmarshal(ovCost.Body.Bytes(), &ovCompactParsed) != nil || ovCompactParsed.Height != profileOverviewCompactH {
		test.Fatalf("expected persisted compact overview height=%d, got %d", profileOverviewCompactH, ovCompactParsed.Height)
	}

	// Reject invalid persisted appearance/badge_metrics on PUT /api/tokenpulse/me/page.
	for _, mutate := range []func(*protocol.ProfilePageSettings){
		func(p *protocol.ProfilePageSettings) { p.Theme = "neon" },
		func(p *protocol.ProfilePageSettings) { p.Skin = "unknown" },
		func(p *protocol.ProfilePageSettings) { p.Accent = "xyz123" },
		func(p *protocol.ProfilePageSettings) { p.BadgeMetrics = []string{"cost"} },
	} {
		bad := page
		mutate(&bad)
		if r := env.doJSON(test, http.MethodPut, profileSettingsPath, token, bad); r.Code != http.StatusBadRequest {
			test.Fatalf("expected 400 for invalid persisted profile appearance, got %d", r.Code)
		}
	}

	// Strict 400 validation for invalid new parameters on both public and authenticated endpoints.
	for _, invalid := range []string{
		"/u/showcase_1?skin=invalid",
		"/u/showcase_1/overview.svg?show_cost=1",
		"/u/showcase_1/overview.svg?range=all",
		"/u/showcase_1/stats.svg?skin=unknown",
		"/u/showcase_1/stats.svg?accent=red",
		"/u/showcase_1/stats.svg?accent=%233b82f6",
		"/u/showcase_1/stats.svg?compact=maybe",
		"/u/showcase_1/stats.svg?metric=tokens",
		"/u/showcase_1/badge.svg?metric=cost",
	} {
		if r := env.doJSON(test, http.MethodGet, invalid, "", nil); r.Code != http.StatusBadRequest {
			test.Fatalf("expected 400 for public %s, got %d", invalid, r.Code)
		}
	}
	for _, invalid := range []string{
		"/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&skin=bad",
		"/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&accent=12345",
		"/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&compact=yes",
		"/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&metric=tokens",
		"/api/tokenpulse/me/card.svg?kind=badge&locale=zh&theme=auto&tz=UTC&metric=cost",
		"/api/tokenpulse/me/card.svg?kind=badge&locale=zh&theme=auto&tz=UTC&show_cost=1",
		"/api/tokenpulse/me/card.svg?kind=badge&locale=zh&theme=auto&tz=UTC&range=30d",
	} {
		if r := env.doJSON(test, http.MethodGet, invalid, token, nil); r.Code != http.StatusBadRequest {
			test.Fatalf("expected 400 for auth %s, got %d", invalid, r.Code)
		}
	}
}

func TestProfileBrandIconsRenderingAndSafety(test *testing.T) {
	urlRefRe := regexp.MustCompile(`url\(#([^)]+)\)`)
	whiteFillRe := regexp.MustCompile(`(?i)fill="(?:#fff|#ffffff|white)"`)
	paintAttrRe := regexp.MustCompile(`(?:fill|stroke)="`)

	checkIcon := func(label string, def profileBrandIconDef) {
		test.Helper()
		if def.viewBox == "" || def.body == "" {
			test.Fatalf("empty icon definition for %s", label)
		}
		if strings.Contains(def.fill, "url(#") {
			test.Fatalf("outer fill must not reference url(#...) before ID scoping in %s", label)
		}
		if def.fill == "" && !paintAttrRe.MatchString(def.body) {
			test.Fatalf("icon has neither outer fill nor inner paint in %s", label)
		}
		lower := strings.ToLower(def.body)
		for _, forbidden := range []string{"href=", "<script", "<image", "<foreignobject", "data:image"} {
			if strings.Contains(lower, forbidden) {
				test.Fatalf("forbidden token %q in icon %s", forbidden, label)
			}
		}
		if !strings.Contains(lower, "<mask") && whiteFillRe.MatchString(def.body) {
			test.Fatalf("non-mask white fill found in icon %s", label)
		}
		scoped := scopeProfileSVGIconBody(def.body, "test0")
		defined := make(map[string]struct{})
		for _, m := range profileSVGIDAttrRe.FindAllStringSubmatch(scoped, -1) {
			defined[m[1]] = struct{}{}
		}
		for _, m := range urlRefRe.FindAllStringSubmatch(scoped, -1) {
			if _, ok := defined[m[1]]; !ok {
				test.Fatalf("dangling url(#%s) after scoping in %s", m[1], label)
			}
		}
		var doc struct {
			XMLName xml.Name `xml:"svg"`
		}
		wrapped := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="` + def.viewBox + `">` + scoped + `</svg>`
		if err := xml.Unmarshal([]byte(wrapped), &doc); err != nil {
			test.Fatalf("icon %s is not valid XML: %v", label, err)
		}
	}

	for key, def := range profileModelIcons {
		checkIcon("model:"+key, def)
	}
	for key, def := range profileToolIcons {
		checkIcon("tool:"+key, def)
	}

	// Key resolution parity checks
	for model, want := range map[string]string{
		"claude-sonnet-4-5-20250929":     "claude",
		"gpt-4.1":                        "openai",
		"gemini-2.5-pro":                 "gemini",
		"google/gemma-3-27b":             "gemma",
		"glm-4.5":                        "glm",
		"hy4flash":                       "hunyuan",
		"mai-code-2-Flash":               "microsoft",
		"vertex_ai/meta/muse-spark-1.3":  "llama",
		"ollama/custom-local":            "ollama",
		"my-private-internal-model-name": "",
	} {
		if got := resolveProfileModelIconKey(model); got != want {
			test.Fatalf("resolveProfileModelIconKey(%q) = %q, want %q", model, got, want)
		}
	}
	for tool, want := range map[string]string{
		"claude-code":      "claude-code",
		"codex":            "codex",
		"gemini-cli":       "gemini-cli",
		"workbuddy":        "workbuddy",
		"deepseek-harness": "deepseek-harness",
		"deepseek_harness": "deepseek-harness",
		"roocode":          "roo-code",
		"unknown-cli":      "",
	} {
		if got := resolveProfileToolIconKey(tool); got != want {
			test.Fatalf("resolveProfileToolIconKey(%q) = %q, want %q", tool, got, want)
		}
	}
	if dsh := profileToolIcons["deepseek-harness"]; dsh.fill != "currentColor" || dsh == profileModelIcons["deepseek"] {
		test.Fatalf("expected deepseek-harness to use dedicated currentColor monochrome icon, got %+v", dsh)
	}

	// Render overview.svg, tools.svg, and models.svg with duplicate gradient brands and verify valid XML + unique IDs + auto theme CSS.
	env := newTestEnv(test)
	_, token := env.createUser(test, "icons@example.invalid", "member", "", false)
	now := time.Now().UTC()
	env.addDeviceUsage(test, token,
		protocol.UsageRecordDTO{RecordedAt: now, Tool: "claude-code", Model: "gemini-2.5-pro", InputTokens: 5000, OutputTokens: 1000},
		protocol.UsageRecordDTO{RecordedAt: now, Tool: "gemini-cli", Model: "gemini-2.5-flash", InputTokens: 4000, OutputTokens: 800},
		protocol.UsageRecordDTO{RecordedAt: now, Tool: "codex", Model: "hy4flash", InputTokens: 3000, OutputTokens: 600},
		protocol.UsageRecordDTO{RecordedAt: now, Tool: "workbuddy", Model: "mai-code-2-Flash", InputTokens: 2000, OutputTokens: 400},
		protocol.UsageRecordDTO{RecordedAt: now, Tool: "custom-unknown-cli", Model: "private-internal-v1", InputTokens: 1000, OutputTokens: 200},
	)

	for _, tc := range []struct {
		name string
		path string
	}{
		{"tools-auto", "/api/tokenpulse/me/card.svg?kind=tools&locale=zh&theme=auto&tz=UTC"},
		{"tools-compact-dark", "/api/tokenpulse/me/card.svg?kind=tools&locale=en&theme=dark&compact=1&tz=UTC"},
		{"models-auto", "/api/tokenpulse/me/card.svg?kind=models&locale=zh&theme=auto&tz=UTC"},
		{"models-light", "/api/tokenpulse/me/card.svg?kind=models&locale=en&theme=light&tz=UTC"},
		{"overview-auto", "/api/tokenpulse/me/card.svg?kind=overview&locale=zh&theme=auto&tz=UTC"},
		{"overview-compact-dark", "/api/tokenpulse/me/card.svg?kind=overview&locale=en&theme=dark&compact=1&tz=UTC"},
	} {
		resp := env.doJSON(test, http.MethodGet, tc.path, token, nil)
		if resp.Code != http.StatusOK {
			test.Fatalf("%s: HTTP %d %s", tc.name, resp.Code, resp.Body.String())
		}
		svg := resp.Body.String()
		var parsed struct {
			XMLName xml.Name `xml:"http://www.w3.org/2000/svg svg"`
		}
		if err := xml.Unmarshal(resp.Body.Bytes(), &parsed); err != nil {
			test.Fatalf("%s: invalid XML: %v", tc.name, err)
		}
		if strings.Count(svg, "<svg ") < 4 {
			test.Fatalf("%s: expected embedded nested brand icon <svg> elements", tc.name)
		}
		for _, forbidden := range []string{"href=", "<script", "<image", "<foreignObject"} {
			if strings.Contains(svg, forbidden) {
				test.Fatalf("%s: unexpected forbidden token %q", tc.name, forbidden)
			}
		}
		// Ensure every id="..." inside the rendered card is globally unique and all url(#...) resolve.
		seenIDs := make(map[string]int)
		for _, m := range profileSVGIDAttrRe.FindAllStringSubmatch(svg, -1) {
			seenIDs[m[1]]++
			if seenIDs[m[1]] > 1 {
				test.Fatalf("%s: duplicate SVG id %q across embedded icons", tc.name, m[1])
			}
		}
		for _, m := range urlRefRe.FindAllStringSubmatch(svg, -1) {
			if seenIDs[m[1]] == 0 {
				test.Fatalf("%s: dangling url(#%s) in rendered card", tc.name, m[1])
			}
		}
		if strings.Contains(tc.path, "theme=auto") && !strings.Contains(svg, ".icon-ink{color:var(--ink)}") {
			test.Fatalf("%s: auto theme SVG missing .icon-ink adaptive CSS rule", tc.name)
		}
	}
}

func TestProfileCardCostStates(test *testing.T) {
	env := newTestEnv(test)
	for _, price := range []protocol.UpdateModelPriceRequest{
		{Model: "card-paid", InputCostPerToken: 0.125},
		{Model: "card-zero"},
	} {
		if _, err := env.pricingSvc.UpsertManualPrice(price); err != nil {
			test.Fatal(err)
		}
	}
	now := time.Now().UTC()
	recent := now.Add(-time.Hour)
	paid := protocol.UsageRecordDTO{RecordedAt: recent, Model: "card-paid", InputTokens: 10}
	missing := protocol.UsageRecordDTO{RecordedAt: recent, Model: "card-unpriced", OutputTokens: 20}
	zero := protocol.UsageRecordDTO{RecordedAt: recent, Model: "card-zero", InputTokens: 30}
	for _, tc := range []struct {
		name        string
		records     []protocol.UsageRecordDTO
		cost        float64
		partial     bool
		unavailable bool
		text        string
	}{
		{name: "partial", records: []protocol.UsageRecordDTO{paid, missing}, cost: 1.25, partial: true, text: "$1.25+"},
		{name: "unavailable", records: []protocol.UsageRecordDTO{missing}, unavailable: true, text: "—"},
		{name: "zero", records: []protocol.UsageRecordDTO{zero}, text: "$0.00"},
		{name: "complete", records: []protocol.UsageRecordDTO{paid, zero, {RecordedAt: recent, Model: missing.Model}}, cost: 1.25, text: "$1.25"},
	} {
		test.Run(tc.name, func(t *testing.T) {
			user, auth := env.createUser(t, tc.name+"@example.invalid", "member", "", false)
			env.addDeviceUsage(t, auth, tc.records...)
			activity, err := queryProfileActivity(t.Context(), env.app, env.pricingSvc, user.Id, now)
			if err != nil {
				t.Fatal(err)
			}
			if activity.totalCostUSD != tc.cost || activity.costPartial != tc.partial || activity.costUnavailable != tc.unavailable {
				t.Fatalf("cost=%v partial=%t unavailable=%t, want %v/%t/%t", activity.totalCostUSD, activity.costPartial,
					activity.costUnavailable, tc.cost, tc.partial, tc.unavailable)
			}
			checkSVG := func(opts protocol.ProfileCardQuery, label string, data []byte) {
				t.Helper()
				svg := string(data)
				if !strings.Contains(svg, ">"+strconv.FormatInt(activity.totalTokens, 10)+"</text>") {
					t.Errorf("%s/%s compact=%t showCost=%t: missing token total", opts.Kind, opts.Locale, opts.Compact, opts.ShowCost)
				}
				costValues := strings.Count(svg, "$") + strings.Count(svg, ">—</text>")
				if !opts.ShowCost {
					if costValues != 0 || strings.Contains(svg, "Est. cost") || strings.Contains(svg, "估算费用") || strings.Contains(svg, "USD") {
						t.Errorf("%s/%s compact=%t: cost visible with ShowCost off", opts.Kind, opts.Locale, opts.Compact)
					}
					return
				}
				if costValues != 1 || !strings.Contains(svg, ">"+label+"</text>") || !strings.Contains(svg, ">"+tc.text+"</text>") {
					t.Errorf("%s/%s compact=%t: want %q and %q", opts.Kind, opts.Locale, opts.Compact, label, tc.text)
				}
			}
			for locale, label := range map[string]string{"en": "Est. cost", "zh": "估算费用"} {
				for _, compact := range []bool{false, true} {
					for _, show := range []bool{true, false} {
						opts := protocol.ProfileCardQuery{Kind: "stats", Locale: locale, Compact: compact, ShowCost: show}
						checkSVG(opts, label, renderProfileCard(opts, activity))
						opts.Kind = "overview"
						checkSVG(opts, label, renderProfileOverviewCard(opts, activity, profileBreakdown{}))
					}
				}
			}
		})
	}

	test.Run("archived", func(t *testing.T) {
		user, auth := env.createUser(t, "archived@example.invalid", "member", "", false)
		historical := paid
		historical.RecordedAt = now.AddDate(0, 0, -30)
		env.addDeviceUsage(t, auth, historical)
		if count, err := migrations.PruneExpiredUsageRecords(t.Context(), env.app, 7); err != nil || count != 1 {
			t.Fatalf("archive count=%d, err=%v", count, err)
		}
		if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: paid.Model, InputCostPerToken: 0.25}); err != nil {
			t.Fatal(err)
		}
		activity, err := queryProfileActivity(t.Context(), env.app, env.pricingSvc, user.Id, now)
		if err != nil {
			t.Fatal(err)
		}
		if activity.totalCostUSD != 1.25 || activity.costPartial || activity.costUnavailable {
			t.Fatalf("archived cost=%v partial=%t unavailable=%t, want original complete $1.25",
				activity.totalCostUSD, activity.costPartial, activity.costUnavailable)
		}
	})
}

func TestProfileCardArchivedPricing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		free    bool
		legacy  bool
		wantUSD float64
		label   string
	}{
		{name: "free archive", free: true, label: "$0.00"},
		{name: "legacy zero archive", free: true, legacy: true, label: "—"},
		{name: "unpriced archive with paid detail", wantUSD: 1.25, label: "$1.25+"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			user, auth := env.createUser(t, "archive-card"+"@example.invalid", "member", "", false)
			const model = "card-archive"
			if tc.free {
				if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model}); err != nil {
					t.Fatal(err)
				}
			}
			now := time.Now().UTC()
			device := env.addDeviceUsage(t, auth, protocol.UsageRecordDTO{
				Model: model, InputTokens: 30, RecordedAt: now.AddDate(0, 0, -45),
			})
			prunePricingRecords(t, env, 1)
			if tc.legacy {
				// Older rollups stored the zero amount without pricing provenance.
				if _, err := env.app.DB().NewQuery(`UPDATE usage_hourly_rollups
					SET archived_free_tokens = 0, archived_unpriced_tokens = 0
					WHERE owner = {:owner} AND cost_usd = 0`).Bind(dbx.Params{"owner": user.Id}).Execute(); err != nil {
					t.Fatal(err)
				}
			}
			// A later price for the same model must not reprice the archive.
			if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 0.125}); err != nil {
				t.Fatal(err)
			}
			wantTokens := int64(30)
			if !tc.free {
				env.ingestRecords(t, device.DeviceToken, []protocol.UsageRecordDTO{{
					DedupKey: "recent", Tool: "codex", Model: model, InputTokens: 10, RecordedAt: now.Add(-time.Hour),
				}})
				wantTokens += 10
			}
			got, err := queryProfileActivity(t.Context(), env.app, env.pricingSvc, user.Id, now)
			if err != nil {
				t.Fatal(err)
			}
			if got.totalTokens != wantTokens || got.totalCostUSD != tc.wantUSD || got.costUnavailable != tc.legacy || got.costPartial != !tc.free {
				t.Fatalf("tokens=%d cost=%g unavailable=%t partial=%t, want %d and %s",
					got.totalTokens, got.totalCostUSD, got.costUnavailable, got.costPartial, wantTokens, tc.label)
			}
			svg := renderProfileCard(protocol.ProfileCardQuery{Kind: "stats", Locale: "en", ShowCost: true}, got)
			if !strings.Contains(string(svg), ">"+tc.label+"</text>") {
				t.Errorf("missing archived cost label %q", tc.label)
			}
		})
	}
}

func TestProfileCardUnifiedPricingFallbackUnavailableAndCacheInvalidation(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	test.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(test)
	_, adminTok := env.createUser(test, "card-admin@example.invalid", "admin", "", false)
	_, unpricedTok := env.createUser(test, "card-unpriced@example.invalid", "member", "", false)

	now := time.Now().UTC()
	recent := now.Add(-30 * time.Minute)

	// 1. User with only unpriced model must render "—" (not "$0.00") when show_cost=true.
	env.addDeviceUsage(test, unpricedTok, protocol.UsageRecordDTO{
		RecordedAt:  recent,
		Tool:        "claude-code",
		Model:       "totally-unpriced-card-model",
		InputTokens: 100_000,
	})
	unpricedSVG := env.doJSON(test, http.MethodGet, "/api/tokenpulse/me/card.svg?kind=stats&locale=en&theme=light&tz=UTC&show_cost=1", unpricedTok, nil)
	if unpricedSVG.Code != http.StatusOK || !strings.Contains(unpricedSVG.Body.String(), ">—</text>") || strings.Contains(unpricedSVG.Body.String(), "$0.00") {
		test.Fatalf("expected unpriced stats card to show em-dash, got HTTP %d\n%s", unpricedSVG.Code, unpricedSVG.Body.String())
	}

	// 2. Priced model with forced cost_usd=0 in DB must still render fallback estimated cost on profile card,
	// and PUT /api/tokenpulse/pricing must immediately invalidate the public profile card cache.
	env.addDeviceUsage(test, adminTok, protocol.UsageRecordDTO{
		RecordedAt:  recent,
		Tool:        "codex",
		Model:       "gpt-4o",
		InputTokens: 1_000_000, // $2.50 default fallback
	})
	if _, err := env.app.DB().NewQuery(`UPDATE usage_records SET cost_usd = 0 WHERE model = 'gpt-4o'`).Execute(); err != nil {
		test.Fatal(err)
	}
	page := protocol.ProfilePageSettings{
		Enabled:        true,
		Username:       "priced_admin",
		TimeZone:       "UTC",
		Stats:          true,
		BreakdownRange: "all",
		ShowCost:       true,
	}
	if r := env.doJSON(test, http.MethodPut, profileSettingsPath, adminTok, page); r.Code != http.StatusOK {
		test.Fatalf("publish priced_admin profile: HTTP %d %s", r.Code, r.Body.String())
	}
	firstPublic := env.doJSON(test, http.MethodGet, "/u/priced_admin/stats.svg?locale=en&theme=light", "", nil)
	if firstPublic.Code != http.StatusOK || !strings.Contains(firstPublic.Body.String(), "$2.50") {
		test.Fatalf("expected fallback cost $2.50 on cached public stats card, got HTTP %d\n%s", firstPublic.Code, firstPublic.Body.String())
	}

	// Update gpt-4o rate to $10/1M via admin API -> must invalidate profile cache immediately.
	overrideTrue := true
	if r := env.doJSON(test, http.MethodPut, "/api/tokenpulse/pricing", adminTok, protocol.UpdateModelPriceRequest{
		Model:              "gpt-4o",
		InputCostPerToken:  0.00001,
		OutputCostPerToken: 0.00001,
		IsOverride:         &overrideTrue,
	}); r.Code != http.StatusOK {
		test.Fatalf("PUT /pricing: HTTP %d %s", r.Code, r.Body.String())
	}
	secondPublic := env.doJSON(test, http.MethodGet, "/u/priced_admin/stats.svg?locale=en&theme=light", "", nil)
	if secondPublic.Code != http.StatusOK || !strings.Contains(secondPublic.Body.String(), "$10.00") {
		test.Fatalf("expected updated cost $10.00 immediately after pricing override, got HTTP %d\n%s", secondPublic.Code, secondPublic.Body.String())
	}
}

func TestProfilePatchTextBoundaries(t *testing.T) {
	const hash = "0123456789abcdef"
	for _, raw := range []string{"a\x00b", "a\x7fb", "a\u009fb", "\nname", "\u0085", "\t", "a\xffb"} {
		if _, err := normalizeProfileName(raw); err == nil {
			t.Errorf("accepted invalid name %q", raw)
		}
		if err := validateProjectAliasPatch(map[string]string{hash: raw}); err == nil {
			t.Errorf("accepted invalid alias %q", raw)
		}
	}

	// Names are bounded in bytes, aliases in runes. Padding counts toward neither.
	name := strings.Repeat("界", maxProfileNameLen/3) + strings.Repeat("a", maxProfileNameLen%3)
	if got, err := normalizeProfileName("　" + name + " "); err != nil || got != name {
		t.Errorf("name at byte limit: got %q, err %v", got, err)
	}
	if _, err := normalizeProfileName(name + "a"); err == nil {
		t.Error("accepted name one byte over limit")
	}
	if got, err := normalizeProfileName("　 "); err != nil || got != "" {
		t.Errorf("clearing name: got %q, err %v", got, err)
	}
	alias := strings.Repeat("界", protocol.MaxProjectAliasLen)
	for _, raw := range []string{"", "　 ", " " + alias + " "} {
		if err := validateProjectAliasPatch(map[string]string{hash: raw}); err != nil {
			t.Errorf("valid alias update %q: %v", raw, err)
		}
	}
	if err := validateProjectAliasPatch(map[string]string{hash: alias + "界"}); err == nil {
		t.Error("accepted alias one rune over limit")
	}
}

func TestProfilePatchJSONBinding(t *testing.T) {
	bind := func(body string) (profilePatch, error) {
		t.Helper()
		r, err := http.NewRequest(http.MethodPatch, "/api/tokenpulse/me", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		e := new(core.RequestEvent)
		e.Request = r
		var patch profilePatch
		err = e.BindBody(&patch)
		return patch, err
	}
	for _, body := range []string{
		`{"name":"` + "\xff" + `"}`,
		`{"project_aliases":{"0123456789abcdef":"` + "\xff" + `"}}`,
		`{"share_team_view":"false"}`,
	} {
		if _, err := bind(body); err == nil {
			t.Errorf("accepted invalid profile payload %q", body)
		}
	}

	got, err := bind(`{"name":"A\ufffd","share_team_view":false,"role":"admin","team_group":"other",
		"enabled":true,"username":"other","tz":"UTC","theme":"dark","skin":"github",
		"badge_metrics":["active"],"accent":"abcdef"}`)
	if err != nil {
		t.Fatal(err)
	}
	name, share := "A\ufffd", false
	want := protocol.UpdateProfileRequest{Name: &name, ShareTeamView: &share}
	if !reflect.DeepEqual(protocol.UpdateProfileRequest(got), want) {
		t.Errorf("unexpected editable profile fields: %+v", got)
	}
}

func TestProfilePatchPersistence(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{
		DataDir: ".",
		DBConnect: func(path string) (*dbx.DB, error) {
			// PocketBase opens separate read and write pools for each database.
			return dbx.Open("sqlite", "file:"+t.Name()+"-"+filepath.Base(path)+"?mode=memory&cache=shared")
		},
	})
	t.Cleanup(func() { app.ResetBootstrapState() })
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	users.Fields.Add(&core.TextField{Name: "role"}, &core.TextField{Name: "team_group"},
		&core.BoolField{Name: "share_team_view"}, &core.JSONField{Name: "project_aliases"})
	if err := app.Save(users); err != nil {
		t.Fatal(err)
	}
	user := core.NewRecord(users)
	user.SetEmail("profile@example.invalid")
	user.Set("role", "member")
	user.Set("team_group", "original")
	if err := app.SaveNoValidate(user); err != nil {
		t.Fatal(err)
	}

	patch := func(body string, share bool, aliases map[string]string) {
		t.Helper()
		rec := httptest.NewRecorder()
		e := &core.RequestEvent{App: app, Auth: user}
		e.Request = httptest.NewRequest(http.MethodPatch, "/api/tokenpulse/me", strings.NewReader(body))
		e.Request.Header.Set("Content-Type", "application/json")
		e.Response = rec
		if err := handleUpdateProfile(e); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("PATCH /me: HTTP %d, err %v", rec.Code, err)
		}
		saved, err := app.FindRecordById("users", user.Id)
		if err != nil {
			t.Fatal(err)
		}
		if saved.GetString("name") != "林小雨" || saved.GetBool("share_team_view") != share {
			t.Errorf("unexpected name or sharing state, want 林小雨 and %t", share)
		}
		if saved.GetString("team_group") != "original" || saved.GetString("role") != "member" {
			t.Error("PATCH /me changed protected fields")
		}
		var got map[string]string
		if err := saved.UnmarshalJSONField("project_aliases", &got); err != nil || !reflect.DeepEqual(got, aliases) {
			t.Errorf("saved aliases: got %v, want %v, err %v", got, aliases, err)
		}
	}
	aliases := map[string]string{"0123456789abcdef": "星河计划", "fedcba9876543210": "云图"}
	patch(`{"name":" 林小雨 ","share_team_view":true,
		"project_aliases":{"0123456789abcdef":" 星河计划 ","fedcba9876543210":"云图"},
		"team_group":"other","role":"admin"}`, true, aliases)
	patch(`{"share_team_view":false,"team_group":"other","role":"admin"}`, false, aliases)
	patch(`{"project_aliases":{"0123456789abcdef":""}}`, false, map[string]string{"fedcba9876543210": "云图"})
	patch(`{"project_aliases":{"fedcba9876543210":""}}`, false, map[string]string{})
}
