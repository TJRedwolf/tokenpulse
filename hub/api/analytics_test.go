package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/fx"
	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

func TestAnalyticsTeamSharingLiteralGroups(t *testing.T) {
	for _, teamGroup := range []string{"fixture-team", "\uFEFFfixture-team", "quote\"team", "slash\\team"} {
		t.Run(teamGroup, func(t *testing.T) {
			env := newTestEnv(t)
			_, firstToken := env.createUser(t, "first@example.com", "member", teamGroup, true)
			_, secondToken := env.createUser(t, "second@example.com", "member", teamGroup, true)
			_, hiddenToken := env.createUser(t, "hidden@example.com", "member", teamGroup, false)
			_, otherToken := env.createUser(t, "other@example.com", "member", "other-team", true)
			for _, member := range []struct {
				token  string
				tokens int64
			}{{firstToken, 3}, {secondToken, 4}, {hiddenToken, 8}, {otherToken, 16}} {
				env.addDeviceUsage(t, member.token, protocol.UsageRecordDTO{
					InputTokens: member.tokens,
					RecordedAt:  time.Now().UTC(),
				})
			}
			for _, member := range []struct {
				token string
				want  int64
			}{{firstToken, 7}, {secondToken, 7}, {hiddenToken, 8}, {otherToken, 16}} {
				resp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=all&tz=UTC", member.token, nil)
				var result protocol.AnalyticsResponse
				if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &result) != nil {
					t.Fatalf("analytics status=%d body=%s", resp.Code, resp.Body.String())
				}
				if result.KPI.TotalTokens != member.want {
					t.Errorf("total tokens=%d, want %d", result.KPI.TotalTokens, member.want)
				}
			}
		})
	}
}

func TestAnalyticsSQLAggregationAccuracy(t *testing.T) {
	env := newTestEnv(t)

	_, adminTok := env.createUser(t, "admin@example.com", "admin", "CoreTeam", true)
	aliceUser, aliceTok := env.createUser(t, "alice@example.com", "member", "AlphaTeam", false)
	carolUser, carolTok := env.createUser(t, "carol@example.com", "member", "BetaTeam", false)

	// Create devices: Alice has group_name="workstation", Carol has group_name="server".
	createDev := func(tok, name, group string) protocol.CreateDeviceResponse {
		resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{
			Name:      name,
			GroupName: group,
		})
		if resp.Code != http.StatusCreated {
			t.Fatalf("create device %s status=%d", name, resp.Code)
		}
		var out protocol.CreateDeviceResponse
		_ = json.Unmarshal(resp.Body.Bytes(), &out)
		return out
	}

	aliceDev := createDev(aliceTok, "Alice-Laptop", "Workstation")
	carolDev := createDev(carolTok, "Carol-Server", "Server")

	// Insert usage_records directly so we can test:
	// 1. Today's records (in 24h & 30d & heatmap)
	// 2. 60-day-old record (excluded from 30d, included in 365d heatmap & range=all)
	// 3. 400-day-old record (excluded from 365d heatmap & 30d, included in range=all)
	// 4. Zero cost_usd record (triggers pricingSvc fallback in by_model & KPI)
	col, err := env.app.FindCollectionByNameOrId("usage_records")
	if err != nil {
		t.Fatalf("find usage_records: %v", err)
	}
	now := time.Now().UTC()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	todayHour := now.Add(-10 * time.Minute)
	if todayHour.Before(todayStart) {
		todayHour = todayStart.Add(1 * time.Minute)
	}
	d2At := todayHour.Add(-2 * time.Hour)
	if d2At.Before(todayStart) {
		d2At = todayStart
	}

	insertRec := func(dedup, devID, ownerID, tool, model string, in, out, cr, cw int64, cost float64, at time.Time) {
		r := core.NewRecord(col)
		r.Set("dedup_key", dedup)
		r.Set("device", devID)
		r.Set("owner", ownerID)
		r.Set("tool", tool)
		r.Set("model", model)
		r.Set("input_tokens", in)
		r.Set("output_tokens", out)
		r.Set("cache_read_tokens", cr)
		r.Set("cache_write_tokens", cw)
		r.Set("cost_usd", cost)
		r.Set("recorded_at", at)
		if err := env.app.Save(r); err != nil {
			t.Fatalf("save usage_record %s: %v", dedup, err)
		}
	}

	// Alice today: claude-code / claude-sonnet-4-20250514 with cost=0 (fallback)
	insertRec("d1", aliceDev.DeviceID, aliceUser.Id, protocol.ToolClaudeCode, "claude-sonnet-4-20250514", 1000, 500, 2000, 0, 0, todayHour)
	// Alice today: codex / gpt-4o with explicit cost=0.25
	insertRec("d2", aliceDev.DeviceID, aliceUser.Id, protocol.ToolCodex, "gpt-4o", 500, 200, 0, 0, 0.25, d2At)
	// Alice 60 days ago: claude-code / claude-sonnet-4-20250514
	insertRec("d3", aliceDev.DeviceID, aliceUser.Id, protocol.ToolClaudeCode, "claude-sonnet-4-20250514", 300, 100, 0, 0, 0.05, now.AddDate(0, 0, -60))
	// Alice 400 days ago: codex / gpt-4o
	insertRec("d4", aliceDev.DeviceID, aliceUser.Id, protocol.ToolCodex, "gpt-4o", 400, 100, 0, 0, 0.10, now.AddDate(0, 0, -400))
	// Carol today: gemini-cli / gemini-2.5-pro
	insertRec("d5", carolDev.DeviceID, carolUser.Id, protocol.ToolGeminiCLI, "gemini-2.5-pro", 600, 400, 0, 0, 0.12, todayHour)

	// 1) Admin 30d analytics: includes d1, d2, d5 (total = 3500 + 700 + 1000 = 5200 tokens).
	// Heatmap includes d1, d2, d5, and d3 (60d ago), but NOT d4 (400d ago).
	resp30 := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d", adminTok, nil)
	if resp30.Code != http.StatusOK {
		t.Fatalf("analytics 30d status=%d body=%s", resp30.Code, resp30.Body.String())
	}
	var an30 protocol.AnalyticsResponse
	if err := json.Unmarshal(resp30.Body.Bytes(), &an30); err != nil {
		t.Fatalf("decode an30: %v", err)
	}
	if an30.KPI.RecordCount != 3 || an30.KPI.TotalTokens != 5200 {
		t.Fatalf("30d KPI mismatch: got %+v", an30.KPI)
	}
	expectedSonnetCost := env.pricingSvc.CalculateCost("claude-sonnet-4-20250514", 1000, 500, 2000, 0)
	if expectedSonnetCost <= 0 {
		t.Fatalf("expected positive fallback cost for claude-sonnet-4-20250514")
	}
	if an30.KPI.TotalCostUSD < expectedSonnetCost+0.36 {
		t.Fatalf("expected KPI TotalCostUSD >= fallback+0.37, got %v", an30.KPI.TotalCostUSD)
	}
	if len(an30.ByProject) != 1 || math.Abs(an30.ByProject[0].CostUSD-an30.KPI.TotalCostUSD) > 1e-9 {
		t.Fatalf("project breakdown must include the same estimated costs as the KPI: %+v", an30.ByProject)
	}
	if len(an30.ByTool) != 3 || len(an30.ByModel) != 3 || len(an30.ByDevice) != 2 {
		t.Fatalf("expected 3 tools, 3 models, 2 devices; got tools=%d models=%d devices=%d",
			len(an30.ByTool), len(an30.ByModel), len(an30.ByDevice))
	}
	if an30.ByDevice[0].DeviceID != aliceDev.DeviceID || an30.ByDevice[0].TotalTokens != 4200 || an30.ByDevice[0].TodayTokens != 4200 {
		t.Fatalf("alice device summary mismatch: %+v", an30.ByDevice[0])
	}
	// Daily timeseries format YYYY-MM-DD
	if len(an30.Timeseries) == 0 || len(an30.Timeseries[0].Timestamp) != 10 {
		t.Fatalf("expected daily timeseries YYYY-MM-DD, got %+v", an30.Timeseries)
	}
	// Heatmap should have 60-day-old bucket and NOT 400-day-old bucket.
	day60 := now.AddDate(0, 0, -60).Format("2006-01-02")
	day400 := now.AddDate(0, 0, -400).Format("2006-01-02")
	var found60, found400 bool
	for _, h := range an30.Heatmap {
		if h.Date == day60 {
			found60 = true
		}
		if h.Date == day400 {
			found400 = true
		}
	}
	if !found60 || found400 {
		t.Fatalf("heatmap window mismatch: found60=%v found400=%v", found60, found400)
	}

	// 2) Hourly timeseries (range=24h) format YYYY-MM-DDTHH:00Z
	resp24 := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", adminTok, nil)
	var an24 protocol.AnalyticsResponse
	_ = json.Unmarshal(resp24.Body.Bytes(), &an24)
	if len(an24.Timeseries) == 0 || len(an24.Timeseries[0].Timestamp) != len("2006-01-02T15:00Z") || an24.Timeseries[0].Timestamp[10] != 'T' {
		t.Fatalf("expected hourly timeseries YYYY-MM-DDTHH:00Z, got %+v", an24.Timeseries)
	}

	// 3) range=all includes all 5 records (4200 + 400 + 500 + 1000 = 6100 tokens) and positive burn rate.
	respAll := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=all", adminTok, nil)
	var anAll protocol.AnalyticsResponse
	_ = json.Unmarshal(respAll.Body.Bytes(), &anAll)
	if anAll.KPI.RecordCount != 5 || anAll.KPI.TotalTokens != 6100 || anAll.KPI.BurnRateTokensPerHour <= 0 {
		t.Fatalf("range=all KPI mismatch: %+v", anAll.KPI)
	}

	// 4) groupFilter (case-insensitive):
	// - "alphateam" matches Alice's user team_group (d1, d2 in 30d -> 4200 tokens)
	respGrpUser := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&group=alphateam", adminTok, nil)
	var anGrpUser protocol.AnalyticsResponse
	_ = json.Unmarshal(respGrpUser.Body.Bytes(), &anGrpUser)
	if anGrpUser.KPI.RecordCount != 2 || anGrpUser.KPI.TotalTokens != 4200 || len(anGrpUser.ByDevice) != 1 {
		t.Fatalf("group=alphateam mismatch: KPI=%+v devices=%d", anGrpUser.KPI, len(anGrpUser.ByDevice))
	}

	// - "server" matches Carol's device group_name (d5 -> 1000 tokens)
	respGrpDev := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&group=server", adminTok, nil)
	var anGrpDev protocol.AnalyticsResponse
	_ = json.Unmarshal(respGrpDev.Body.Bytes(), &anGrpDev)
	if anGrpDev.KPI.RecordCount != 1 || anGrpDev.KPI.TotalTokens != 1000 || len(anGrpDev.ByDevice) != 1 {
		t.Fatalf("group=server mismatch: KPI=%+v devices=%d", anGrpDev.KPI, len(anGrpDev.ByDevice))
	}

	// - Non-matching group returns empty analytics while preserving filter options
	respGrpNone := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&group=nonexistent", adminTok, nil)
	var anGrpNone protocol.AnalyticsResponse
	_ = json.Unmarshal(respGrpNone.Body.Bytes(), &anGrpNone)
	if anGrpNone.KPI.RecordCount != 0 || len(anGrpNone.ByDevice) != 0 || len(anGrpNone.Heatmap) != 0 {
		t.Fatalf("expected empty analytics for nonexistent group, got %+v", anGrpNone)
	}
	if len(anGrpNone.Filters.Tools) == 0 || len(anGrpNone.Filters.Models) == 0 || len(anGrpNone.Filters.Devices) != 2 || len(anGrpNone.Filters.Groups) == 0 || len(anGrpNone.Filters.Owners) != 3 {
		t.Fatalf("expected non-matching group to preserve Filters, got %+v", anGrpNone.Filters)
	}
}

func TestAnalyticsMergedModelDisplayAndFiltering(t *testing.T) {
	env := newTestEnv(t)
	user, tok := env.createUser(t, "merge-models@example.com", "member", "team-m", false)

	createResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: "merge-dev"})
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create device status=%d body=%s", createResp.Code, createResp.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	if err := json.Unmarshal(createResp.Body.Bytes(), &dev); err != nil {
		t.Fatalf("decode device: %v", err)
	}

	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "deepseek-v4.1-flash",
		InputCostPerToken:  0.000001,
		OutputCostPerToken: 0.000004,
	}); err != nil {
		t.Fatalf("UpsertManualPrice: %v", err)
	}

	col, err := env.app.FindCollectionByNameOrId("usage_records")
	if err != nil {
		t.Fatalf("find usage_records: %v", err)
	}
	now := time.Now().UTC()
	insertRec := func(dedup, tool, model string, inTok, outTok int64, cost float64) {
		r := core.NewRecord(col)
		r.Set("dedup_key", dedup)
		r.Set("device", dev.DeviceID)
		r.Set("owner", user.Id)
		r.Set("tool", tool)
		r.Set("model", model)
		r.Set("input_tokens", inTok)
		r.Set("output_tokens", outTok)
		r.Set("cache_read_tokens", 0)
		r.Set("cache_write_tokens", 0)
		r.Set("cost_usd", cost)
		r.Set("recorded_at", now.Add(-10*time.Minute))
		if err := env.app.Save(r); err != nil {
			t.Fatalf("save usage_record %s: %v", dedup, err)
		}
	}

	// Thinking & tier variants -> gemini-4-hydrogen
	insertRec("m1", protocol.ToolAntigravity, "gemini-4-hydrogen-high", 1000, 200, 0.10)
	insertRec("m2", protocol.ToolAntigravity, "gemini-4-hydrogen-medium", 500, 100, 0.05)
	insertRec("m3", protocol.ToolAntigravity, "gemini-4-hydrogen-tiered-high", 300, 100, 0.03)
	// Provider prefix -> deepseek-v4-pro
	insertRec("m4", protocol.ToolOpenCode, "deepseek-v4-pro", 400, 100, 0.04)
	insertRec("m5", protocol.ToolPi, "deepseek/deepseek-v4-pro", 600, 200, 0.06)
	// Free variant (cost=0 to verify fallback applies before merging) -> deepseek-v4.1-flash
	insertRec("m6", protocol.ToolPi, "deepseek-v4.1-flash", 1000, 500, 0.02)
	insertRec("m7", protocol.ToolOpenCode, "deepseek-v4.1-flash-free", 2000, 500, 0)
	// Date & latest -> claude-sonnet-4
	insertRec("m8", protocol.ToolClaudeCode, "claude-sonnet-4-20250514", 800, 200, 0.08)
	insertRec("m9", protocol.ToolClaudeCode, "claude-sonnet-4-latest", 200, 50, 0.02)
	// Preview must NOT merge into base
	insertRec("m10", protocol.ToolGeminiCLI, "gemini-2.5-pro-preview", 450, 50, 0.07)

	resp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d", tok, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("analytics status=%d body=%s", resp.Code, resp.Body.String())
	}
	var an protocol.AnalyticsResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &an); err != nil {
		t.Fatalf("decode analytics: %v", err)
	}

	wantFilterModels := []string{
		"claude-sonnet-4",
		"deepseek-v4-pro",
		"deepseek-v4.1-flash",
		"gemini-2.5-pro-preview",
		"gemini-4-hydrogen",
	}
	if len(an.Filters.Models) != len(wantFilterModels) {
		t.Fatalf("Filters.Models = %v, want %v", an.Filters.Models, wantFilterModels)
	}
	for i, want := range wantFilterModels {
		if an.Filters.Models[i] != want {
			t.Fatalf("Filters.Models[%d] = %q, want %q (all=%v)", i, an.Filters.Models[i], want, an.Filters.Models)
		}
	}

	byModelMap := make(map[string]protocol.BreakdownItem, len(an.ByModel))
	var sumModelTokens int64
	var sumModelCost float64
	for _, item := range an.ByModel {
		byModelMap[item.Key] = item
		sumModelTokens += item.TotalTokens
		sumModelCost += item.CostUSD
		if item.Label != item.Key {
			t.Fatalf("expected Label == Key (%q), got %q", item.Key, item.Label)
		}
	}
	if len(byModelMap) != len(wantFilterModels) {
		t.Fatalf("ByModel len = %d, want %d: %+v", len(byModelMap), len(wantFilterModels), an.ByModel)
	}
	if sumModelTokens != an.KPI.TotalTokens || math.Abs(sumModelCost-an.KPI.TotalCostUSD) > 1e-9 {
		t.Fatalf("ByModel sums (tokens=%d cost=%v) != KPI (tokens=%d cost=%v)",
			sumModelTokens, sumModelCost, an.KPI.TotalTokens, an.KPI.TotalCostUSD)
	}

	// Verify gemini-4-hydrogen merged totals.
	h := byModelMap["gemini-4-hydrogen"]
	if h.TotalTokens != 2200 || h.RecordCount != 3 || math.Abs(h.CostUSD-0.18) > 1e-9 {
		t.Fatalf("gemini-4-hydrogen breakdown mismatch: %+v", h)
	}

	// Verify deepseek-v4.1-flash includes zero-cost fallback for the -free variant:
	// tokens: (1000+500) + (2000+500) = 4000;
	// explicit 0.02 + fallback(2000*1e-6 + 500*4e-6 = 0.004) = 0.024.
	dsFreeFallback := env.pricingSvc.CalculateCost("deepseek-v4.1-flash-free", 2000, 500, 0, 0)
	f := byModelMap["deepseek-v4.1-flash"]
	if f.InputTokens != 3000 || f.OutputTokens != 1000 || f.TotalTokens != 4000 || f.RecordCount != 2 || math.Abs(f.CostUSD-(0.02+dsFreeFallback)) > 1e-9 {
		t.Fatalf("deepseek-v4.1-flash breakdown mismatch: got %+v, want input=3000 output=1000 tokens=4000 records=2 cost=%v", f, 0.02+dsFreeFallback)
	}

	// Filtering by canonical name returns all 3 hydrogen variants across KPI, ByModel, Timeseries, Heatmap, ByDevice.
	respCanon := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&model=gemini-4-hydrogen", tok, nil)
	if respCanon.Code != http.StatusOK {
		t.Fatalf("canonical filter status=%d", respCanon.Code)
	}
	var anCanon protocol.AnalyticsResponse
	_ = json.Unmarshal(respCanon.Body.Bytes(), &anCanon)
	if anCanon.KPI.RecordCount != 3 || anCanon.KPI.TotalTokens != 2200 || len(anCanon.ByModel) != 1 || anCanon.ByModel[0].Key != "gemini-4-hydrogen" {
		t.Fatalf("canonical model filter mismatch: KPI=%+v ByModel=%+v", anCanon.KPI, anCanon.ByModel)
	}
	if len(anCanon.Timeseries) == 0 || anCanon.Timeseries[0].TotalTokens != 2200 || len(anCanon.Heatmap) == 0 || anCanon.Heatmap[0].TotalTokens != 2200 || len(anCanon.ByDevice) != 1 || anCanon.ByDevice[0].TotalTokens != 2200 {
		t.Fatalf("canonical filter dimensions mismatch: ts=%+v hm=%+v dev=%+v", anCanon.Timeseries, anCanon.Heatmap, anCanon.ByDevice)
	}

	// Filtering by raw variant name resolves to canonical group (backward-compatible URLs).
	respRaw := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&model=deepseek/deepseek-v4-pro", tok, nil)
	if respRaw.Code != http.StatusOK {
		t.Fatalf("raw variant filter status=%d", respRaw.Code)
	}
	var anRaw protocol.AnalyticsResponse
	_ = json.Unmarshal(respRaw.Body.Bytes(), &anRaw)
	if anRaw.KPI.RecordCount != 2 || anRaw.KPI.TotalTokens != 1300 || len(anRaw.ByModel) != 1 || anRaw.ByModel[0].Key != "deepseek-v4-pro" {
		t.Fatalf("raw variant filter mismatch: KPI=%+v ByModel=%+v", anRaw.KPI, anRaw.ByModel)
	}

	// Filtering by nonexistent model returns 0 records while preserving Filters.Models.
	respNone := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&model=nonexistent-model", tok, nil)
	if respNone.Code != http.StatusOK {
		t.Fatalf("nonexistent filter status=%d", respNone.Code)
	}
	var anNone protocol.AnalyticsResponse
	_ = json.Unmarshal(respNone.Body.Bytes(), &anNone)
	if anNone.KPI.RecordCount != 0 || anNone.KPI.TotalTokens != 0 || len(anNone.ByModel) != 0 || len(anNone.Filters.Models) != len(wantFilterModels) {
		t.Fatalf("nonexistent filter mismatch: KPI=%+v ByModel=%+v Filters=%+v", anNone.KPI, anNone.ByModel, anNone.Filters)
	}
}

func TestArchivedUsageSurvivesReplayAndRepricing(test *testing.T) {
	env := newTestEnv(test)
	_, token := env.createUser(test, "history@example.invalid", "member", "", false)
	_, other := env.createUser(test, "other@example.invalid", "member", "", false)
	create := func(owner string) protocol.CreateDeviceResponse {
		test.Helper()
		response := env.doJSON(test, http.MethodPost, "/api/tokenpulse/devices", owner, protocol.CreateDeviceRequest{Name: "fixture"})
		var device protocol.CreateDeviceResponse
		if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &device) != nil {
			test.Fatalf("create device: %d", response.Code)
		}
		return device
	}
	device, otherDevice := create(token), create(other)
	ingest := func(target protocol.CreateDeviceResponse, accepted, duplicates int, records ...protocol.UsageRecordDTO) {
		test.Helper()
		response := env.doJSON(test, http.MethodPost, "/api/tokenpulse/ingest", target.DeviceToken, protocol.IngestBatchRequest{Records: records})
		var ack protocol.IngestBatchResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &ack) != nil || ack.Accepted != accepted || ack.Duplicates != duplicates || ack.Rejected != 0 {
			test.Fatalf("ingest: HTTP %d, %+v", response.Code, ack)
		}
	}
	read := func(path string) protocol.AnalyticsResponse {
		test.Helper()
		response := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics"+path, token, nil)
		var data protocol.AnalyticsResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil {
			test.Fatalf("analytics %s: %d %s", path, response.Code, response.Body.String())
		}
		return data
	}
	now := time.Now().UTC()
	oldTime := now.AddDate(0, 0, -45).Truncate(24 * time.Hour).Add(18*time.Hour + 5*time.Minute)
	old := protocol.UsageRecordDTO{DedupKey: "old", Tool: "archived", Model: "gpt-4o", InputTokens: 100, RecordedAt: oldTime}
	second := old
	second.DedupKey, second.InputTokens = "second", 50
	recent := protocol.UsageRecordDTO{DedupKey: "recent", Tool: "current", Model: old.Model, InputTokens: 40, RecordedAt: now}
	archiveOnly := protocol.UsageRecordDTO{DedupKey: "separate", Tool: "archived", Model: "fixture-old", OutputTokens: 10, RecordedAt: oldTime}
	ingest(device, 4, 1, old, second, recent, archiveOnly, old)
	if count, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 30); err != nil || count != 3 {
		test.Fatalf("prune: deleted=%d, err=%v", count, err)
	}
	if err := migrations.EnsureSchema(env.app); err != nil {
		test.Fatal(err)
	}
	ingest(device, 0, 2, old, recent)
	ingest(otherDevice, 1, 0, old)
	before := read("?range=all&tz_offset=480")
	if before.KPI.TotalTokens != 200 || before.KPI.RecordCount != 4 || len(before.Heatmap) != 2 || before.Heatmap[0].TotalTokens != 160 {
		test.Fatalf("archive after replay: %+v, %+v", before.KPI, before.Heatmap)
	}
	if coverage := before.PricingCoverage; coverage == nil || coverage.ArchivedTokens != 160 || coverage.EstimatedTokens != 40 || coverage.CoverageRate == nil || *coverage.CoverageRate != 1 {
		test.Fatalf("coverage must exclude archived tokens: %+v", coverage)
	}
	if before.Detail == nil || !before.Detail.Archived || before.Detail.UnidentifiedSessionTokens != 40 || len(before.ByProject) != 1 || before.ByProject[0].Key != "unknown" || before.ByProject[0].TotalTokens != 40 {
		test.Fatalf("only retained records can be unidentified: %+v %+v", before.Detail, before.ByProject)
	}
	archived := read("?range=all&tool=archived")
	if archived.Detail == nil || !archived.Detail.Archived || archived.Detail.FirstAt != "" || len(archived.ByProject) != 0 || archived.PricingCoverage == nil || archived.PricingCoverage.ArchivedTokens != 160 || archived.PricingCoverage.CoverageRate != nil {
		test.Fatalf("archived-only usage has no detail or coverage denominator: %+v %+v", archived.Detail, archived.PricingCoverage)
	}
	unknown := read("?range=all&tool=archived&project=unknown")
	if unknown.Detail == nil || !unknown.Detail.Archived || unknown.KPI.RecordCount != 0 || len(unknown.Heatmap) != 0 || unknown.PricingCoverage == nil || unknown.PricingCoverage.ArchivedTokens != 0 || unknown.PricingCoverage.CoverageRate != nil {
		test.Fatalf("archives cannot be attributed to an unknown project: %+v", unknown)
	}
	const csvPath = "/api/tokenpulse/analytics/export?format=csv&range=all&project=unknown"
	unavailable := env.doJSON(test, http.MethodGet, csvPath+"&tool=archived", token, nil)
	lines := strings.Split(strings.TrimSpace(unavailable.Body.String()), "\n")
	if unavailable.Code != http.StatusOK || len(lines) != 2 || !strings.Contains(lines[0], "section,key,") || !strings.HasPrefix(lines[1], "detail,unavailable,") {
		test.Fatalf("archive-only project CSV should not report zero usage: %s", unavailable.Body.String())
	}
	partial := env.doJSON(test, http.MethodGet, csvPath, token, nil)
	if partial.Code != http.StatusOK || !strings.Contains(partial.Body.String(), "detail,partial,") || !strings.Contains(partial.Body.String(), "kpi,total,40,0,0,0,40,") {
		test.Fatalf("partial project CSV must label retained totals: %s", partial.Body.String())
	}
	nextDate := oldTime.AddDate(0, 0, 1).Format(time.DateOnly)
	compared := read("?range=custom&from=" + nextDate + "&to=" + nextDate + "&compare=previous&project=unknown")
	if compared.Detail == nil || compared.Detail.Archived || !compared.Detail.PreviousArchived || compared.Previous == nil || compared.Previous.Available {
		test.Fatalf("archived baseline is not zero project usage: %+v %+v", compared.Detail, compared.Previous)
	}
	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: old.Model, InputCostPerToken: 0.00001}); err != nil {
		test.Fatal(err)
	}
	for _, path := range []string{"?range=all&tz_offset=480", "/export?format=json&range=all&tz_offset=480&device=" + device.DeviceID} {
		data := read(path)
		if data.KPI.TotalTokens != 200 || data.KPI.RecordCount != 4 || math.Abs(data.KPI.TotalCostUSD-(before.Heatmap[0].CostUSD+0.0004)) > 1e-10 {
			test.Fatalf("all-time KPI: %+v", data.KPI)
		}
		if len(data.ByDevice) != 1 || data.ByDevice[0].TotalTokens != 200 || len(data.ByModel) != 2 || data.ByModel[0].RecordCount != 3 || data.ByModel[0].TotalTokens != 190 || len(data.ByTool) != 2 || data.ByTool[0].TotalTokens != 160 {
			test.Fatalf("all-time breakdown: %+v %+v %+v", data.ByDevice, data.ByModel, data.ByTool)
		}
		oldDay := oldTime.Add(8 * time.Hour).Format(time.DateOnly)
		if len(data.Timeseries) != 2 || data.Timeseries[0].Timestamp != oldDay || data.Timeseries[0].TotalTokens != 160 || len(data.Heatmap) != 2 || data.Heatmap[0] != before.Heatmap[0] || data.Heatmap[0].Date != oldDay {
			test.Fatalf("historical buckets: %+v %+v", data.Timeseries, data.Heatmap)
		}
		if !slices.Contains(data.Filters.Tools, "archived") || !slices.Contains(data.Filters.Models, archiveOnly.Model) {
			test.Fatalf("missing archive filters: %+v", data.Filters)
		}
	}
	if data := read("?range=all&model=fixture-old"); data.KPI.TotalTokens != 10 || data.KPI.RecordCount != 1 {
		test.Fatalf("archive-only model: %+v", data.KPI)
	}
	archivedCSV := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=all&model=fixture-old", token, nil)
	if archivedCSV.Code != http.StatusOK || !strings.Contains(archivedCSV.Body.String(), "kpi,total,0,10,0,0,10,,1") || !strings.Contains(archivedCSV.Body.String(), "model,fixture-old,0,10,0,0,10,,1") {
		test.Fatalf("zero archived cost has no known price source: %s", archivedCSV.Body.String())
	}
	if data := read("?range=24h"); data.KPI.TotalTokens != 40 || data.KPI.RecordCount != 1 {
		test.Fatalf("short window: %+v", data.KPI)
	}
	late := old
	late.DedupKey = "late"
	late.RecordedAt = oldTime.Add(50 * time.Minute)
	ingest(device, 1, 1, late, old)
	env.expectProfileStats(test, token, "Asia/Kolkata", "300", 3, 1, 2)
	env.expectProfileStats(test, token, "UTC", "300", 2, 1, 1)
	if data := read("?range=all&tool=archived"); data.KPI.TotalTokens != 260 || data.KPI.RecordCount != 4 {
		test.Fatalf("first late arrival: %+v", data.KPI)
	}
	local := read("?range=all&tool=archived&tz_offset=330")
	priorDay, nextDay := oldTime.Format(time.DateOnly), oldTime.AddDate(0, 0, 1).Format(time.DateOnly)
	if len(local.Timeseries) != 2 || local.Timeseries[0].Timestamp != priorDay || local.Timeseries[0].TotalTokens != 160 || local.Timeseries[1].Timestamp != nextDay || local.Timeseries[1].TotalTokens != 100 {
		test.Fatalf("retained and archived usage across local midnight: %+v", local.Timeseries)
	}
	if len(local.Heatmap) != 2 || local.Heatmap[0].Date != priorDay || local.Heatmap[0].RecordCount != 3 || local.Heatmap[1].Date != nextDay || local.Heatmap[1].RecordCount != 1 || math.Abs(local.Heatmap[1].CostUSD-0.001) > 1e-10 {
		test.Fatalf("heatmap across local midnight: %+v", local.Heatmap)
	}
	first := recent
	first.DedupKey = "first-retained"
	first.RecordedAt = now.Truncate(time.Hour).Add(-2*time.Hour + 50*time.Minute)
	ingest(device, 1, 0, first)
	actual := read("?range=all&tool=current").KPI.BurnRateTokensPerHour
	expected := 80 / time.Since(first.RecordedAt).Hours()
	if math.Abs(actual-expected) > 0.1 {
		test.Fatalf("retained first timestamp rounded despite filter: got %v tokens/hour, want %v", actual, expected)
	}
	if response := env.doJSON(test, http.MethodDelete, "/api/tokenpulse/devices/"+device.DeviceID, token, nil); response.Code != http.StatusNoContent {
		test.Fatalf("delete device: %d", response.Code)
	}
	var remaining int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM usage_archived_keys").Row(&remaining); err != nil || remaining != 0 {
		test.Fatalf("archived keys after deleting device: %d, %v", remaining, err)
	}
}

func prunePricingRecords(t *testing.T, env *testEnv, want int64) {
	t.Helper()
	if n, err := migrations.PruneExpiredUsageRecords(t.Context(), env.app, 30); err != nil || n != want {
		t.Fatalf("pruned %d records, want %d: %v", n, want, err)
	}
}

func readPricingAnalytics(t *testing.T, env *testEnv, token, query string) protocol.AnalyticsResponse {
	t.Helper()
	resp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?"+query, token, nil)
	var data protocol.AnalyticsResponse
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &data) != nil {
		t.Fatalf("analytics %q: HTTP %d %s", query, resp.Code, resp.Body.String())
	}
	return data
}

func TestAnalyticsArchivedPricing(t *testing.T) {
	const model = "fixture-archive"
	const million = 1_000_000
	for _, tc := range []struct {
		name      string
		oldPrice  *protocol.UpdateModelPriceRequest
		cacheRead bool
		nextModel string
		delay     time.Duration
		oldUSD    float64
	}{
		{"missing same hour", nil, false, model, time.Minute, 0},
		{"missing different hour", nil, false, model, time.Hour, 0},
		{"missing different model", nil, false, "fixture-current", time.Hour, 0},
		{"free input", &protocol.UpdateModelPriceRequest{Model: model}, false, model, time.Minute, 0},
		{"free cache read", &protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 1e-6, CacheReadPriceSet: true}, true, model, time.Hour, 0},
		{"priced before change", &protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 2e-6}, false, model, time.Minute, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			_, token := env.createUser(t, "archive@example.invalid", "member", "", false)
			at := time.Now().UTC().AddDate(0, 0, -45).Truncate(24 * time.Hour).Add(18 * time.Hour)
			old := protocol.UsageRecordDTO{Tool: "fixture-tool", Model: model, InputTokens: million, RecordedAt: at}
			if tc.cacheRead {
				old.InputTokens, old.CacheReadTokens = 0, million
			}
			if tc.oldPrice != nil {
				if _, err := env.pricingSvc.UpsertManualPrice(*tc.oldPrice); err != nil {
					t.Fatal(err)
				}
			}
			device := env.addDeviceUsage(t, token, old)
			prunePricingRecords(t, env, 1)
			if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: tc.nextModel, InputCostPerToken: 1e-6}); err != nil {
				t.Fatal(err)
			}
			read := func(filters string) protocol.AnalyticsResponse {
				t.Helper()
				return readPricingAnalytics(t, env, token, "range=all"+filters)
			}
			missing := tc.oldPrice == nil
			archive := read("")
			if k := archive.KPI; k.TotalTokens != million || k.RecordCount != 1 || k.TotalCostUSD != tc.oldUSD || k.CostUnavailable != missing || k.PartialCost {
				t.Errorf("archive after price change: %+v, want $%g unavailable=%t", k, tc.oldUSD, missing)
			}
			if len(archive.Timeseries) != 1 || archive.Timeseries[0].CostUnavailable != missing ||
				len(archive.Heatmap) != 1 || archive.Heatmap[0].CostUnavailable != missing ||
				len(archive.ActivityRhythm) != 1 || archive.ActivityRhythm[0].CostUnavailable != missing {
				t.Errorf("archive buckets must have unavailable=%t", missing)
			}
			// A late arrival can share the exact hourly rollup key with the deleted record.
			env.ingestRecords(t, device.DeviceToken, []protocol.UsageRecordDTO{{
				DedupKey: "late", Tool: old.Tool, Model: tc.nextModel, InputTokens: million, RecordedAt: at.Add(tc.delay),
			}})
			check := func(stage string, data protocol.AnalyticsResponse, retained int64) {
				t.Helper()
				k := data.KPI
				if k.TotalTokens != 2*million || k.RecordCount != 2 || k.TotalCostUSD != 1+tc.oldUSD || k.CostUnavailable || k.PartialCost != missing {
					t.Errorf("%s: tokens=%d records=%d cost=%g unavailable=%t partial=%t, want 2000000/2/$%g/false/%t", stage, k.TotalTokens, k.RecordCount, k.TotalCostUSD, k.CostUnavailable, k.PartialCost, 1+tc.oldUSD, missing)
				}
				if len(data.ByTool) != 1 || data.ByTool[0].PartialCost != missing ||
					len(data.ByOwner) != 1 || data.ByOwner[0].PartialCost != missing ||
					len(data.ByDevice) != 1 || data.ByDevice[0].PartialCost != missing {
					t.Errorf("%s: tool, owner and device must have partial=%t", stage, missing)
				}
				if tc.nextModel == model && (len(data.ByModel) != 1 || data.ByModel[0].PartialCost != missing ||
					len(data.ByToolModel) != 1 || data.ByToolModel[0].PartialCost != missing) {
					t.Errorf("%s: model and tool/model must have partial=%t", stage, missing)
				}
				c := data.PricingCoverage
				if c == nil || c.ArchivedTokens != 2*million-retained || c.EstimatedTokens != retained || c.UnpricedTokens != 0 ||
					(retained == 0) != (c.CoverageRate == nil) || (c.CoverageRate != nil && *c.CoverageRate != 1) {
					t.Errorf("%s: coverage must include only %d retained tokens: %+v", stage, retained, c)
				}
			}
			check("mixed", read(""), million)
			check("filtered", read("&tz=Asia%2FKolkata&tool="+old.Tool+"&device="+device.DeviceID), million)
			if tc.nextModel != model {
				if k := read("&model=" + tc.nextModel).KPI; k.TotalTokens != million || k.TotalCostUSD != 1 || k.PartialCost || k.CostUnavailable {
					t.Errorf("priced model filter included archived usage: %+v", k)
				}
			}
			if k := read("&project=unknown").KPI; k.TotalTokens != million || k.RecordCount != 1 || k.TotalCostUSD != 1 || k.PartialCost || k.CostUnavailable {
				t.Errorf("retained detail: %+v", k)
			}
			prunePricingRecords(t, env, 1)
			check("archived only", read(""), 0)
		})
	}
}

func newPeriodSnapshotFixture(t *testing.T, cost float64) (core.App, analyticsWindow) {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{
		DataDir: ".",
		DBConnect: func(path string) (*dbx.DB, error) {
			return dbx.Open("sqlite", "file:"+t.Name()+"-"+filepath.Base(path)+"?mode=memory&cache=shared")
		},
	})
	t.Cleanup(func() { app.ResetBootstrapState() })
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().AddDate(0, 0, -45).Truncate(time.Hour)
	if _, err := app.DB().NewQuery(`INSERT INTO usage_records
		(id, dedup_key, device, owner, tool, model, input_tokens, cache_read_tokens, cost_usd, recorded_at)
		VALUES ('period', 'period', 'device-a', 'owner-a', 'codex', 'period-model', 1000000, 4000000, {:cost}, {:at})`).
		Bind(dbx.Params{"cost": cost, "at": at.Format(sqliteTimeLayout)}).Execute(); err != nil {
		t.Fatal(err)
	}
	return app, analyticsWindow{from: at, to: at.Add(time.Hour), location: time.UTC, hourly: true}
}

func TestAnalyticsPeriodSnapshotWithStalePricing(t *testing.T) {
	app, window := newPeriodSnapshotFixture(t, 0)
	prices, err := app.FindCollectionByNameOrId("model_prices")
	if err != nil {
		t.Fatal(err)
	}
	price := core.NewRecord(prices)
	price.Set("model", "period-model")
	price.Set("input_cost_per_token", 1e-6)
	if err := app.SaveNoValidate(price); err != nil {
		t.Fatal(err)
	}
	svc := pricing.NewService(app)
	db := app.ConcurrentDB().(*dbx.DB)
	db.DB().SetMaxOpenConns(1)
	before := db.DB().Stats().WaitCount
	previous := db.QueryLogFunc
	defer func() { db.QueryLogFunc = previous }()
	changed := false
	db.QueryLogFunc = func(_ context.Context, _ time.Duration, query string, _ *sql.Rows, _ error) {
		if !changed && strings.Contains(query, "FROM usage_records") {
			changed = true
			// The writer invalidates the live catalog while the only reader is busy.
			price.Set("input_cost_per_token", 2e-6)
			if err := app.RunInTransaction(func(tx core.App) error { return tx.SaveNoValidate(price) }); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	scope := analyticsScope{app: app, pricing: svc, where: "1=1", rhythm: true, now: window.to}
	stats, err := scope.queryPeriod(ctx, window, true)
	if err != nil || !changed || ctx.Err() != nil || db.DB().Stats().WaitCount != before {
		t.Fatalf("changed=%t pool=%+v ctx=%v err=%v", changed, db.DB().Stats(), ctx.Err(), err)
	}
	if stats.kpi.TotalCostUSD != 2 || len(stats.timeseries) != 1 || stats.timeseries[0].CostUSD != 2 {
		t.Fatalf("expected the pre-update quote: KPI=%+v series=%+v", stats.kpi, stats.timeseries)
	}
	if rate, ok := svc.LookupRate("period-model"); !ok || rate.InputCostPerToken != 2e-6 {
		t.Fatal("live pricing did not observe the update")
	}
}

func TestAnalyticsPeriodFirstPruneAfterCostMismatch(t *testing.T) {
	app, window := newPeriodSnapshotFixture(t, 1)
	if _, err := app.DB().NewQuery(`INSERT INTO usage_hourly_rollups
		(bucket_hour, device, owner, tool, model, input_tokens, cache_read_tokens, cost_usd, record_count)
		SELECT {:hour}, device, owner, tool, model, input_tokens, cache_read_tokens, 2, 1 FROM usage_records`).
		Bind(dbx.Params{"hour": window.from.Format(rollupHourLayout)}).Execute(); err != nil {
		t.Fatal(err)
	}
	ready, archived, err := rollupCoverage(t.Context(), app)
	if err != nil || ready || archived {
		t.Fatalf("initial coverage: ready=%t archived=%t err=%v", ready, archived, err)
	}
	scope := analyticsScope{app: app, where: "1=1", rollupsReady: ready, archived: archived, now: window.to}
	// The first prune commits between the request-level check and the period read.
	if n, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30); err != nil || n != 1 {
		t.Fatalf("pruned=%d err=%v", n, err)
	}
	stats, err := scope.queryPeriod(t.Context(), window, true)
	if err != nil || !stats.period.Approximate || stats.kpi.RecordCount != 1 || stats.kpi.TotalTokens != 5_000_000 ||
		stats.kpi.TotalCostUSD != 2 || len(stats.timeseries) != 1 || stats.timeseries[0].TotalTokens != 5_000_000 {
		t.Fatalf("first archive: approximate=%t KPI=%+v series=%+v err=%v", stats.period.Approximate, stats.kpi, stats.timeseries, err)
	}
	detail, err := scope.withRetainedOnly().queryPeriod(t.Context(), window, true)
	if err != nil || detail.period.Approximate || detail.kpi.RecordCount != 0 || len(detail.timeseries) != 0 {
		t.Fatalf("retained only: approximate=%t KPI=%+v series=%+v err=%v", detail.period.Approximate, detail.kpi, detail.timeseries, err)
	}
}

func TestAnalyticsPeriodSnapshotDuringRetention(t *testing.T) {
	env := newTestEnv(t)
	_, auth := env.createUser(t, "period-snapshot"+"@example.invalid", "member", "", false)
	at := time.Now().UTC().AddDate(0, 0, -45).Truncate(time.Hour)
	// An archive outside the window enables the per-window archive probe.
	device := env.addDeviceUsage(t, auth, protocol.UsageRecordDTO{
		Model: "snapshot-missing", InputTokens: 10, RecordedAt: at.Add(-time.Hour),
	})
	prunePricingRecords(t, env, 1)
	env.ingestRecords(t, device.DeviceToken, []protocol.UsageRecordDTO{{
		DedupKey: "in-window", Tool: "codex", Model: "snapshot-missing", InputTokens: 20, RecordedAt: at.Add(time.Minute),
	}})

	db := env.app.ConcurrentDB().(*dbx.DB)
	previous := db.QueryLogFunc
	defer func() { db.QueryLogFunc = previous }()
	pruned := false
	db.QueryLogFunc = func(_ context.Context, _ time.Duration, query string, _ *sql.Rows, _ error) {
		if strings.Contains(query, "SELECT (SELECT COALESCE(SUM(record_count)") && !pruned {
			pruned = true
			prunePricingRecords(t, env, 1)
		}
	}
	window := analyticsWindow{from: at, to: at.Add(time.Hour), location: time.UTC, hourly: true}
	scope := analyticsScope{app: env.app, pricing: env.pricingSvc, where: "1=1", archived: true, rollupsReady: true, rhythm: true, now: window.to}
	for _, after := range []bool{false, true} {
		stats, err := scope.queryPeriod(t.Context(), window, true)
		if err != nil {
			t.Fatal(err)
		}
		if !pruned || stats.period.Approximate != after || stats.kpi.RecordCount != 1 || stats.kpi.TotalTokens != 20 ||
			!stats.kpi.CostUnavailable || len(stats.timeseries) != 1 || stats.timeseries[0].TotalTokens != 20 || !stats.timeseries[0].CostUnavailable {
			t.Fatalf("after=%t pruned=%t approximate=%t KPI=%+v series=%+v", after, pruned, stats.period.Approximate, stats.kpi, stats.timeseries)
		}
	}
}

func TestAnalyticsArchivedPricingScopes(t *testing.T) {
	env := newTestEnv(t)
	t.Setenv("TOKENPULSE_RETENTION_DAYS", "30")
	priceHooks := func() [3]int {
		return [3]int{env.app.OnRecordAfterCreateSuccess("model_prices").Length(),
			env.app.OnRecordAfterUpdateSuccess("model_prices").Length(), env.app.OnRecordAfterDeleteSuccess("model_prices").Length()}
	}
	before := priceHooks()
	ctx, cancel := context.WithCancel(t.Context())
	wait := migrations.StartRetentionLoop(ctx, env.app, env.pricingSvc)
	t.Cleanup(func() { cancel(); wait() })
	_, admin := env.createUser(t, "archive@example.invalid", "admin", "", false)
	other, member := env.createUser(t, "other@example.invalid", "member", "", false)
	at := time.Now().UTC().AddDate(0, 0, -45).Truncate(24 * time.Hour).Add(18 * time.Hour)
	const model = "provider/fixture-shared"
	first := env.addDeviceUsage(t, admin, protocol.UsageRecordDTO{
		Tool: "fixture-tool", Model: model, InputTokens: 100, RecordedAt: at,
	})
	prunePricingRecords(t, env, 1)
	// Match the provider-prefixed model through Hub's normal lookup rules.
	price := protocol.UpdateModelPriceRequest{Model: "fixture-shared", InputCostPerToken: 1e-6, CacheReadPriceSet: true}
	if _, err := env.pricingSvc.UpsertManualPrice(price); err != nil {
		t.Fatal(err)
	}
	free := protocol.UsageRecordDTO{DedupKey: "free", Tool: "fixture-tool", Model: model, CacheReadTokens: 200, RecordedAt: at.Add(time.Minute)}
	env.ingestRecords(t, first.DeviceToken, []protocol.UsageRecordDTO{free})
	second := env.createDevice(t, member, "other-device")
	env.ingestRecords(t, second.DeviceToken, []protocol.UsageRecordDTO{free})
	prunePricingRecords(t, env, 2)
	if got := priceHooks(); got != before {
		t.Fatalf("retention installed extra price hooks: %v -> %v", before, got)
	}
	price.CacheReadCostPerToken = 2e-6
	if _, err := env.pricingSvc.UpsertManualPrice(price); err != nil {
		t.Fatal(err)
	}
	// Still the same UTC hour, but after local midnight in Kolkata.
	paid := protocol.UsageRecordDTO{DedupKey: "paid", Tool: free.Tool, Model: model, InputTokens: 1_000_000, RecordedAt: at.Add(40 * time.Minute)}
	for _, device := range []protocol.CreateDeviceResponse{first, second} {
		env.ingestRecords(t, device.DeviceToken, []protocol.UsageRecordDTO{paid, free})
	}
	var missing, freeTokens int64
	if err := env.app.DB().NewQuery(`SELECT archived_unpriced_tokens, archived_free_tokens FROM usage_hourly_rollups
		WHERE device = {:id}`).Bind(dbx.Params{"id": first.DeviceID}).Row(&missing, &freeTokens); err != nil || missing != 100 || freeTokens != 200 {
		t.Fatalf("late upsert: missing=%d free=%d err=%v", missing, freeTokens, err)
	}
	day := at.AddDate(0, 0, 1).Format(time.DateOnly)
	for _, tc := range []struct {
		token, query string
		tokens       int64
		partial      bool
	}{
		{admin, "range=all&device=" + first.DeviceID, 1_000_300, true},
		{admin, "range=all&owner=" + other.Id, 1_000_200, false},
		{member, "range=all", 1_000_200, false},
		{admin, "range=custom&tz=Asia%2FKolkata&from=" + day + "&to=" + day + "&device=" + first.DeviceID, 1_000_000, false},
	} {
		k := readPricingAnalytics(t, env, tc.token, tc.query).KPI
		if k.TotalTokens != tc.tokens || k.TotalCostUSD != 1 || k.CostUnavailable || k.PartialCost != tc.partial {
			t.Errorf("%s: got %+v, want %d tokens, $1, partial=%t", tc.query, k, tc.tokens, tc.partial)
		}
	}
}

type repriceBeforeRetentionApp struct {
	core.App
	beforeWrite func()
}

func (a *repriceBeforeRetentionApp) RunInTransaction(fn func(core.App) error) error {
	a.beforeWrite()
	return a.App.RunInTransaction(fn)
}

func TestArchivedPricingChangesBeforeWrite(t *testing.T) {
	for _, change := range []string{"missing to free", "free to missing", "paid to missing", "continuous changes"} {
		t.Run(change, func(t *testing.T) {
			env := newTestEnv(t)
			_, token := env.createUser(t, "reprice@example.invalid", "member", "", false)
			const model = "fixture-reprice"
			setQuote := func(quoted bool) {
				t.Helper()
				if quoted {
					price := protocol.UpdateModelPriceRequest{Model: model}
					if change == "paid to missing" {
						price.InputCostPerToken = 1e-6
					}
					if _, err := env.pricingSvc.UpsertManualPrice(price); err != nil {
						t.Fatal(err)
					}
				} else if err := env.pricingSvc.ResetManualOverride(model); err != nil {
					t.Fatal(err)
				}
			}
			quoted := change == "free to missing" || change == "paid to missing"
			if quoted {
				setQuote(true)
			}
			env.addDeviceUsage(t, token, protocol.UsageRecordDTO{RecordedAt: time.Now().UTC().AddDate(0, 0, -45), Model: model, InputTokens: 100})
			// Change the quote between the preflight read and acquiring the writer.
			// A switch between missing and free leaves cost_usd at zero.
			writes := 0
			app := &repriceBeforeRetentionApp{App: env.app, beforeWrite: func() {
				writes++
				if writes > 10 {
					t.Fatal("unbounded retry")
				}
				if writes == 1 || change == "continuous changes" {
					quoted = !quoted
					setQuote(quoted)
				}
			}}
			n, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30)
			var missing, zero, raw, keys int64
			if queryErr := env.app.DB().NewQuery(`SELECT archived_unpriced_tokens, archived_free_tokens,
				(SELECT COUNT(*) FROM usage_records), (SELECT COUNT(*) FROM usage_archived_keys)
				FROM usage_hourly_rollups`).Row(&missing, &zero, &raw, &keys); queryErr != nil {
				t.Fatal(queryErr)
			}
			if change == "continuous changes" {
				if err == nil || n != 0 || raw != 1 || keys != 0 || missing != 0 || zero != 0 {
					t.Fatalf("unstable catalog: deleted=%d raw=%d keys=%d missing=%d free=%d err=%v", n, raw, keys, missing, zero, err)
				}
				return
			}
			if err != nil || n != 1 || raw != 0 || keys != 1 || missing+zero != 100 || (zero == 100) != quoted {
				t.Fatalf("deleted=%d raw=%d keys=%d missing=%d free=%d err=%v", n, raw, keys, missing, zero, err)
			}
		})
	}
}

func TestArchivedPricingWaitsForRecalculation(t *testing.T) {
	for _, oldUSD := range []float64{0, 2} {
		t.Run(fmt.Sprintf("%g to 9", oldUSD), func(t *testing.T) {
			env := newTestEnv(t)
			_, token := env.createUser(t, "pending@example.invalid", "member", "", false)
			if oldUSD > 0 {
				override := false
				if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
					Model: "review-late-change", InputCostPerToken: oldUSD / 1e6, IsOverride: &override,
				}); err != nil {
					t.Fatal(err)
				}
			}
			env.addDeviceUsage(t, token, protocol.UsageRecordDTO{
				RecordedAt: time.Now().UTC().AddDate(0, 0, -45), Model: "provider/review-late-change-high", InputTokens: 1_000_000,
			})
			env.pricingSvc.SetSourceURL("https://prices.example.invalid")
			env.pricingSvc.SetHTTPTransport(inMemoryUpdatesTransport(func(*http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				w.WriteString(`{"review-late-change":{"input_cost_per_token":0.000009}}`)
				return w.Result(), nil
			}))
			check := func(wantRaw, wantKeys, wantPending int, wantCost float64) {
				t.Helper()
				var raw, keys, pending, missing, free int
				var cost, rawCost float64
				if err := env.app.DB().NewQuery(`SELECT (SELECT COUNT(*) FROM usage_records),
					(SELECT COALESCE(SUM(cost_usd), 0) FROM usage_records), (SELECT COUNT(*) FROM usage_archived_keys),
					(SELECT COUNT(*) FROM pricing_pending_recalculations), cost_usd, archived_unpriced_tokens, archived_free_tokens
					FROM usage_hourly_rollups`).Row(&raw, &rawCost, &keys, &pending, &cost, &missing, &free); err != nil {
					t.Fatal(err)
				}
				if raw != wantRaw || rawCost != float64(wantRaw)*wantCost || keys != wantKeys || pending != wantPending || cost != wantCost || missing != 0 || free != 0 {
					t.Fatalf("raw=%d rawCost=%g keys=%d pending=%d rollup=%g missing=%d free=%d", raw, rawCost, keys, pending, cost, missing, free)
				}
			}
			// Fail after the new price and pending marker commit, before the usage update.
			hold := func() {
				t.Helper()
				if _, err := env.app.DB().NewQuery(`CREATE TRIGGER hold_price BEFORE UPDATE OF cost_usd ON usage_records
					BEGIN SELECT RAISE(ABORT, 'hold'); END`).Execute(); err != nil {
					t.Fatal(err)
				}
				if synced, _, err := env.pricingSvc.SyncAndRecalculate(t.Context()); synced != 1 || err == nil || !strings.Contains(err.Error(), "hold") {
					t.Fatalf("expected interrupted recalculation, synced=%d err=%v", synced, err)
				}
				if _, err := env.app.DB().NewQuery("DROP TRIGGER hold_price").Execute(); err != nil {
					t.Fatal(err)
				}
				// Parent model and matched variant each persist a pending recalculation cursor.
				check(1, 0, 2, oldUSD)
			}
			var app core.App = env.app
			if oldUSD == 0 {
				hold()
			} else {
				// Paid rows skip quote lookup. The marker can appear after batch selection.
				app = &repriceBeforeRetentionApp{App: env.app, beforeWrite: sync.OnceFunc(hold)}
			}
			if n, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30); err != nil || n != 0 {
				t.Errorf("pending recalculation: pruned=%d err=%v", n, err)
			}
			check(1, 0, 2, oldUSD)
			if synced, updated, err := env.pricingSvc.SyncAndRecalculate(t.Context()); err != nil || synced != 0 || updated != 1 {
				t.Fatalf("recover recalculation: synced=%d updated=%d err=%v", synced, updated, err)
			}
			check(1, 0, 0, 9)
			prunePricingRecords(t, env, 1)
			prunePricingRecords(t, env, 0)
			check(0, 1, 0, 9)
		})
	}
}

func TestArchivedPricingUnavailableCatalog(t *testing.T) {
	env := newTestEnv(t)
	_, token := env.createUser(t, "unavailable@example.invalid", "member", "", false)
	env.addDeviceUsage(t, token, protocol.UsageRecordDTO{RecordedAt: time.Now().UTC().AddDate(0, 0, -45), InputTokens: 100})
	t.Setenv("TOKENPULSE_RETENTION_DAYS", "30")
	ctx, cancel := context.WithCancel(t.Context())
	wait := migrations.StartRetentionLoop(ctx, env.app, pricing.NewService(nil))
	t.Cleanup(func() { cancel(); wait() })
	if n, err := migrations.PruneExpiredUsageRecords(t.Context(), env.app, 30); err == nil || n != 0 {
		t.Fatalf("unavailable catalog: deleted=%d, err=%v", n, err)
	}
	var raw, keys, missing, free int64
	if err := env.app.DB().NewQuery(`SELECT (SELECT COUNT(*) FROM usage_records), (SELECT COUNT(*) FROM usage_archived_keys),
		archived_unpriced_tokens, archived_free_tokens FROM usage_hourly_rollups`).Row(&raw, &keys, &missing, &free); err != nil {
		t.Fatal(err)
	}
	if raw != 1 || keys != 0 || missing != 0 || free != 0 {
		t.Fatalf("unavailable catalog: raw=%d keys=%d missing=%d free=%d", raw, keys, missing, free)
	}
}

func TestAnalyticsMixedPricingExports(test *testing.T) {
	env := newTestEnv(test)
	_, token := env.createUser(test, "coverage@example.invalid", "member", "", false)
	// Explicitly configure fixture-free-model at $0/token in pricing catalog to verify known-zero vs unpriced.
	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "fixture-free-model",
		InputCostPerToken:  0,
		OutputCostPerToken: 0,
	}); err != nil {
		test.Fatalf("UpsertManualPrice zero model: %v", err)
	}
	start := time.Date(2024, 5, 11, 10, 0, 0, 0, time.UTC)
	zero := 0.0
	env.addDeviceUsage(test, token, protocol.UsageRecordDTO{Tool: "unknown-price", Model: "fixture-unpriced", InputTokens: 10, CostUSD: &zero, RecordedAt: start})
	env.addDeviceUsage(test, token, protocol.UsageRecordDTO{Tool: "free-catalog", Model: "fixture-free-model", InputTokens: 20, RecordedAt: start.Add(time.Hour)})
	env.addDeviceUsage(test, token, protocol.UsageRecordDTO{Tool: "estimated", Model: "gpt-4o", InputTokens: 1_000_000, RecordedAt: start.Add(2 * time.Hour)})
	const path = "/api/tokenpulse/analytics/export?range=custom&from=2024-05-11&to=2024-05-11&tz=UTC&format="
	response := env.doJSON(test, http.MethodGet, path+"json", token, nil)
	var data protocol.AnalyticsResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil || len(data.ByModel) != 3 || len(data.ByTool) != 3 || len(data.ByDevice) != 3 || len(data.Timeseries) != 3 {
		test.Fatalf("expected three distinct rows per dimension: %s", response.Body.String())
	}
	if !data.KPI.PartialCost || data.KPI.CostUnavailable {
		test.Fatalf("expected mixed pricing KPI PartialCost=true CostUnavailable=false, got %+v", data.KPI)
	}
	export := env.doJSON(test, http.MethodGet, path+"csv", token, nil)
	rows, err := csv.NewReader(export.Body).ReadAll()
	if export.Code != http.StatusOK || err != nil || len(rows) == 0 || len(rows[0]) != 9 {
		test.Fatalf("CSV export: HTTP %d, %v", export.Code, err)
	}
	amounts := make(map[string]string)
	for _, row := range rows {
		amounts[row[0]+":"+row[6]] = row[7]
	}
	check := func(section string, tokens int64, cost float64, unavailable bool) {
		test.Helper()
		key := section + ":" + strconv.FormatInt(tokens, 10)
		if unavailable != (tokens == 10) || (tokens == 1_000_000) != (cost > 0) {
			test.Errorf("%s JSON cost=%v unavailable=%t", key, cost, unavailable)
		}
		want := strconv.FormatFloat(cost, 'f', 6, 64)
		if tokens == 10 {
			want = ""
		}
		if amount, found := amounts[key]; !found || amount != want {
			test.Errorf("%s CSV amount=%q found=%t, want %q", key, amount, found, want)
		}
	}
	for index, model := range data.ByModel {
		tool, device, point := data.ByTool[index], data.ByDevice[index], data.Timeseries[index]
		check("model", model.TotalTokens, model.CostUSD, model.CostUnavailable)
		check("tool", tool.TotalTokens, tool.CostUSD, tool.CostUnavailable)
		check("device", device.TotalTokens, device.CostUSD, device.CostUnavailable)
		check("timeseries", point.TotalTokens, point.CostUSD, point.CostUnavailable)
	}

	// Guest mode (PricingCoverage == nil) must expose KPI.CostUnavailable=true and blank CSV total
	// for unpriced-only models (even if device sent CostUSD=0), while keeping 0.000000 for catalog $0 models.
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	unpricedGuestJSON := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics?range=all&model=fixture-unpriced", "", nil)
	var guestData protocol.AnalyticsResponse
	if unpricedGuestJSON.Code != http.StatusOK || json.Unmarshal(unpricedGuestJSON.Body.Bytes(), &guestData) != nil || !guestData.KPI.CostUnavailable {
		test.Fatalf("expected guest KPI.CostUnavailable=true for unpriced model: HTTP %d kpi=%+v", unpricedGuestJSON.Code, guestData.KPI)
	}
	unpricedGuest := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=all&model=fixture-unpriced", "", nil)
	if unpricedGuest.Code != http.StatusOK || !strings.Contains(unpricedGuest.Body.String(), "kpi,total,10,0,0,0,10,,1") {
		test.Fatalf("expected blank kpi total cost for unpriced guest CSV: HTTP %d\n%s", unpricedGuest.Code, unpricedGuest.Body.String())
	}
	zeroGuest := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=all&model=fixture-free-model", "", nil)
	if zeroGuest.Code != http.StatusOK || !strings.Contains(zeroGuest.Body.String(), "kpi,total,20,0,0,0,20,0.000000,1") {
		test.Fatalf("expected 0.000000 kpi total cost for catalog-zero guest CSV: HTTP %d\n%s", zeroGuest.Code, zeroGuest.Body.String())
	}
}

func TestGuestAnalyticsIncludesArchivedRollups(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	test.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(test)
	_, token := env.createUser(test, "guest-archive@example.invalid", "member", "", false)
	now := time.Now().UTC()
	env.addDeviceUsage(test, token,
		protocol.UsageRecordDTO{DedupKey: "guest-old", Tool: "codex", Model: "gpt-4o", InputTokens: 100, RecordedAt: now.AddDate(0, 0, -10)},
		protocol.UsageRecordDTO{DedupKey: "guest-new", Tool: "codex", Model: "gpt-4o", InputTokens: 40, RecordedAt: now.Add(-time.Hour)},
	)
	if count, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 7); err != nil || count != 1 {
		test.Fatalf("prune: deleted=%d err=%v", count, err)
	}
	if err := migrations.EnsureSchema(env.app); err != nil {
		test.Fatal(err)
	}
	heatmapTokens := func(days []protocol.HeatmapDay) int64 {
		var total int64
		for _, day := range days {
			total += day.TotalTokens
		}
		return total
	}
	for _, path := range []string{
		"/api/tokenpulse/analytics?range=30d&tz=UTC",
		"/api/tokenpulse/analytics/export?format=json&range=30d&tz=UTC",
	} {
		resp := env.doJSON(test, http.MethodGet, path, "", nil)
		var data protocol.AnalyticsResponse
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &data) != nil {
			test.Fatalf("guest %s: HTTP %d body=%s", path, resp.Code, resp.Body.String())
		}
		if data.KPI.TotalTokens != 140 || data.KPI.RecordCount != 2 || heatmapTokens(data.Heatmap) != 140 {
			test.Fatalf("guest %s must include archived rollups in KPI and heatmap, got kpi=%+v heatmap=%+v", path, data.KPI, data.Heatmap)
		}
	}

	fromDate := now.AddDate(0, 0, -10).Format("2006-01-02")
	toDate := now.Format("2006-01-02")
	for _, path := range []string{
		"/api/tokenpulse/analytics?from=" + fromDate + "&to=" + toDate + "&tz=UTC",
		"/api/tokenpulse/analytics/export?format=json&from=" + fromDate + "&to=" + toDate + "&tz=UTC",
	} {
		resp := env.doJSON(test, http.MethodGet, path, "", nil)
		var data protocol.AnalyticsResponse
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &data) != nil {
			test.Fatalf("guest explicit range %s: HTTP %d body=%s", path, resp.Code, resp.Body.String())
		}
		if data.KPI.TotalTokens != 40 || data.KPI.RecordCount != 1 || heatmapTokens(data.Heatmap) != 40 {
			test.Fatalf("guest explicit range %s must restrict KPI and heatmap to retained raw records, got kpi=%+v heatmap=%+v", path, data.KPI, data.Heatmap)
		}
		if data.Period.Approximate || data.Previous != nil {
			test.Fatalf("guest explicit range %s must not advertise archived/previous data: period=%+v previous=%+v", path, data.Period, data.Previous)
		}
	}
}

func TestAnalyticsUsageDetails(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(test)
	_, token := env.createUser(test, "viewer@example.invalid", "member", "fixture", true)
	_, peer := env.createUser(test, "peer@example.invalid", "member", "fixture", true)
	_, private := env.createUser(test, "private@example.invalid", "member", "fixture", false)
	first := protocol.HashOneWay("fixture-alpha")
	second := protocol.HashOneWay("fixture-beta")
	session := protocol.HashOneWay("fixture-session")
	start := time.Date(2024, 5, 11, 11, 10, 0, 123_000_000, time.UTC)
	previous := start.Add(-24 * time.Hour)
	end := start.Add(time.Hour)
	zero := 0.0
	device := env.addDeviceUsage(test, token,
		protocol.UsageRecordDTO{ProjectHash: first, SessionHash: session, Tool: "codex", Model: "gpt-4o", InputTokens: 10, OutputTokens: 20, RecordedAt: start},
		protocol.UsageRecordDTO{ProjectHash: first, SessionHash: session, Tool: "codex", Model: "gpt-4o", CacheReadTokens: 30, CostUSD: &zero, RecordedAt: end},
		protocol.UsageRecordDTO{ProjectHash: first, SessionHash: session, Tool: "other", CacheWriteTokens: 10, RecordedAt: start},
		protocol.UsageRecordDTO{Tool: "codex", InputTokens: 12, RecordedAt: start},
		protocol.UsageRecordDTO{Tool: "codex", InputTokens: 8, RecordedAt: start},
		protocol.UsageRecordDTO{ProjectHash: first, SessionHash: session, Tool: "codex", InputTokens: 7, RecordedAt: previous},
		protocol.UsageRecordDTO{ProjectHash: second, SessionHash: session, Tool: "codex", InputTokens: 500, RecordedAt: previous},
	)
	if _, err := env.app.DB().NewQuery(`UPDATE usage_records SET project_hash='fake-project-key', session_hash='fake-session-key' WHERE input_tokens=8`).Execute(); err != nil {
		test.Fatal(err)
	}
	env.addDeviceUsage(test, peer, protocol.UsageRecordDTO{ProjectHash: second, SessionHash: session, Tool: "codex", Model: "gpt-4o", InputTokens: 10, RecordedAt: start})
	hidden := env.addDeviceUsage(test, private, protocol.UsageRecordDTO{ProjectHash: first, SessionHash: session, Tool: "codex", InputTokens: 500, RecordedAt: start})
	const endpoint = "/api/tokenpulse/analytics"
	const window = "?range=custom&from=2024-05-11&to=2024-05-11&tz=UTC&compare=previous"
	read := func(path string) protocol.AnalyticsResponse {
		test.Helper()
		response := env.doJSON(test, http.MethodGet, endpoint+path, token, nil)
		if strings.Contains(response.Body.String(), "fake-project-key") || strings.Contains(response.Body.String(), "fake-session-key") {
			test.Fatalf("invalid legacy identifiers exposed in %s", path)
		}
		var data protocol.AnalyticsResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil {
			test.Fatalf("analytics %s: HTTP %d %s", path, response.Code, response.Body.String())
		}
		return data
	}
	data := read(window)
	if data.KPI.TotalTokens != 100 || len(data.ByProject) != 3 || data.ByProject[0].Key != first || data.ByProject[0].TotalTokens != 70 || len(data.BySession) != 3 {
		test.Fatalf("team rankings: %+v %+v", data.ByProject, data.BySession)
	}
	if detail := data.Detail; detail == nil || detail.Archived || detail.FirstAt != start.Format("2006-01-02T15:04:05.000Z") || detail.LastAt != end.Format("2006-01-02T15:04:05.000Z") || detail.UnidentifiedSessionTokens != 20 {
		test.Fatalf("detail window: %+v", detail)
	}
	if top := data.BySession[0]; top.Key != session || top.DeviceID != device.DeviceID || top.Tool != "codex" || top.TotalTokens != 60 || top.RecordCount != 2 || top.FirstAt != data.Detail.FirstAt || top.LastAt != data.Detail.LastAt {
		test.Fatalf("session identity and timeline: %+v", top)
	}
	coverage := data.PricingCoverage
	if coverage == nil || coverage.ReportedTokens != 0 || coverage.EstimatedTokens != 70 || coverage.UnpricedTokens != 30 || coverage.CoverageRate == nil || *coverage.CoverageRate != 0.7 ||
		!slices.Equal(coverage.UnpricedModels, []protocol.UnpricedModel{{Model: "fixture-model", TotalTokens: 30}}) {
		test.Fatalf("token-weighted coverage under unified Hub pricing: %+v", coverage)
	}
	if merged := read(window + "&project=" + first + "," + second); merged.KPI.TotalTokens != 80 || len(merged.ByProject) != 2 || merged.Detail == nil || merged.Detail.UnidentifiedSessionTokens != 0 {
		test.Fatalf("merged project filter: %+v", merged)
	}
	if missing := read(window + "&project=unknown"); missing.KPI.TotalTokens != 20 || len(missing.BySession) != 0 || missing.PricingCoverage == nil || missing.PricingCoverage.CoverageRate == nil || *missing.PricingCoverage.CoverageRate != 0 {
		test.Fatalf("unknown project with no pricing: %+v", missing)
	}
	if exported := read("/export" + window + "&project=unknown&format=json"); len(exported.ByProject) != 1 || exported.ByProject[0].Key != "unknown" || exported.ByProject[0].TotalTokens != 20 || len(exported.BySession) != 0 {
		test.Fatalf("unidentified export: %+v %+v", exported.ByProject, exported.BySession)
	}
	unpriced := env.doJSON(test, http.MethodGet, endpoint+"/export"+window+"&project=unknown&format=csv", token, nil)
	if unpriced.Code != http.StatusOK || !strings.Contains(unpriced.Body.String(), "pricing,unpriced,,,,,20,,") || !strings.Contains(unpriced.Body.String(), "kpi,total,20,0,0,0,20,,2") {
		test.Fatalf("fully unpriced CSV should leave the amount blank: %s", unpriced.Body.String())
	}
	filter := "&session=" + session + "&tool=codex&device=" + device.DeviceID
	if selected := read(window + filter); selected.KPI.TotalTokens != 60 || len(selected.BySession) != 1 || len(selected.Timeseries) != 2 || selected.Timeseries[1].TotalTokens != 30 {
		test.Fatalf("session filter must include device and tool: %+v", selected)
	}
	query := window + filter + "&project=" + first
	selected := read(query)
	wantSelectedCost := env.pricingSvc.CalculateCost("gpt-4o", 10, 20, 30, 0)
	if selected.Previous == nil || selected.Previous.KPI.TotalTokens != 7 || selected.KPI.TotalTokens != 60 || selected.PricingCoverage == nil || selected.PricingCoverage.UnpricedTokens != 0 ||
		math.Abs(selected.KPI.TotalCostUSD-wantSelectedCost) > 1e-12 {
		test.Fatalf("combined filters under unified pricing: got cost=%v want=%v resp=%+v", selected.KPI.TotalCostUSD, wantSelectedCost, selected)
	}
	if baseline := selected.Previous.PricingCoverage; baseline == nil || baseline.UnpricedTokens != 7 || baseline.CoverageRate == nil || *baseline.CoverageRate != 0 {
		test.Fatalf("previous coverage must use the same filters and prior window: %+v", baseline)
	}
	if exported := read("/export" + query + "&format=json"); exported.Previous != nil || exported.KPI != selected.KPI || !slices.Equal(exported.Timeseries, selected.Timeseries) {
		test.Fatalf("filtered JSON export: %+v", exported)
	}
	csv := env.doJSON(test, http.MethodGet, endpoint+"/export"+query+"&format=csv", token, nil)
	if csv.Code != http.StatusOK || !strings.Contains(csv.Body.String(), "kpi,total,10,20,30,0,60,") {
		test.Fatalf("filtered CSV export: HTTP %d %s", csv.Code, csv.Body.String())
	}
	if denied := read(window + "&session=" + session + "&tool=codex&device=" + hidden.DeviceID); denied.KPI.RecordCount != 0 || len(denied.BySession) != 0 || len(denied.ByProject) != 0 {
		test.Fatalf("private usage visible after drill-down: %+v", denied)
	}
	for _, path := range []string{endpoint + "?range=all", endpoint + "/export?range=all&format=json"} {
		guest := env.doJSON(test, http.MethodGet, path, "", nil)
		if guest.Code != http.StatusOK {
			test.Fatalf("public analytics: HTTP %d", guest.Code)
		}
		for _, excluded := range []string{first, second, session, `"by_project"`, `"by_session"`, `"detail"`, `"pricing_coverage"`} {
			if strings.Contains(guest.Body.String(), excluded) {
				test.Errorf("public response contains %q", excluded)
			}
		}
		for _, suffix := range []string{"&project=" + first, filter} {
			if response := env.doJSON(test, http.MethodGet, path+suffix, "", nil); response.Code != http.StatusUnauthorized {
				test.Errorf("guest filter %s: HTTP %d", suffix, response.Code)
			}
		}
	}
	for _, invalid := range []string{"project=alias", "project=unknown," + first, "project=" + strings.Repeat(first+",", 32) + second, "session=" + session, "session=invalid&tool=codex&device=" + device.DeviceID} {
		if response := env.doJSON(test, http.MethodGet, endpoint+"?"+invalid, token, nil); response.Code != http.StatusBadRequest {
			test.Errorf("invalid filter %s: HTTP %d", invalid, response.Code)
		}
	}
	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: "fixture-model"}); err != nil {
		test.Fatal(err)
	}
	if priced := read(window).PricingCoverage; priced == nil || priced.ReportedTokens != 0 || priced.EstimatedTokens != 100 || len(priced.UnpricedModels) != 0 || priced.CoverageRate == nil || *priced.CoverageRate != 1 {
		test.Fatalf("a matched zero rate is not missing pricing: %+v", priced)
	}
}

func TestAnalyticsUsageDetailLimits(test *testing.T) {
	env := newTestEnv(test)
	_, token := env.createUser(test, "ranking@example.invalid", "member", "", false)
	stamp := time.Now().UTC().Add(-time.Minute)
	records := []protocol.UsageRecordDTO{{RecordedAt: stamp, InputTokens: 1}}
	for index := range 101 {
		records = append(records, protocol.UsageRecordDTO{
			ProjectHash: protocol.HashOneWay("project-" + strconv.Itoa(index)),
			SessionHash: protocol.HashOneWay("session-" + strconv.Itoa(index)),
			InputTokens: int64(index + 2), RecordedAt: stamp,
		})
	}
	env.addDeviceUsage(test, token, records...)
	response := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics?range=all", token, nil)
	var data protocol.AnalyticsResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil || data.Detail == nil || !data.Detail.ProjectsTruncated || !data.Detail.SessionsTruncated {
		test.Fatalf("expected both truncation flags: HTTP %d %+v", response.Code, data.Detail)
	}
	if len(data.BySession) != 20 || data.BySession[19].TotalTokens != 83 || len(data.ByProject) != 101 || !slices.ContainsFunc(data.ByProject, func(item protocol.BreakdownItem) bool {
		return item.Key == "unknown" && item.TotalTokens == 1
	}) {
		test.Fatalf("expected the top 20 sessions and top 100 projects plus unknown, got %d and %d", len(data.BySession), len(data.ByProject))
	}
}

func TestAnalyticsPeriodWindows(test *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		test.Fatal(err)
	}
	at := func(month time.Month, day, hour int) time.Time {
		return time.Date(2024, month, day, hour, 0, 0, 0, berlin).UTC()
	}
	now := at(3, 31, 12)
	for _, window := range []struct {
		query                        string
		from, to, priorFrom, priorTo time.Time
		hourly                       bool
	}{
		{"range=today", at(3, 31, 0), now, at(3, 30, 0), at(3, 30, 12), true},
		{"range=yesterday", at(3, 30, 0), at(3, 31, 0), at(3, 29, 0), at(3, 30, 0), true},
		{"range=this_week", at(3, 25, 0), now, at(3, 18, 0), at(3, 24, 12), false},
		{"range=last_week", at(3, 18, 0), at(3, 25, 0), at(3, 11, 0), at(3, 18, 0), false},
		{"range=this_month", at(3, 1, 0), now, at(2, 1, 0), at(3, 1, 0), false},
		{"range=last_month", at(2, 1, 0), at(3, 1, 0), at(1, 1, 0), at(2, 1, 0), false},
		{"range=custom&from=2024-03-29&to=2024-03-31", at(3, 29, 0), now, at(3, 26, 0), at(3, 28, 12), false},
		{"range=24h", at(3, 30, 11), now, at(3, 29, 11), at(3, 30, 11), true},
		{"", at(3, 1, 11), now, at(1, 31, 11), at(3, 1, 11), false},
	} {
		query, err := url.ParseQuery(window.query)
		if err != nil {
			test.Fatal(err)
		}
		query.Set("tz", berlin.String())
		query.Set("compare", "previous")
		current, prior, err := resolveAnalyticsPeriods(query, now)
		if err != nil || prior == nil || !current.from.Equal(window.from) || !current.to.Equal(window.to) ||
			!prior.from.Equal(window.priorFrom) || !prior.to.Equal(window.priorTo) || current.hourly != window.hourly || prior.hourly != window.hourly {
			test.Errorf("%s: current=%+v prior=%+v err=%v, want %+v", query.Encode(), current, prior, err, window)
		}
	}
	all, prior, err := resolveAnalyticsPeriods(url.Values{"range": {"all"}}, now)
	if err != nil || prior != nil || !all.from.IsZero() || !all.to.Equal(now) || all.hourly {
		test.Errorf("all: current=%+v prior=%+v err=%v", all, prior, err)
	}
	for _, query := range []url.Values{
		{"range": {"all"}, "compare": {"previous"}},
		{"range": {"today"}, "compare": {"unknown"}},
		{"from": {"2024-03-01"}, "compare": {"previous"}},
		{"range": {"this_month"}, "from": {"2024-03-01"}},
		{"to": {"9999-12-31"}},
		{"range": {"today"}, "tz": {"+03:00"}},
	} {
		if _, _, err := resolveAnalyticsPeriods(query, now); err == nil {
			test.Errorf("accepted invalid parameters: %s", query.Encode())
		}
	}
}

func TestAnalyticsPeriodComparison(test *testing.T) {
	env := newTestEnv(test)
	_, token := env.createUser(test, "period@example.invalid", "member", "team", true)
	_, private := env.createUser(test, "private@example.invalid", "member", "team", false)
	create := func(owner string) string {
		test.Helper()
		response := env.doJSON(test, http.MethodPost, "/api/tokenpulse/devices", owner, protocol.CreateDeviceRequest{Name: "fixture"})
		var device protocol.CreateDeviceResponse
		if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &device) != nil {
			test.Fatalf("create device: HTTP %d", response.Code)
		}
		return device.DeviceToken
	}
	ingest := func(device string, records ...protocol.UsageRecordDTO) {
		test.Helper()
		response := env.doJSON(test, http.MethodPost, "/api/tokenpulse/ingest", device, protocol.IngestBatchRequest{Records: records})
		var ack protocol.IngestBatchResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &ack) != nil || ack.Accepted != len(records) {
			test.Fatalf("ingest: HTTP %d, %+v", response.Code, ack)
		}
	}
	read := func(path string) protocol.AnalyticsResponse {
		test.Helper()
		response := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics"+path, token, nil)
		var data protocol.AnalyticsResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil {
			test.Fatalf("analytics %s: HTTP %d %s", path, response.Code, response.Body.String())
		}
		return data
	}
	record := func(key, tool string, at time.Time, tokens int64) protocol.UsageRecordDTO {
		return protocol.UsageRecordDTO{DedupKey: key, Tool: tool, Model: "fixture", RecordedAt: at, InputTokens: tokens}
	}
	device := create(token)
	prior := time.Date(2024, 11, 1, 18, 5, 0, 0, time.UTC)
	start := time.Date(2024, 11, 2, 4, 0, 0, 0, time.UTC)
	firstOneAM := time.Date(2024, 11, 3, 5, 0, 0, 0, time.UTC)
	ingest(device,
		record("prior", "codex", prior, 13), record("start", "codex", start, 2),
		record("edt", "codex", firstOneAM, 3), record("est", "codex", firstOneAM.Add(time.Hour), 4),
		record("exclusive-end", "codex", start.Add(49*time.Hour), 100),
		record("zero", "idle", prior, 0), record("new", "new", start, 7),
	)
	ingest(create(private), record("prior", "codex", prior, 500), record("start", "codex", start, 500), record("new", "new", prior, 500))
	ingest(device, record("odd-hour", "boundary", prior, 8))

	const query = "?range=custom&from=2024-11-02&to=2024-11-03&tz=America%2FNew_York&compare=previous&tool="
	data := read(query + "codex")
	if data.Period.TZ != "America/New_York" || data.Period.Bucket != "hour" || data.Period.From != "2024-11-02T04:00:00Z" || data.Period.To != "2024-11-04T05:00:00Z" {
		test.Fatalf("49-hour calendar window: %+v", data.Period)
	}
	if data.KPI.TotalTokens != 9 || data.KPI.RecordCount != 3 || len(data.Timeseries) != 3 || data.Timeseries[1].Timestamp == data.Timeseries[2].Timestamp {
		test.Fatalf("repeated hour must remain distinct: %+v %+v", data.KPI, data.Timeseries)
	}
	if prev := data.Previous; prev == nil || !prev.Available || prev.Period.From != "2024-10-31T04:00:00Z" || prev.Period.To != data.Period.From ||
		prev.KPI.TotalTokens != 13 || prev.KPI.RecordCount != 1 || len(prev.Timeseries) != 1 || prev.Timeseries[0].TotalTokens != 13 {
		test.Fatalf("filtered previous two calendar days: %+v", prev)
	}
	if prev := read(query + "idle").Previous; prev == nil || !prev.Available || prev.KPI.RecordCount != 1 || prev.KPI.TotalTokens != 0 {
		test.Fatalf("recorded zero: %+v", prev)
	}
	if prev := read(query + "new").Previous; prev == nil || prev.Available || prev.KPI.RecordCount != 0 {
		test.Fatalf("no visible records: %+v", prev)
	}
	exported := read("/export" + query + "codex&format=json")
	if exported.Previous != nil || exported.KPI.TotalTokens != 9 || !slices.Equal(exported.Timeseries, data.Timeseries) {
		test.Fatalf("JSON export must contain only current usage: %+v", exported)
	}
	csv := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics/export"+query+"codex&format=csv", token, nil)
	if csv.Code != http.StatusOK || !strings.Contains(csv.Body.String(), "kpi,total,9,0,0,0,9,") || strings.Contains(csv.Body.String(), "2024-11-01") {
		test.Fatalf("CSV export: HTTP %d %s", csv.Code, csv.Body.String())
	}

	for _, day := range []struct{ zone, date, from, to, first, second string }{
		{"Asia/Amman", "2021-10-29", "2021-10-28T21:00:00Z", "2021-10-29T22:00:00Z", "2021-10-28T21:00Z", "2021-10-28T22:00Z"},
		{"Australia/Lord_Howe", "2024-10-06", "2024-10-05T13:30:00Z", "2024-10-06T13:00:00Z", "2024-10-05T15:30Z", "2024-10-05T16:00Z"},
		{"America/New_York", "2024-03-10", "2024-03-10T05:00:00Z", "2024-03-11T04:00:00Z", "2024-03-10T06:00Z", "2024-03-10T07:00Z"},
	} {
		var records []protocol.UsageRecordDTO
		for index, stamp := range []string{day.first, day.second} {
			at, err := time.Parse("2006-01-02T15:04Z", stamp)
			if err != nil {
				test.Fatal(err)
			}
			records = append(records, record(stamp, "codex", at, int64(index+1)))
		}
		ingest(device, records...)
		result := read("?range=custom&from=" + day.date + "&to=" + day.date + "&tz=" + day.zone + "&compare=previous")
		if result.Period.From != day.from || result.Period.To != day.to || result.Period.Bucket != "hour" ||
			result.Previous == nil || result.Previous.Available || result.Previous.Period.To != day.from {
			test.Errorf("%s boundaries: %+v previous=%+v", day.zone, result.Period, result.Previous)
		}
		if result.KPI.TotalTokens != 3 || len(result.Timeseries) != 2 || result.Timeseries[0].Timestamp != day.first || result.Timeseries[1].Timestamp != day.second {
			test.Errorf("%s transition: %+v %+v", day.zone, result.KPI, result.Timeseries)
		}
	}
	for _, date := range []string{"2024-02-30", "9999-12-31"} {
		path := "/api/tokenpulse/analytics?range=custom&from=" + date + "&to=" + date + "&tz=UTC"
		if response := env.doJSON(test, http.MethodGet, path, token, nil); response.Code != http.StatusBadRequest {
			test.Errorf("invalid date %s: HTTP %d, want 400", date, response.Code)
		}
	}

	if count, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 30); err != nil || count == 0 {
		test.Fatalf("prune: deleted=%d, err=%v", count, err)
	}
	ingest(device, record("late", "codex", prior.Add(50*time.Minute), 17))
	local := read("?range=custom&from=2024-11-02&to=2024-11-02&tz=Asia%2FKolkata&compare=previous&tool=codex")
	if local.KPI.TotalTokens != 19 || local.KPI.RecordCount != 2 || len(local.ByTool) != 1 || local.ByTool[0].TotalTokens != 19 ||
		len(local.ByDevice) != 1 || local.ByDevice[0].TotalTokens != 19 || len(local.ByModel) != 1 || local.ByModel[0].TotalTokens != 19 {
		test.Fatalf("archived and late usage after local midnight: %+v", local)
	}
	if prev := local.Previous; prev == nil || !prev.Available || !prev.Period.Approximate || prev.KPI.TotalTokens != 13 || prev.KPI.RecordCount != 1 {
		test.Fatalf("archived remainder before local midnight: %+v", prev)
	}
	boundary := read("?range=custom&from=2024-11-02&to=2024-11-02&tz=Asia%2FKolkata&compare=previous&tool=boundary")
	if !boundary.Period.Approximate || boundary.KPI.RecordCount != 0 || boundary.Previous == nil || boundary.Previous.KPI.TotalTokens != 8 {
		test.Fatalf("an archive bucket crossing midnight must be marked, not double counted: %+v", boundary)
	}
	if result := read(query + "new"); result.Previous == nil || result.Previous.Available || result.Previous.Period.Approximate {
		test.Fatalf("private archive must not affect prior availability or precision: %+v", result.Previous)
	}
	if legacy := read("?from=2024-11-01&to=2024-11-01&tool=codex"); legacy.KPI.TotalTokens != 30 || legacy.KPI.RecordCount != 2 {
		test.Fatalf("legacy UTC dates must count the mixed hour once: %+v", legacy.KPI)
	}
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	for _, endpoint := range []string{"/api/tokenpulse/analytics?", "/api/tokenpulse/analytics/export?format=json&"} {
		response := env.doJSON(test, http.MethodGet, endpoint+"from=2024-11-01&to=2024-11-01&tool=codex", "", nil)
		var guest protocol.AnalyticsResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &guest) != nil || guest.KPI.TotalTokens != 17 || guest.Period.Approximate || guest.Previous != nil {
			test.Fatalf("public legacy dates must stay limited to retained records: %d, %+v", response.Code, guest)
		}
	}
	const ownerWhere = "owner = {:owner}"
	for _, history := range []struct {
		source string
		params dbx.Params
	}{
		{historicalUsage, dbx.Params{"current_hour": time.Now().UTC().Truncate(time.Hour).Format(sqliteTimeLayout)}},
		{usageWithRetainedTimes(ownerWhere), dbx.Params{}},
	} {
		history.params["owner"] = local.ByDevice[0].Owner
		var total, count int64
		err := env.app.DB().NewQuery("SELECT SUM(input_tokens), SUM(record_count) FROM "+history.source+" WHERE "+ownerWhere+" AND tool = 'codex'").Bind(history.params).Row(&total, &count)
		if err != nil || total != 148 || count != 12 {
			test.Errorf("lifetime usage without range parameters: tokens=%d, records=%d, err=%v", total, count, err)
		}
	}
}

func TestAnalyticsTimeBoundsAndAllRangeDST(t *testing.T) {
	env := newTestEnv(t)
	_, tok := env.createUser(t, "bounds@example.com", "member", "", false)

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	for _, query := range []url.Values{
		{"from": {"1969-12-31"}},
		{"from": {"0001-01-01"}},
		{"to": {"1969-12-31"}},
		{"to": {"2099-01-01"}},
		{"to": {"9999-12-30"}},
		{"from": {"2026-06-15"}, "to": {"2026-06-18"}},
	} {
		if _, _, err := resolveAnalyticsPeriods(query, now); err == nil {
			t.Errorf("expected out-of-bounds query %s to be rejected", query.Encode())
		}
	}
	// Today's end-of-day date must remain valid (within now + 24h).
	if _, _, err := resolveAnalyticsPeriods(url.Values{"from": {"2026-06-15"}, "to": {"2026-06-15"}}, now); err != nil {
		t.Fatalf("expected same-day from/to to succeed, got %v", err)
	}

	// HTTP-level 400 checks for extreme past/future non-calendar bounds.
	for _, qs := range []string{
		"?from=1969-12-31&tz=America/New_York",
		"?from=0001-01-01&to=9999-12-30&tz=America/New_York",
		"?to=2099-01-01&tz=America/New_York",
	} {
		if resp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics"+qs, tok, nil); resp.Code != http.StatusBadRequest {
			t.Errorf("GET /analytics%s status = %d, want 400", qs, resp.Code)
		}
	}

	// range=all in DST timezone with no records must succeed with empty timeseries.
	emptyResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=all&tz=America/New_York", tok, nil)
	if emptyResp.Code != http.StatusOK {
		t.Fatalf("range=all empty status=%d body=%s", emptyResp.Code, emptyResp.Body.String())
	}

	// range=all with data spanning a DST transition in America/New_York (2024-11-03 06:00Z).
	// Record 1: 2024-11-03 03:30Z = 2024-11-02 23:30 EDT -> local day 2024-11-02
	// Record 2: 2024-11-03 06:30Z = 2024-11-03 01:30 EST -> local day 2024-11-03
	env.addDeviceUsage(t, tok,
		protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 100, RecordedAt: time.Date(2024, 11, 3, 3, 30, 0, 0, time.UTC)},
		protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 200, RecordedAt: time.Date(2024, 11, 3, 6, 30, 0, 0, time.UTC)},
	)
	dstResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=all&tz=America/New_York", tok, nil)
	var data protocol.AnalyticsResponse
	if dstResp.Code != http.StatusOK || json.Unmarshal(dstResp.Body.Bytes(), &data) != nil {
		t.Fatalf("range=all DST status=%d body=%s", dstResp.Code, dstResp.Body.String())
	}
	if len(data.Timeseries) != 2 || data.Timeseries[0].Timestamp != "2024-11-02" || data.Timeseries[0].TotalTokens != 100 ||
		data.Timeseries[1].Timestamp != "2024-11-03" || data.Timeseries[1].TotalTokens != 200 {
		t.Fatalf("range=all DST timeseries = %+v", data.Timeseries)
	}

	// Clamped bucketSQL for a recent span must emit only the transitions within that span, not since 1970.
	ny, _ := time.LoadLocation("America/New_York")
	clamped := analyticsWindow{
		from:     time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		to:       time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC),
		location: ny,
	}
	expr, wholeHours := clamped.bucketSQL()
	if !wholeHours || strings.Count(expr, "WHEN ") != 2 {
		t.Fatalf("expected 2 DST WHEN clauses for 2025 NY span, got wholeHours=%v expr=%s", wholeHours, expr)
	}
}

func TestRetainedUsageSQLPushdownAndRollupCoverage(t *testing.T) {
	env := newTestEnv(t)
	alice, aliceTok := env.createUser(t, "push-alice@example.com", "member", "", false)
	_, bobTok := env.createUser(t, "push-bob@example.com", "member", "", false)

	// 1. Empty DB: rollups ready, no archive.
	ready, archived, err := rollupCoverage(t.Context(), env.app)
	if err != nil || !ready || archived {
		t.Fatalf("empty coverage = (%v, %v, %v), want (true, false, nil)", ready, archived, err)
	}

	oldTime := time.Now().UTC().AddDate(0, 0, -45).Truncate(time.Hour).Add(10 * time.Minute)
	env.addDeviceUsage(t, aliceTok,
		protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 100, RecordedAt: oldTime},
		protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 50, RecordedAt: time.Now().UTC().Add(-time.Minute)},
	)
	env.addDeviceUsage(t, bobTok,
		protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 999, RecordedAt: oldTime},
	)

	// 2. Normal ingest: rollups ready, no archive.
	ready, archived, err = rollupCoverage(t.Context(), env.app)
	if err != nil || !ready || archived {
		t.Fatalf("post-ingest coverage = (%v, %v, %v), want (true, false, nil)", ready, archived, err)
	}

	// 3. Repricing via manual override keeps rollups in sync via triggers.
	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:             "gpt-4o",
		InputCostPerToken: 0.00001,
	}); err != nil {
		t.Fatal(err)
	}
	ready, archived, err = rollupCoverage(t.Context(), env.app)
	if err != nil || !ready || archived {
		t.Fatalf("post-reprice coverage = (%v, %v, %v), want (true, false, nil)", ready, archived, err)
	}

	// 4. Retention pruning sets archived=true and ready=true.
	if deleted, err := migrations.PruneExpiredUsageRecords(t.Context(), env.app, 30); err != nil || deleted != 2 {
		t.Fatalf("prune: deleted=%d err=%v", deleted, err)
	}
	ready, archived, err = rollupCoverage(t.Context(), env.app)
	if err != nil || !ready || !archived {
		t.Fatalf("post-prune coverage = (%v, %v, %v), want (true, true, nil)", ready, archived, err)
	}

	// 5. retainedUsageSQL must push dimWhere into both UNION ALL branches and preserve tenant isolation.
	dimWhere := "owner = {:owner}"
	sqlSrc := retainedUsageSQL(dimWhere, "", "")
	if strings.Count(sqlSrc, "WHERE ("+dimWhere+")") != 3 {
		t.Fatalf("expected dimWhere pushed into CTE and both UNION ALL branches, got SQL:\n%s", sqlSrc)
	}
	var aliceTokens, aliceCount int64
	if err := env.app.DB().NewQuery("SELECT SUM(input_tokens), SUM(record_count) FROM "+sqlSrc+" WHERE "+dimWhere).
		Bind(dbx.Params{"owner": alice.Id}).Row(&aliceTokens, &aliceCount); err != nil {
		t.Fatalf("query retainedUsageSQL: %v", err)
	}
	if aliceTokens != 150 || aliceCount != 2 {
		t.Fatalf("alice retainedUsageSQL = (%d, %d), want (150, 2)", aliceTokens, aliceCount)
	}

	// 6. Out-of-sync rollups (rollup cost drifted or missing rows) must mark ready=false.
	if _, err := env.app.DB().NewQuery("DELETE FROM usage_hourly_rollups").Execute(); err != nil {
		t.Fatal(err)
	}
	ready, archived, err = rollupCoverage(t.Context(), env.app)
	if err != nil || ready || archived {
		t.Fatalf("out-of-sync coverage = (%v, %v, %v), want (false, false, nil)", ready, archived, err)
	}
}

func TestAnalyticsActivityRhythm(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)
	_, tok := env.createUser(t, "rhythm@example.com", "member", "", false)

	zero := 0.0
	// 2024-11-02 is Saturday; 2024-11-03 is Sunday (US DST fall-back at 06:00Z); 2024-11-04 is Monday.
	env.addDeviceUsage(t, tok,
		// Sat 23:30Z -> UTC(Sat=5,23), Shanghai(Sun=6,07), NY(Sat=5,19 EDT)
		protocol.UsageRecordDTO{
			Tool:        "claude-code",
			Model:       "gpt-4o",
			InputTokens: 1_000_000,
			RecordedAt:  time.Date(2024, 11, 2, 23, 30, 0, 0, time.UTC),
		},
		// Sun 05:30Z -> NY(Sun=6,01 EDT); Sun 06:30Z -> NY(Sun=6,01 EST) (same local hour across DST fall-back)
		protocol.UsageRecordDTO{
			Tool:        "codex",
			Model:       "fixture-rhythm-unpriced",
			InputTokens: 100,
			RecordedAt:  time.Date(2024, 11, 3, 5, 30, 0, 0, time.UTC),
		},
		protocol.UsageRecordDTO{
			Tool:        "codex",
			Model:       "fixture-rhythm-zero-reported",
			InputTokens: 200,
			CostUSD:     &zero,
			RecordedAt:  time.Date(2024, 11, 3, 6, 30, 0, 0, time.UTC),
		},
		// Sun 22:30Z -> UTC(Sun=6,22), Shanghai(Mon=0,06), NY(Sun=6,17 EST)
		protocol.UsageRecordDTO{
			Tool:        "claude-code",
			Model:       "fixture-rhythm-unpriced",
			InputTokens: 300,
			RecordedAt:  time.Date(2024, 11, 3, 22, 30, 0, 0, time.UTC),
		},
		// Mon 18:45Z -> Kolkata(+05:30) = Tue 00:15 (Tue=1, 00)
		protocol.UsageRecordDTO{
			Tool:        "claude-code",
			Model:       "fixture-rhythm-zero-reported",
			InputTokens: 400,
			CostUSD:     &zero,
			RecordedAt:  time.Date(2024, 11, 4, 18, 45, 0, 0, time.UTC),
		},
	)

	// Register fixture-rhythm-zero-reported as a $0 catalog rate to verify known-zero vs unpriced slots.
	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "fixture-rhythm-zero-reported",
		InputCostPerToken:  0,
		OutputCostPerToken: 0,
	}); err != nil {
		t.Fatal(err)
	}

	// Force gpt-4o record cost_usd=0 in DB to verify fallback pricing populates slot CostUSD.
	if _, err := env.app.DB().NewQuery("UPDATE usage_records SET cost_usd = 0, cost_reported = 0 WHERE model = 'gpt-4o'").Execute(); err != nil {
		t.Fatal(err)
	}

	read := func(path, authToken string) protocol.AnalyticsResponse {
		t.Helper()
		rec := env.doJSON(t, http.MethodGet, path, authToken, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		var out protocol.AnalyticsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return out
	}

	findSlot := func(slots []protocol.ActivitySlot, weekday, hour int) (protocol.ActivitySlot, bool) {
		for _, s := range slots {
			if s.Weekday == weekday && s.Hour == hour {
				return s, true
			}
		}
		return protocol.ActivitySlot{}, false
	}

	// 1. Asia/Shanghai (+08:00): Sun 22:30Z shifts to Monday 06:00; Sat 23:30Z shifts to Sunday 07:00 with fallback cost.
	sh := read("/api/tokenpulse/analytics?range=custom&from=2024-11-01&to=2024-11-06&tz=Asia%2FShanghai", tok)
	if len(sh.ActivityRhythm) != 5 {
		t.Fatalf("shanghai slots = %+v, want 5", sh.ActivityRhythm)
	}
	if slot, ok := findSlot(sh.ActivityRhythm, 0, 6); !ok || slot.TotalTokens != 300 || !slot.CostUnavailable || slot.RecordCount != 1 {
		t.Fatalf("shanghai Mon 06:00 slot = %+v (ok=%v), want tokens=300 cost_unavailable=true", slot, ok)
	}
	if slot, ok := findSlot(sh.ActivityRhythm, 6, 7); !ok || slot.TotalTokens != 1_000_000 || slot.CostUSD <= 0 || slot.CostUnavailable {
		t.Fatalf("shanghai Sun 07:00 slot = %+v (ok=%v), want fallback cost > 0", slot, ok)
	}
	if slot, ok := findSlot(sh.ActivityRhythm, 6, 14); !ok || slot.TotalTokens != 200 || slot.CostUSD != 0 || slot.CostUnavailable {
		t.Fatalf("shanghai Sun 14:00 reported-zero slot = %+v (ok=%v), want cost=0 cost_unavailable=false", slot, ok)
	}

	// 2. America/New_York DST fall-back: 05:30Z (EDT) and 06:30Z (EST) both land in Sunday 01:00.
	ny := read("/api/tokenpulse/analytics?range=custom&from=2024-11-01&to=2024-11-06&tz=America%2FNew_York", tok)
	if slot, ok := findSlot(ny.ActivityRhythm, 6, 1); !ok || slot.TotalTokens != 300 || slot.RecordCount != 2 || !slot.CostUnavailable {
		t.Fatalf("NY DST Sun 01:00 slot = %+v (ok=%v), want combined tokens=300 records=2 cost_unavailable=true", slot, ok)
	}
	if slot, ok := findSlot(ny.ActivityRhythm, 5, 19); !ok || slot.TotalTokens != 1_000_000 || slot.CostUSD <= 0 {
		t.Fatalf("NY Sat 19:00 EDT slot = %+v (ok=%v)", slot, ok)
	}
	if slot, ok := findSlot(ny.ActivityRhythm, 6, 17); !ok || slot.TotalTokens != 300 {
		t.Fatalf("NY Sun 17:00 EST slot = %+v (ok=%v)", slot, ok)
	}

	// 3. Non-whole-hour timezone Asia/Kolkata (+05:30): Mon 18:45Z -> Tue 00:15 (weekday=1, hour=0).
	ist := read("/api/tokenpulse/analytics?range=custom&from=2024-11-01&to=2024-11-06&tz=Asia%2FKolkata", tok)
	if slot, ok := findSlot(ist.ActivityRhythm, 1, 0); !ok || slot.TotalTokens != 400 || slot.CostUnavailable {
		t.Fatalf("Kolkata Tue 00:00 slot = %+v (ok=%v), want tokens=400 cost_unavailable=false", slot, ok)
	}

	// 4. Dimension filter + Guest mode + JSON/CSV export.
	filtered := read("/api/tokenpulse/analytics?range=all&tz=UTC&tool=codex", tok)
	if len(filtered.ActivityRhythm) != 2 || filtered.KPI.TotalTokens != 300 {
		t.Fatalf("filtered codex rhythm = %+v", filtered.ActivityRhythm)
	}
	guest := read("/api/tokenpulse/analytics?range=all&tz=UTC", "")
	if len(guest.ActivityRhythm) != 5 {
		t.Fatalf("guest rhythm = %+v, want 5 slots", guest.ActivityRhythm)
	}
	exported := read("/api/tokenpulse/analytics/export?range=all&tz=UTC&format=json", tok)
	if len(exported.ActivityRhythm) != 5 {
		t.Fatalf("json export rhythm = %+v, want 5 slots", exported.ActivityRhythm)
	}
	csvRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?range=all&tz=UTC&format=csv", tok, nil)
	if csvRec.Code != http.StatusOK || !strings.HasPrefix(csvRec.Body.String(), "\xef\xbb\xbfsection,key,") {
		t.Fatalf("csv export failed: status=%d", csvRec.Code)
	}

	// 5. Archived hourly rollups + non-whole-hour timezone fallback.
	// Retain the zeroed gpt-4o row until its positive cost reaches the rollup.
	prunePricingRecords(t, env, 4)
	if updated, err := env.pricingSvc.RecalculateModelCostsContext(t.Context(), "gpt-4o"); err != nil || updated != 1 {
		t.Fatalf("recalculate gpt-4o: updated=%d, want 1, err=%v", updated, err)
	}
	prunePricingRecords(t, env, 1)
	archived := read("/api/tokenpulse/analytics?range=all&tz=UTC", tok)
	if !archived.Period.Approximate || len(archived.ActivityRhythm) != 5 {
		t.Fatalf("archived UTC rhythm: approximate=%v slots=%+v", archived.Period.Approximate, archived.ActivityRhythm)
	}
	archivedIST := read("/api/tokenpulse/analytics?range=all&tz=Asia%2FKolkata", tok)
	if !archivedIST.Period.Approximate || len(archivedIST.ActivityRhythm) == 0 {
		t.Fatalf("archived Kolkata rhythm: approximate=%v slots=%+v", archivedIST.Period.Approximate, archivedIST.ActivityRhythm)
	}
}

func TestAnalyticsEfficiencyAndDimensionTimeseries(t *testing.T) {
	env := newTestEnv(t)
	_, tok := env.createUser(t, "eff@example.com", "member", "", false)

	day1 := time.Date(2025, 3, 10, 10, 0, 0, 0, time.UTC)
	day2 := time.Date(2025, 3, 11, 10, 0, 0, 0, time.UTC)

	// 8 distinct tools so Top 6 + __other__ kicks in (tools 7 and 8 fold into __other__).
	// Also test canonical model merging + cache read savings + unpriced fallback cost_unavailable.
	env.addDeviceUsage(t, tok,
		protocol.UsageRecordDTO{Tool: "tool-1", Model: "claude-sonnet-4-5-20250929", InputTokens: 100_000, OutputTokens: 10_000, CacheReadTokens: 1_000_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-1", Model: "anthropic/claude-sonnet-4-5-20250929", InputTokens: 50_000, OutputTokens: 5_000, CacheReadTokens: 500_000, RecordedAt: day2},
		protocol.UsageRecordDTO{Tool: "tool-2", Model: "gpt-4o", InputTokens: 900_000, OutputTokens: 100_000, CacheReadTokens: 1_000_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-3", Model: "gemini-2.5-pro", InputTokens: 800_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-4", Model: "deepseek-chat", InputTokens: 700_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-5", Model: "qwen3-coder", InputTokens: 600_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-6", Model: "glm-4.5", InputTokens: 500_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-7", Model: "kimi-k2", InputTokens: 200_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-8", Model: "fixture-unpriced-tail", InputTokens: 100_000, RecordedAt: day2},
	)

	// Force gpt-4o record cost_usd=0 to verify fallback pricing propagates to tool_timeseries & model_timeseries.
	if _, err := env.app.DB().NewQuery("UPDATE usage_records SET cost_usd = 0, cost_reported = 0 WHERE model = 'gpt-4o'").Execute(); err != nil {
		t.Fatal(err)
	}

	rec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=custom&from=2025-03-10&to=2025-03-11&tz=UTC", tok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("analytics status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out protocol.AnalyticsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}

	// 1. Per-model and per-tool cache savings must sum to KPI.CacheSavingsUSD.
	if out.KPI.CacheSavingsUSD <= 0 {
		t.Fatalf("expected positive KPI.CacheSavingsUSD, got %v", out.KPI.CacheSavingsUSD)
	}
	var sumModelSavings, sumToolSavings float64
	for _, m := range out.ByModel {
		sumModelSavings += m.CacheSavingsUSD
	}
	for _, tl := range out.ByTool {
		sumToolSavings += tl.CacheSavingsUSD
	}
	if math.Abs(sumModelSavings-out.KPI.CacheSavingsUSD) > 1e-6 {
		t.Fatalf("sum(ByModel.CacheSavingsUSD)=%v != KPI=%v", sumModelSavings, out.KPI.CacheSavingsUSD)
	}
	if math.Abs(sumToolSavings-out.KPI.CacheSavingsUSD) > 1e-6 {
		t.Fatalf("sum(ByTool.CacheSavingsUSD)=%v != KPI=%v", sumToolSavings, out.KPI.CacheSavingsUSD)
	}

	// 2. tool_timeseries must have Top 6 + __other__ (= 7 series).
	if len(out.ToolTimeseries) != 7 || out.ToolTimeseries[6].Key != otherSeriesKey {
		t.Fatalf("expected 7 tool series ending in __other__, got %+v", out.ToolTimeseries)
	}
	otherTool := out.ToolTimeseries[6]
	if len(otherTool.Points) != 2 || otherTool.Points[0].TotalTokens != 200_000 || otherTool.Points[1].TotalTokens != 100_000 || !otherTool.Points[1].CostUnavailable {
		t.Fatalf("unexpected __other__ tool series points: %+v", otherTool.Points)
	}
	// tool-2 (gpt-4o) must receive fallback cost > 0 in tool_timeseries.
	var foundTool2 bool
	for _, s := range out.ToolTimeseries {
		if s.Key == "tool-2" {
			foundTool2 = true
			if len(s.Points) != 1 || s.Points[0].CostUSD <= 0 || s.Points[0].CostUnavailable {
				t.Fatalf("tool-2 fallback cost missing in tool_timeseries: %+v", s.Points)
			}
		}
	}
	if !foundTool2 {
		t.Fatalf("tool-2 not found in tool_timeseries")
	}

	// 3. model_timeseries must merge canonical anthropic/claude-sonnet-4-5-20250929 and claude-sonnet-4-5-20250929 into 1 series with 2 days.
	if len(out.ModelTimeseries) != 7 || out.ModelTimeseries[6].Key != otherSeriesKey {
		t.Fatalf("expected 7 model series ending in __other__, got %d", len(out.ModelTimeseries))
	}
	var mergedClaude *protocol.DimensionSeries
	for i := range out.ModelTimeseries {
		if strings.Contains(out.ModelTimeseries[i].Key, "claude-sonnet-4-5") {
			mergedClaude = &out.ModelTimeseries[i]
			break
		}
	}
	if mergedClaude == nil || len(mergedClaude.Points) != 2 {
		t.Fatalf("expected merged claude model series with 2 daily points, got %+v", mergedClaude)
	}
}

func TestAnalyticsByOwnerAndGuestRedaction(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)
	aliceRec, aliceTok := env.createUser(t, "alice-team@example.com", "member", "core", true)
	bobRec, bobTok := env.createUser(t, "bob-team@example.com", "member", "core", true)
	aliceRec.Set("name", "Alice Chen")
	if err := env.app.Save(aliceRec); err != nil {
		t.Fatal(err)
	}
	bobRec.Set("name", "")
	if err := env.app.Save(bobRec); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Add(-2 * time.Minute)
	env.addDeviceUsage(t, aliceTok, protocol.UsageRecordDTO{
		Tool: "claude-code", Model: "claude-sonnet-4-5-20250929",
		InputTokens: 200_000, OutputTokens: 20_000, CacheReadTokens: 400_000, RecordedAt: now,
	})
	env.addDeviceUsage(t, bobTok, protocol.UsageRecordDTO{
		Tool: "codex", Model: "gpt-4o",
		InputTokens: 100_000, OutputTokens: 10_000, RecordedAt: now,
	})

	// Authenticated team view sees both members, email, device count, and per-owner cache savings.
	teamRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d&tz=UTC", aliceTok, nil)
	if teamRec.Code != http.StatusOK {
		t.Fatalf("team analytics status=%d body=%s", teamRec.Code, teamRec.Body.String())
	}
	var team protocol.AnalyticsResponse
	if err := json.Unmarshal(teamRec.Body.Bytes(), &team); err != nil {
		t.Fatal(err)
	}
	if len(team.ByOwner) != 2 {
		t.Fatalf("expected 2 owners in team view, got %+v", team.ByOwner)
	}
	if team.ByOwner[0].OwnerID != aliceRec.Id || team.ByOwner[0].Email != "alice-team@example.com" || team.ByOwner[0].DeviceCount != 1 || team.ByOwner[0].CacheSavingsUSD <= 0 {
		t.Fatalf("unexpected Alice owner summary: %+v", team.ByOwner[0])
	}
	if team.ByOwner[1].OwnerID != bobRec.Id || team.ByOwner[1].TotalTokens != 110_000 || team.ByOwner[1].DeviceCount != 1 {
		t.Fatalf("unexpected Bob owner summary: %+v", team.ByOwner[1])
	}

	// Guest mode must strictly redact emails while preserving device counts and aggregates.
	guestRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d&tz=UTC", "", nil)
	if guestRec.Code != http.StatusOK {
		t.Fatalf("guest analytics status=%d body=%s", guestRec.Code, guestRec.Body.String())
	}
	if strings.Contains(guestRec.Body.String(), "alice-team@example.com") || strings.Contains(guestRec.Body.String(), "bob-team@example.com") {
		t.Fatalf("guest analytics leaked member email: %s", guestRec.Body.String())
	}
	var guest protocol.AnalyticsResponse
	if err := json.Unmarshal(guestRec.Body.Bytes(), &guest); err != nil {
		t.Fatal(err)
	}
	if len(guest.ByOwner) != 2 || guest.ByOwner[0].DeviceCount != 1 || guest.ByOwner[1].DeviceCount != 1 {
		t.Fatalf("guest by_owner device counts missing: %+v", guest.ByOwner)
	}
	for _, o := range guest.ByOwner {
		if o.Email != "" || strings.Contains(o.OwnerName, "@") || o.TeamGroup != "" {
			t.Fatalf("guest by_owner leaked email or team_group: %+v", o)
		}
	}
	for _, fo := range guest.Filters.Owners {
		if fo.Email != "" || fo.TeamGroup != "" || strings.Contains(fo.Name, "@") {
			t.Fatalf("guest filters.owners leaked email or team_group: %+v", fo)
		}
	}
}

func TestGuestRedactionHardening(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)

	// Active user whose display name looks like an email address and belongs to a team_group.
	activeUser, activeTok := env.createUser(t, "active@example.com", "member", "secret-team", true)
	activeUser.Set("name", "ops@company.example")
	if err := env.app.Save(activeUser); err != nil {
		t.Fatal(err)
	}
	// Inactive admin with zero devices and zero usage must not be enumerated in guest Filters.Owners.
	inactiveAdmin, adminTok := env.createUser(t, "hidden-admin@example.com", "admin", "admin-team", false)
	inactiveAdmin.Set("name", "Hidden Admin")
	if err := env.app.Save(inactiveAdmin); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Add(-5 * time.Minute)
	env.addDeviceUsage(t, activeTok, protocol.UsageRecordDTO{
		Tool: "codex", Model: "gpt-4o", InputTokens: 500, RecordedAt: now,
	})

	guestRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d&tz=UTC", "", nil)
	if guestRec.Code != http.StatusOK {
		t.Fatalf("guest analytics status=%d body=%s", guestRec.Code, guestRec.Body.String())
	}
	body := guestRec.Body.String()
	for _, secret := range []string{"ops@company.example", "active@example.com", "hidden-admin@example.com", "Hidden Admin", inactiveAdmin.Id} {
		if strings.Contains(body, secret) {
			t.Fatalf("guest analytics leaked %q in body: %s", secret, body)
		}
	}

	var guest protocol.AnalyticsResponse
	if err := json.Unmarshal(guestRec.Body.Bytes(), &guest); err != nil {
		t.Fatal(err)
	}
	if len(guest.Filters.Owners) != 1 || guest.Filters.Owners[0].ID != activeUser.Id {
		t.Fatalf("guest filters.owners should exclude zero-device/zero-usage accounts, got %+v", guest.Filters.Owners)
	}
	if guest.Filters.Owners[0].TeamGroup != "" || guest.Filters.Owners[0].Email != "" || strings.Contains(guest.Filters.Owners[0].Name, "@") {
		t.Fatalf("guest filters.owners not redacted: %+v", guest.Filters.Owners[0])
	}
	if len(guest.ByOwner) != 1 || guest.ByOwner[0].TeamGroup != "" || guest.ByOwner[0].Email != "" || strings.Contains(guest.ByOwner[0].OwnerName, "@") {
		t.Fatalf("guest by_owner not redacted: %+v", guest.ByOwner)
	}
	if len(guest.ByDevice) != 1 || guest.ByDevice[0].Owner != "" || guest.ByDevice[0].OwnerName != "" {
		t.Fatalf("guest by_device leaked owner or email-like owner_name: %+v", guest.ByDevice)
	}

	// Guests must be rejected with 401 when probing ?owner= on both analytics and export.
	for _, path := range []string{
		"/api/tokenpulse/analytics?range=7d&owner=" + activeUser.Id,
		"/api/tokenpulse/analytics/export?range=7d&format=json&owner=" + activeUser.Id,
	} {
		if r := env.doJSON(t, http.MethodGet, path, "", nil); r.Code != http.StatusUnauthorized {
			t.Fatalf("guest %s: got %d, want 401", path, r.Code)
		}
	}

	// Authenticated admin still sees full owner metadata, inactive admin in Filters.Owners, and can filter by ?owner=.
	adminRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d&tz=UTC&owner="+activeUser.Id, adminTok, nil)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("admin owner filter status=%d body=%s", adminRec.Code, adminRec.Body.String())
	}
	var adminData protocol.AnalyticsResponse
	_ = json.Unmarshal(adminRec.Body.Bytes(), &adminData)
	if len(adminData.Filters.Owners) != 2 || len(adminData.ByOwner) != 1 || adminData.ByOwner[0].TeamGroup != "secret-team" {
		t.Fatalf("admin analytics owner data mismatch: filters=%+v byOwner=%+v", adminData.Filters.Owners, adminData.ByOwner)
	}
}

func TestParseFXRatesEnv(t *testing.T) {
	got := parseFXRatesEnv("cny=7.28, EUR=0.91, USD=99, BOGUS=5, JPY=-1, GBP=abc, HKD=7.8")
	if len(got) != 3 || got["CNY"] != 7.28 || got["EUR"] != 0.91 || got["HKD"] != 7.8 {
		t.Fatalf("unexpected fx_rates: %+v", got)
	}
}

func assertBreakdownSlicesEqual(t *testing.T, label string, got, want []protocol.BreakdownItem) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s length mismatch: got %d (%+v), want %d (%+v)", label, len(got), got, len(want), want)
	}
	for i := range got {
		g, w := got[i], want[i]
		if g.Key != w.Key || g.Label != w.Label ||
			g.InputTokens != w.InputTokens || g.OutputTokens != w.OutputTokens ||
			g.CacheReadTokens != w.CacheReadTokens || g.CacheWriteTokens != w.CacheWriteTokens ||
			g.TotalTokens != w.TotalTokens || g.RecordCount != w.RecordCount ||
			g.CostUnavailable != w.CostUnavailable ||
			math.Abs(g.CostUSD-w.CostUSD) > 1e-9 ||
			math.Abs(g.CacheSavingsUSD-w.CacheSavingsUSD) > 1e-9 {
			t.Fatalf("%s[%d] mismatch:\n got=%+v\nwant=%+v", label, i, g, w)
		}
	}
}

func assertDimensionSeriesEqual(t *testing.T, label string, got, want []protocol.DimensionSeries) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s length mismatch: got %d, want %d", label, len(got), len(want))
	}
	for i := range got {
		if got[i].Key != want[i].Key || got[i].Label != want[i].Label || len(got[i].Points) != len(want[i].Points) {
			t.Fatalf("%s[%d] header mismatch:\n got=%+v\nwant=%+v", label, i, got[i], want[i])
		}
		for j := range got[i].Points {
			gp, wp := got[i].Points[j], want[i].Points[j]
			if gp.Timestamp != wp.Timestamp || gp.TotalTokens != wp.TotalTokens ||
				gp.CostUnavailable != wp.CostUnavailable || math.Abs(gp.CostUSD-wp.CostUSD) > 1e-9 {
				t.Fatalf("%s[%d].Points[%d] mismatch:\n got=%+v\nwant=%+v", label, i, j, gp, wp)
			}
		}
	}
}

// Insert raw values directly so legacy whitespace and empty dimensions reach the analytics queries.
func insertAnalyticsUsage(t *testing.T, env *testEnv, at time.Time, id, tool, model string, input int64, cost float64) {
	t.Helper()
	_, err := env.app.DB().NewQuery(`INSERT INTO usage_records
		(id, dedup_key, device, owner, tool, model, input_tokens, cost_usd, recorded_at)
		VALUES ({:id}, {:id}, 'device-a', 'owner-a', {:tool}, {:model}, {:input}, {:cost}, {:at})`).
		Bind(dbx.Params{"id": id, "tool": tool, "model": model, "input": input, "cost": cost, "at": at.Format(sqliteTimeLayout)}).Execute()
	if err != nil {
		t.Fatalf("insert usage %s: %v", id, err)
	}
}

func readGuestAnalytics(t *testing.T, env *testEnv, suffix string) protocol.AnalyticsResponse {
	t.Helper()
	resp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics"+suffix, "", nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("analytics %s: HTTP %d", suffix, resp.Code)
	}
	var data protocol.AnalyticsResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &data); err != nil {
		t.Fatalf("decode analytics: %v", err)
	}
	return data
}

func TestAnalyticsCanonicalDimensions(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Hour)
	insertAnalyticsUsage(t, env, at, "plain", "writer", "sample", 10, 1)
	insertAnalyticsUsage(t, env, at, "unpriced", " writer ", "sample", 20, 0)
	insertAnalyticsUsage(t, env, at, "alias", "\u2003writer\u2003", " origin/OPENAI.Google.SAMPLE-20250101-free ", 30, 1)
	insertAnalyticsUsage(t, env, at, "empty", "", "", 5, 1)
	insertAnalyticsUsage(t, env, at, "blank", " \u2003 ", "  ", 7, 1)
	// Distinguish filtering by an unknown model from filtering by an unknown tool.
	insertAnalyticsUsage(t, env, at, "cross", "writer", "", 4, 1)

	data := readGuestAnalytics(t, env, "?range=24h")
	if !slices.Equal(data.Filters.Tools, []string{"unknown", "writer"}) {
		t.Errorf("tool options = %q", data.Filters.Tools)
	}
	if !slices.Equal(data.Filters.Models, []string{"sample", "unknown"}) {
		t.Errorf("model options = %q", data.Filters.Models)
	}
	for _, dim := range []struct {
		key    string
		items  []protocol.BreakdownItem
		series []protocol.DimensionSeries
		tokens [2]int64
	}{
		{"writer", data.ByTool, data.ToolTimeseries, [2]int64{64, 12}},
		{"sample", data.ByModel, data.ModelTimeseries, [2]int64{60, 16}},
	} {
		if len(dim.items) != 2 || len(dim.series) != 2 {
			t.Fatalf("%s: got %d groups and %d series, want 2 each", dim.key, len(dim.items), len(dim.series))
		}
		for i, key := range []string{dim.key, "unknown"} {
			item, series := dim.items[i], dim.series[i]
			want := dim.tokens[i]
			if item.Key != key || item.TotalTokens != want || item.PartialCost != (i == 0) || item.CostUnavailable {
				t.Errorf("group %s = %+v, want %d tokens, partial=%t", key, item, want, i == 0)
			}
			if series.Key != key || len(series.Points) != 1 || series.Points[0].TotalTokens != want {
				t.Errorf("series %s = %+v, want one bucket with %d tokens", key, series, want)
			}
		}
	}
	if !data.KPI.PartialCost || data.KPI.CostUnavailable || len(data.ByToolModel) != 3 {
		t.Fatalf("partial=%t unavailable=%t tool/model groups=%d", data.KPI.PartialCost, data.KPI.CostUnavailable, len(data.ByToolModel))
	}
	for _, want := range []protocol.ToolModelBreakdown{
		{Tool: "writer", Model: "sample", TotalTokens: 60, RecordCount: 3, PartialCost: true},
		{Tool: "writer", Model: "unknown", TotalTokens: 4, RecordCount: 1},
		{Tool: "unknown", Model: "unknown", TotalTokens: 12, RecordCount: 2},
	} {
		idx := slices.IndexFunc(data.ByToolModel, func(pair protocol.ToolModelBreakdown) bool {
			return pair.Tool == want.Tool && pair.Model == want.Model
		})
		if idx < 0 {
			t.Fatalf("missing tool/model pair for %s and %s", want.Tool, want.Model)
		}
		pair := data.ByToolModel[idx]
		if pair.TotalTokens != want.TotalTokens || pair.RecordCount != want.RecordCount || pair.PartialCost != want.PartialCost || pair.CostUnavailable {
			t.Errorf("tool/model group %+v, want %d tokens, %d records, partial=%t", pair, want.TotalTokens, want.RecordCount, want.PartialCost)
		}
	}

	for _, tc := range []struct {
		field, value    string
		tokens, records int64
	}{
		{"model", " SAMPLE ", 60, 3},
		{"model", "unknown", 16, 3},
		{"tool", " writer ", 64, 4},
		{"tool", "unknown", 12, 2},
	} {
		t.Run(tc.field+"="+strings.TrimSpace(tc.value), func(t *testing.T) {
			got := readGuestAnalytics(t, env, "?range=24h&"+tc.field+"="+url.QueryEscape(tc.value))
			if got.KPI.TotalTokens != tc.tokens || got.KPI.RecordCount != tc.records {
				t.Errorf("filtered tokens/records = %d/%d, want %d/%d", got.KPI.TotalTokens, got.KPI.RecordCount, tc.tokens, tc.records)
			}
		})
	}
}

func TestAnalyticsZeroTokenRankings(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Hour)
	insertAnalyticsUsage(t, env, at, "idle", "tool-idle", "model-idle", 0, 0.25)
	idle := readGuestAnalytics(t, env, "?range=24h")
	if idle.KPI.RecordCount != 1 || idle.KPI.TotalCostUSD != 0.25 || len(idle.ByModel)+len(idle.ToolTimeseries)+len(idle.ModelTimeseries) != 0 {
		t.Errorf("inactive usage: records=%d cost=%g models=%d tool/model series=%d/%d",
			idle.KPI.RecordCount, idle.KPI.TotalCostUSD, len(idle.ByModel), len(idle.ToolTimeseries), len(idle.ModelTimeseries))
	}
	if len(idle.ByTool) != 0 || len(idle.ByToolModel) != 0 {
		t.Errorf("inactive usage entered dashboard rankings: tools=%+v pairs=%+v", idle.ByTool, idle.ByToolModel)
	}
	insertAnalyticsUsage(t, env, at, "alias", "tool-1", "origin/MODEL-1-free", 0, 0.50)
	item := func(key string, tokens int64, cost float64, records int64) protocol.BreakdownItem {
		return protocol.BreakdownItem{Key: key, Label: key, InputTokens: tokens, TotalTokens: tokens, CostUSD: cost, RecordCount: records}
	}
	var wantTools, wantModels []protocol.BreakdownItem
	for n := 1; n <= maxTrendSeries+1; n++ {
		tool, model := fmt.Sprintf("tool-%d", n), fmt.Sprintf("model-%d", n)
		insertAnalyticsUsage(t, env, at, tool, tool, model, 10, 0.75)
		cost, records := 0.75, int64(1)
		if n == 1 {
			cost, records = 1.25, 2 // Include the zero-token alias after merging.
		}
		wantTools = append(wantTools, item(tool, 10, cost, records))
		wantModels = append(wantModels, item(model, 10, cost, records))
		if n != 1 && n != maxTrendSeries+1 {
			continue
		}
		// One active key must not be padded. At the split threshold, idle must not create Other.
		data := readGuestAnalytics(t, env, "?range=24h")
		if data.KPI.RecordCount != int64(n+2) || data.KPI.TotalTokens != int64(10*n) || data.KPI.TotalCostUSD != 0.25+0.50+float64(n)*0.75 {
			t.Errorf("%d active: records=%d tokens=%d cost=%g", n, data.KPI.RecordCount, data.KPI.TotalTokens, data.KPI.TotalCostUSD)
		}
		assertBreakdownSlicesEqual(t, "dashboard models", data.ByModel, wantModels)
		assertBreakdownSlicesEqual(t, "dashboard tools", data.ByTool, wantTools)
		if len(data.ByToolModel) != n {
			t.Fatalf("dashboard tool/model groups = %d, want %d", len(data.ByToolModel), n)
		}
		for i, pair := range data.ByToolModel {
			want := wantTools[i]
			if pair.Tool != want.Key || pair.Model != wantModels[i].Key || pair.TotalTokens != want.TotalTokens ||
				pair.CostUSD != want.CostUSD || pair.RecordCount != want.RecordCount {
				t.Errorf("dashboard tool/model group %d = %+v, want %+v", i, pair, want)
			}
		}
		for field, series := range map[string][]protocol.DimensionSeries{"tool": data.ToolTimeseries, "model": data.ModelTimeseries} {
			if len(series) != n {
				t.Errorf("%s series = %d, want %d", field, len(series), n)
			}
			for i, s := range series {
				if s.Key != fmt.Sprintf("%s-%d", field, i+1) || len(s.Points) != 1 || s.Points[0].TotalTokens != 10 {
					t.Errorf("%s series %d: %+v", field, i, s)
				}
			}
		}
	}

	// Tool 1 also uses models 2 and 3, which each have usage from another tool.
	insertAnalyticsUsage(t, env, at, "cross-2", "tool-1", "model-2", 7, 2.50)
	insertAnalyticsUsage(t, env, at, "cross-3", "tool-1", "model-3", 4, 1.50)
	rawModels, err := queryBreakdown(t.Context(), env.app, rawUsage, "model", "1=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rawModels) != maxTrendSeries+3 || len(mergeModelBreakdown(rawModels)) != maxTrendSeries+1 {
		t.Fatalf("expected two inactive raw rows and only active ranked models: %+v", rawModels)
	}
	export := readGuestAnalytics(t, env, "/export?format=json&range=24h")
	wantModelExport := []protocol.BreakdownItem{
		item("model-2", 17, 3.25, 2), item("model-3", 14, 2.25, 2),
		item("model-1", 10, 1.25, 2), item("model-4", 10, 0.75, 1),
		item("model-5", 10, 0.75, 1), item("model-6", 10, 0.75, 1),
		item("model-7", 10, 0.75, 1), item("model-idle", 0, 0.25, 1),
	}
	wantToolExport := []protocol.BreakdownItem{
		item("tool-1", 21, 5.25, 4), item("tool-2", 10, 0.75, 1),
		item("tool-3", 10, 0.75, 1), item("tool-4", 10, 0.75, 1),
		item("tool-5", 10, 0.75, 1), item("tool-6", 10, 0.75, 1),
		item("tool-7", 10, 0.75, 1), item("tool-idle", 0, 0.25, 1),
	}
	assertBreakdownSlicesEqual(t, "full model aggregation", aggregateModelBreakdown(rawModels, true), wantModelExport)
	assertBreakdownSlicesEqual(t, "model export", export.ByModel, wantModelExport)
	assertBreakdownSlicesEqual(t, "tool export", export.ByTool, wantToolExport)
	// Seven base records, two zero-token charges and two cross-model records.
	if kpi := export.KPI; kpi.TotalTokens != 81 || kpi.InputTokens != 81 || kpi.TotalCostUSD != 10 || kpi.RecordCount != 11 {
		t.Errorf("export KPI: tokens=%d input=%d cost=%g records=%d, want 81/81/10/11",
			kpi.TotalTokens, kpi.InputTokens, kpi.TotalCostUSD, kpi.RecordCount)
	}
}

func TestAnalyticsOtherSeriesBucket(t *testing.T) {
	env := newTestEnv(t)
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Hour)
	// A literal Other key in the top set shares a bucket with the two folded keys.
	insertAnalyticsUsage(t, env, at, "literal", otherSeriesKey, otherSeriesKey, 100, 1)
	for i := 1; i <= maxTrendSeries+1; i++ {
		key := fmt.Sprintf("source-%d", i)
		insertAnalyticsUsage(t, env, at, key, key, key, int64(i), 1)
	}
	// The second hour only contains a folded key. It must remain a separate point.
	insertAnalyticsUsage(t, env, at.Add(time.Hour), "later", "source-1", "source-1", 1, 1)
	scope := analyticsScope{app: env.app, where: "1=1", rhythm: true, now: at.Add(2 * time.Hour)}
	stats, err := scope.queryPeriod(t.Context(), analyticsWindow{from: at, to: scope.now, location: time.UTC, hourly: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	const hourLayout = "2006-01-02T15:04Z"
	first, second := at.Format(hourLayout), at.Add(time.Hour).Format(hourLayout)
	const firstTokens, secondTokens = 100 + 1 + 2 + 3 + 4 + 5 + 6 + 7, 1
	if len(stats.timeseries) != 2 || stats.timeseries[0].Timestamp != first || stats.timeseries[1].Timestamp != second ||
		stats.timeseries[0].TotalTokens != firstTokens || stats.timeseries[1].TotalTokens != secondTokens {
		t.Fatalf("hourly totals = %+v, want %s: %d and %s: %d", stats.timeseries, first, firstTokens, second, secondTokens)
	}
	for field, series := range map[string][]protocol.DimensionSeries{"tool": stats.toolTimeseries, "model": stats.modelTimeseries} {
		other := 0
		totals := make(map[string]int64)
		for _, s := range series {
			for _, point := range s.Points {
				totals[point.Timestamp] += point.TotalTokens
			}
			if s.Key == otherSeriesKey {
				other++
				if len(s.Points) != 2 || s.Points[0].Timestamp != first || s.Points[1].Timestamp != second ||
					s.Points[0].TotalTokens != 103 || s.Points[1].TotalTokens != 1 {
					t.Errorf("%s Other = %+v, want 100+2+1 then 1 in separate hours", field, s.Points)
				}
			} else if len(s.Points) != 1 || s.Points[0].Timestamp != first {
				t.Errorf("%s %s: expected only the first hour, got %+v", field, s.Key, s.Points)
			}
		}
		if other != 1 || len(totals) != 2 || totals[first] != firstTokens || totals[second] != secondTokens ||
			totals[first]+totals[second] != stats.kpi.TotalTokens {
			t.Errorf("%s: Other appeared %d times, hourly totals=%v, KPI=%d", field, other, totals, stats.kpi.TotalTokens)
		}
	}
}

func TestAnalyticsCacheSavingsEligibility(t *testing.T) {
	env := newTestEnv(t)
	const model, alias, extra = "sample-cache", "origin/sample-cache", "sample-extra"
	for _, name := range []string{model, extra} {
		if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
			Model: name, InputCostPerToken: 0.003, OutputCostPerToken: 0.004, CacheReadCostPerToken: 0.001,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// The archived alias has no historical cost, even though today's price would yield savings.
	if env.pricingSvc.CalculateCacheSavings(alias, 500) <= 0 {
		t.Fatal("expected a positive current quote for the archived alias")
	}
	at := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Hour)
	for _, row := range []struct {
		owner, tool, model string
		reads              int64
		cost               float64
	}{
		{"a", " one ", model, 100, 0.1},
		{"b", "one", extra, 50, 0.05},
		{"b", "two", model, 300, 0.3},
		{"a", "two", alias, 500, 0},
		{"c", "idle", alias, 200, 0},
	} {
		_, err := env.app.DB().NewQuery(`INSERT INTO usage_hourly_rollups
			(bucket_hour, device, owner, tool, model, cache_read_tokens, cost_usd, record_count)
			VALUES ({:hour}, 'device-a', {:owner}, {:tool}, {:model}, {:reads}, {:cost}, 1)`).
			Bind(dbx.Params{
				"hour": at.Format(rollupHourLayout), "owner": row.owner, "tool": row.tool,
				"model": row.model, "reads": row.reads, "cost": row.cost,
			}).Execute()
		if err != nil {
			t.Fatal(err)
		}
	}
	scope := analyticsScope{app: env.app, pricing: env.pricingSvc, where: "1=1", archived: true, rhythm: true, now: at.Add(time.Hour)}
	stats, err := scope.queryPeriod(t.Context(), analyticsWindow{from: at, to: scope.now, location: time.UTC}, true)
	if err != nil {
		t.Fatal(err)
	}
	equalUSD := func(got, want float64) bool { return math.Abs(got-want) <= 1e-9 }
	// Only 100 + 50 + 300 reads qualify. Each saves $0.003 - $0.001 against full input pricing.
	if !stats.kpi.PartialCost || stats.kpi.CostUnavailable || stats.kpi.CacheReadTokens != 1150 ||
		!equalUSD(stats.kpi.TotalCostUSD, 0.45) || !equalUSD(stats.kpi.CacheSavingsUSD, 0.90) {
		t.Fatalf("KPI: partial=%t unavailable=%t reads=%d cost=%g savings=%g", stats.kpi.PartialCost,
			stats.kpi.CostUnavailable, stats.kpi.CacheReadTokens, stats.kpi.TotalCostUSD, stats.kpi.CacheSavingsUSD)
	}
	if len(stats.byModel) != 3 || stats.byModel[0].Key != alias || !stats.byModel[0].CostUnavailable || stats.byModel[0].CacheSavingsUSD != 0 {
		t.Fatalf("expected unavailable alias with no savings: %+v", stats.byModel)
	}
	merged := mergeModelBreakdown(stats.byModel)
	if len(merged) != 2 || merged[0].Key != model || !merged[0].PartialCost || merged[0].CostUnavailable || merged[1].PartialCost || merged[1].CostUnavailable {
		t.Fatalf("expected only the merged aliases to be partially priced: %+v", merged)
	}
	type amounts struct{ cost, savings float64 }
	check := func(field string, items []protocol.BreakdownItem, want map[string]amounts) {
		t.Helper()
		var sum float64
		for _, item := range items {
			expected, ok := want[item.Key]
			if !ok || !equalUSD(item.CostUSD, expected.cost) || !equalUSD(item.CacheSavingsUSD, expected.savings) {
				t.Errorf("%s %s cost/savings = %g/%g, want %g/%g (expected group: %t)",
					field, item.Key, item.CostUSD, item.CacheSavingsUSD, expected.cost, expected.savings, ok)
			}
			delete(want, item.Key)
			sum += item.CacheSavingsUSD
		}
		if len(want) != 0 || !equalUSD(sum, stats.kpi.CacheSavingsUSD) {
			t.Errorf("%s missing=%v sum=%g, KPI=%g", field, want, sum, stats.kpi.CacheSavingsUSD)
		}
	}
	check("raw model", stats.byModel, map[string]amounts{model: {0.40, 0.80}, alias: {}, extra: {0.05, 0.10}})
	check("model", merged, map[string]amounts{model: {0.40, 0.80}, extra: {0.05, 0.10}})
	check("owner", stats.byOwner, map[string]amounts{"a": {0.10, 0.20}, "b": {0.35, 0.70}, "c": {}})
	check("tool", stats.byTool, map[string]amounts{"one": {0.15, 0.30}, "two": {0.30, 0.60}, "idle": {}})
	var pairs []protocol.BreakdownItem
	for _, pair := range stats.byToolModel {
		pairs = append(pairs, protocol.BreakdownItem{Key: pair.Tool + "/" + pair.Model, CostUSD: pair.CostUSD, CacheSavingsUSD: pair.CacheSavingsUSD})
	}
	check("tool/model", pairs, map[string]amounts{
		"one/sample-cache": {0.10, 0.20}, "one/sample-extra": {0.05, 0.10},
		"two/sample-cache": {0.30, 0.60}, "idle/sample-cache": {},
	})
}

func TestConsolidatedAnalyticsQueryEquivalence(t *testing.T) {
	env := newTestEnv(t)
	if err := env.pricingSvc.SeedDefaults(); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}

	adminUser, adminTok := env.createUser(t, "equiv-admin@example.com", "admin", "core", true)
	memberUser, memberTok := env.createUser(t, "equiv-member@example.com", "member", "core", true)

	createDevice := func(tok, name string) (string, string) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: name})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create device %s: %d %s", name, rec.Code, rec.Body.String())
		}
		var out protocol.CreateDeviceResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.DeviceID, out.DeviceToken
	}
	devA1, devA1Tok := createDevice(adminTok, "admin-dev-1")
	_, devA2Tok := createDevice(adminTok, "admin-dev-2")
	_, devM1Tok := createDevice(memberTok, "member-dev-1")
	_, _ = adminUser, memberUser

	now := time.Now().UTC().Truncate(time.Hour)
	oldBase := now.AddDate(0, 0, -45) // Will be pruned into usage_hourly_rollups.
	recentBase := now.Add(-26 * time.Hour)
	zeroCost := 0.0
	explicitCost := 0.25

	ingest := func(devTok string, records []protocol.UsageRecordDTO) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", devTok, protocol.IngestBatchRequest{Records: records})
		if rec.Code != http.StatusOK {
			t.Fatalf("ingest failed: %d %s", rec.Code, rec.Body.String())
		}
		var resp protocol.IngestBatchResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Accepted != len(records) {
			t.Fatalf("unexpected ingest resp: %+v err=%v", resp, err)
		}
	}

	// 8 distinct tools and 8+ distinct models (including canonical aliases + unpriced + reported zero cost)
	// across both archived (>30d) and retained (<30d) windows.
	ingest(devA1Tok, []protocol.UsageRecordDTO{
		{DedupKey: "eq-old-1", Tool: "tool-1", Model: "claude-sonnet-4", InputTokens: 5000, OutputTokens: 1000, CacheReadTokens: 2000, CacheWriteTokens: 500, RecordedAt: oldBase},
		{DedupKey: "eq-old-2", Tool: "tool-2", Model: "anthropic/claude-sonnet-4", InputTokens: 4000, OutputTokens: 800, CacheReadTokens: 1500, RecordedAt: oldBase.Add(2 * time.Hour)},
		{DedupKey: "eq-rec-1", Tool: "tool-1", Model: "claude-sonnet-4-20250514", InputTokens: 3000, OutputTokens: 700, CacheReadTokens: 1200, CostUSD: &explicitCost, RecordedAt: recentBase},
		{DedupKey: "eq-rec-2", Tool: "tool-3", Model: "gpt-4o", InputTokens: 2500, OutputTokens: 600, CacheReadTokens: 900, RecordedAt: recentBase.Add(1 * time.Hour)},
		{DedupKey: "eq-rec-3", Tool: "tool-4", Model: "gpt-4.1", InputTokens: 2000, OutputTokens: 500, CacheReadTokens: 400, RecordedAt: recentBase.Add(2 * time.Hour)},
		{DedupKey: "eq-rec-4", Tool: "tool-5", Model: "gemini-2.5-pro", InputTokens: 1800, OutputTokens: 400, CacheReadTokens: 300, RecordedAt: recentBase.Add(3 * time.Hour)},
		// Explicitly reported $0 cost.
		{DedupKey: "eq-rec-5", Tool: "tool-6", Model: "deepseek-chat", InputTokens: 1500, OutputTokens: 300, CostUSD: &zeroCost, RecordedAt: recentBase.Add(4 * time.Hour)},
		// Unpriced model with zero cost -> should trigger CostUnavailable=true.
		{DedupKey: "eq-rec-6", Tool: "tool-7", Model: "unpriced-custom-alpha", InputTokens: 1200, OutputTokens: 200, RecordedAt: recentBase.Add(5 * time.Hour)},
		// 8th tool & 8th model -> triggers __other__ bucketing in both toolTimeseries and modelTimeseries.
		{DedupKey: "eq-rec-7", Tool: "tool-8", Model: "unpriced-custom-beta", InputTokens: 900, OutputTokens: 100, RecordedAt: recentBase.Add(6 * time.Hour)},
	})
	ingest(devA2Tok, []protocol.UsageRecordDTO{
		{DedupKey: "eq-a2-1", Tool: "tool-1", Model: "claude-opus-4", InputTokens: 3500, OutputTokens: 900, CacheReadTokens: 2500, RecordedAt: recentBase.Add(2 * time.Hour)},
		{DedupKey: "eq-a2-2", Tool: "tool-2", Model: "o3", InputTokens: 2200, OutputTokens: 500, CacheReadTokens: 600, RecordedAt: recentBase.Add(3 * time.Hour)},
	})
	ingest(devM1Tok, []protocol.UsageRecordDTO{
		{DedupKey: "eq-m1-old", Tool: "tool-3", Model: "claude-sonnet-4", InputTokens: 2800, OutputTokens: 600, CacheReadTokens: 1000, RecordedAt: oldBase.Add(1 * time.Hour)},
		{DedupKey: "eq-m1-rec", Tool: "tool-4", Model: "gpt-4o-mini", InputTokens: 1600, OutputTokens: 400, CacheReadTokens: 500, RecordedAt: recentBase.Add(4 * time.Hour)},
	})

	// Force one retained priced record to cost_usd=0, cost_reported=0 to exercise zero-cost fallback estimation.
	if _, err := env.app.DB().NewQuery("UPDATE usage_records SET cost_usd = 0, cost_reported = 0 WHERE dedup_key = 'eq-a2-1'").Execute(); err != nil {
		t.Fatalf("force zero cost: %v", err)
	}
	// Prune records older than 30 days so we have a true hybrid archive + retained window.
	deleted, err := migrations.PruneExpiredUsageRecords(context.Background(), env.app, 30)
	if err != nil || deleted != 3 {
		t.Fatalf("PruneExpiredUsageRecords: deleted=%d err=%v, want 3", deleted, err)
	}

	ctx := context.Background()
	_, hasArchive, err := rollupCoverage(ctx, env.app)
	if err != nil || !hasArchive {
		t.Fatalf("expected hasArchive=true, got %v err=%v", hasArchive, err)
	}

	verifyWindow := func(name string, win analyticsWindow) {
		t.Helper()
		scope := analyticsScope{
			app:      env.app,
			pricing:  env.pricingSvc,
			where:    "1=1",
			params:   dbx.Params{},
			archived: hasArchive,
			rhythm:   true,
			now:      now.Add(time.Minute),
		}
		where, params := buildRangeWhere(scope.where, scope.params, win.from, win.to)
		archived, err := scope.hasArchiveIn(ctx, win)
		if err != nil {
			t.Fatalf("%s hasArchiveIn: %v", name, err)
		}
		scope.archived = archived
		bucketWin := win
		if bucketWin.from.IsZero() {
			earliest, err := queryEarliestRecordedAt(ctx, env.app, scope.usageSource(win, params), where, params)
			if err != nil {
				t.Fatalf("%s earliest: %v", name, err)
			}
			bucketWin.from = earliest.UTC().Truncate(time.Hour)
		}
		bucketExpr, wholeHours := bucketWin.bucketSQL()
		source := scope.periodSource(win, params, archived && wholeHours)

		// Compare queryMultiBreakdown vs individual legacy SQL queries.
		multi, err := queryMultiBreakdown(ctx, env.app, source, where, params, true)
		if err != nil {
			t.Fatalf("%s queryMultiBreakdown: %v", name, err)
		}
		wantModel, err := queryBreakdown(ctx, env.app, source, "model", where, params)
		if err != nil {
			t.Fatalf("%s queryBreakdown(model): %v", name, err)
		}
		wantTool, err := queryBreakdown(ctx, env.app, source, "tool", where, params)
		if err != nil {
			t.Fatalf("%s queryBreakdown(tool): %v", name, err)
		}
		wantOwner, err := queryBreakdown(ctx, env.app, source, "owner", where, params)
		if err != nil {
			t.Fatalf("%s queryBreakdown(owner): %v", name, err)
		}
		wantDevice, err := queryDeviceAgg(ctx, env.app, source, where, params)
		if err != nil {
			t.Fatalf("%s queryDeviceAgg: %v", name, err)
		}

		assertBreakdownSlicesEqual(t, name+"/byModel", multi.byModel, wantModel)
		assertBreakdownSlicesEqual(t, name+"/byTool", multi.byTool, wantTool)
		assertBreakdownSlicesEqual(t, name+"/byOwner", multi.byOwner, wantOwner)
		if len(multi.byDevice) != len(wantDevice) {
			t.Fatalf("%s byDevice len=%d want=%d", name, len(multi.byDevice), len(wantDevice))
		}
		for devID, wd := range wantDevice {
			gd, ok := multi.byDevice[devID]
			if !ok || gd.TotalTokens != wd.TotalTokens || math.Abs(gd.CostUSD-wd.CostUSD) > 1e-9 {
				t.Fatalf("%s byDevice[%s] mismatch: got=%+v want=%+v", name, devID, gd, wd)
			}
		}

		// Verify cache savings computed in Go matches SQL-grouped (tool, owner, model) cache_read_tokens.
		gotToolSav, gotOwnerSav, _ := computeCacheReadSavings(env.pricingSvc, multi.cacheReadRows)
		var expectedCacheRows []struct {
			Tool            string `db:"tool"`
			Owner           string `db:"owner"`
			Model           string `db:"model"`
			CacheReadTokens int64  `db:"cache_read_tokens"`
		}
		cacheQ := `SELECT
			CASE WHEN tool = '' THEN 'unknown' ELSE tool END AS tool,
			CASE WHEN owner = '' THEN 'unknown' ELSE owner END AS owner,
			CASE WHEN model = '' THEN 'unknown' ELSE model END AS model,
			COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens
			FROM ` + source + ` WHERE ` + where + ` AND cache_read_tokens > 0 GROUP BY tool, owner, model`
		if err := env.app.DB().NewQuery(cacheQ).Bind(params).All(&expectedCacheRows); err != nil {
			t.Fatalf("%s expected cache savings SQL: %v", name, err)
		}
		wantToolSav := map[string]float64{}
		wantOwnerSav := map[string]float64{}
		for _, r := range expectedCacheRows {
			s := env.pricingSvc.CalculateCacheSavings(r.Model, r.CacheReadTokens)
			if s > 0 {
				wantToolSav[r.Tool] += s
				wantOwnerSav[r.Owner] += s
			}
		}
		if len(gotToolSav) != len(wantToolSav) || len(gotOwnerSav) != len(wantOwnerSav) {
			t.Fatalf("%s cache savings map len mismatch: tool=%v vs %v, owner=%v vs %v", name, gotToolSav, wantToolSav, gotOwnerSav, wantOwnerSav)
		}
		for k, wv := range wantToolSav {
			if math.Abs(gotToolSav[k]-wv) > 1e-9 {
				t.Fatalf("%s toolSavings[%s]=%v want=%v", name, k, gotToolSav[k], wv)
			}
		}
		for k, wv := range wantOwnerSav {
			if math.Abs(gotOwnerSav[k]-wv) > 1e-9 {
				t.Fatalf("%s ownerSavings[%s]=%v want=%v", name, k, gotOwnerSav[k], wv)
			}
		}

		// Compare queryCombinedTimeseries vs individual queryTimeseries + queryDimensionTimeseries.
		toolKeys := make([]string, 0, len(multi.byTool))
		for _, item := range multi.byTool {
			toolKeys = append(toolKeys, item.Key)
		}
		topTools, hasOtherTool := selectTopSeriesKeys(toolKeys)
		mergedModels := mergeModelBreakdown(multi.byModel)
		modelKeys := make([]string, 0, len(mergedModels))
		for _, item := range mergedModels {
			modelKeys = append(modelKeys, item.Key)
		}
		topModels, hasOtherModel := selectTopSeriesKeys(modelKeys)

		gotTS, gotTSRows, gotToolTS, gotModelTS, err := queryCombinedTimeseries(
			ctx, env.app, source, where, params, bucketExpr,
			toolKeys, topTools, hasOtherTool,
			modelKeys, topModels, hasOtherModel,
		)
		if err != nil {
			t.Fatalf("%s queryCombinedTimeseries: %v", name, err)
		}
		wantTS, wantTSRows, err := queryTimeseries(ctx, env.app, source, where, params, bucketExpr)
		if err != nil {
			t.Fatalf("%s queryTimeseries: %v", name, err)
		}
		populateTimeseriesCostBreakdown(gotTS, gotTSRows, nil, env.pricingSvc, archived)
		populateTimeseriesCostBreakdown(wantTS, wantTSRows, nil, env.pricingSvc, archived)
		wantToolTS, err := queryDimensionTimeseries(ctx, env.app, source, "tool", where, params, bucketExpr, toolKeys, topTools, hasOtherTool, false)
		if err != nil {
			t.Fatalf("%s queryDimensionTimeseries(tool): %v", name, err)
		}
		wantModelTS, err := queryDimensionTimeseries(ctx, env.app, source, "model", where, params, bucketExpr, modelKeys, topModels, hasOtherModel, true)
		if err != nil {
			t.Fatalf("%s queryDimensionTimeseries(model): %v", name, err)
		}
		if len(gotTS) != len(wantTS) {
			t.Fatalf("%s timeseries len=%d want=%d", name, len(gotTS), len(wantTS))
		}
		for i := range gotTS {
			if gotTS[i].Timestamp != wantTS[i].Timestamp ||
				gotTS[i].InputTokens != wantTS[i].InputTokens ||
				gotTS[i].OutputTokens != wantTS[i].OutputTokens ||
				gotTS[i].CacheReadTokens != wantTS[i].CacheReadTokens ||
				gotTS[i].CacheWriteTokens != wantTS[i].CacheWriteTokens ||
				gotTS[i].TotalTokens != wantTS[i].TotalTokens ||
				math.Abs(gotTS[i].CostUSD-wantTS[i].CostUSD) > 1e-9 ||
				math.Abs(gotTS[i].InputCostUSD-wantTS[i].InputCostUSD) > 1e-9 ||
				math.Abs(gotTS[i].OutputCostUSD-wantTS[i].OutputCostUSD) > 1e-9 ||
				math.Abs(gotTS[i].CacheReadCostUSD-wantTS[i].CacheReadCostUSD) > 1e-9 ||
				math.Abs(gotTS[i].CacheWriteCostUSD-wantTS[i].CacheWriteCostUSD) > 1e-9 {
				t.Fatalf("%s timeseries[%d] mismatch:\n got=%+v\nwant=%+v", name, i, gotTS[i], wantTS[i])
			}
		}
		assertDimensionSeriesEqual(t, name+"/toolTimeseries", gotToolTS, wantToolTS)
		assertDimensionSeriesEqual(t, name+"/modelTimeseries", gotModelTS, wantModelTS)

		// Also run full queryPeriod and verify zero-cost fallback, __other__ presence, and cache savings.
		stats, err := scope.queryPeriod(ctx, win, true)
		if err != nil {
			t.Fatalf("%s queryPeriod: %v", name, err)
		}
		if !stats.hasOtherTool || !stats.hasOtherModel {
			t.Fatalf("%s expected __other__ bucketing for >7 tools and models, got hasOtherTool=%v hasOtherModel=%v", name, stats.hasOtherTool, stats.hasOtherModel)
		}
		if stats.kpi.CacheSavingsUSD <= 0 {
			t.Fatalf("%s expected positive KPI CacheSavingsUSD, got %v", name, stats.kpi.CacheSavingsUSD)
		}
		var tsInCost, tsOutCost, tsCRCost, tsCWCost float64
		for _, pt := range stats.timeseries {
			tsInCost += pt.InputCostUSD
			tsOutCost += pt.OutputCostUSD
			tsCRCost += pt.CacheReadCostUSD
			tsCWCost += pt.CacheWriteCostUSD
		}
		var tmInCost, tmOutCost, tmCRCost, tmCWCost float64
		for _, tm := range stats.byToolModel {
			tmInCost += tm.InputCostUSD
			tmOutCost += tm.OutputCostUSD
			tmCRCost += tm.CacheReadCostUSD
			tmCWCost += tm.CacheWriteCostUSD
		}
		if stats.kpi.InputCostUSD+stats.kpi.OutputCostUSD+stats.kpi.CacheReadCostUSD+stats.kpi.CacheWriteCostUSD <= 0 {
			t.Fatalf("%s expected positive KPI per-category cost breakdown, got %+v", name, stats.kpi)
		}
		if math.Abs(stats.kpi.InputCostUSD-tsInCost) > 1e-9 ||
			math.Abs(stats.kpi.OutputCostUSD-tsOutCost) > 1e-9 ||
			math.Abs(stats.kpi.CacheReadCostUSD-tsCRCost) > 1e-9 ||
			math.Abs(stats.kpi.CacheWriteCostUSD-tsCWCost) > 1e-9 {
			t.Fatalf("%s KPI cost breakdown != timeseries sum: kpi=(%v,%v,%v,%v) ts=(%v,%v,%v,%v)",
				name, stats.kpi.InputCostUSD, stats.kpi.OutputCostUSD, stats.kpi.CacheReadCostUSD, stats.kpi.CacheWriteCostUSD,
				tsInCost, tsOutCost, tsCRCost, tsCWCost)
		}
		if math.Abs(stats.kpi.InputCostUSD-tmInCost) > 1e-9 ||
			math.Abs(stats.kpi.OutputCostUSD-tmOutCost) > 1e-9 ||
			math.Abs(stats.kpi.CacheReadCostUSD-tmCRCost) > 1e-9 ||
			math.Abs(stats.kpi.CacheWriteCostUSD-tmCWCost) > 1e-9 {
			t.Fatalf("%s KPI cost breakdown != byToolModel sum: kpi=(%v,%v,%v,%v) tm=(%v,%v,%v,%v)",
				name, stats.kpi.InputCostUSD, stats.kpi.OutputCostUSD, stats.kpi.CacheReadCostUSD, stats.kpi.CacheWriteCostUSD,
				tmInCost, tmOutCost, tmCRCost, tmCWCost)
		}
		// Verify zero-cost fallback estimated claude-opus-4 (which had cost_usd=0 forced) and marked unpriced-custom-alpha CostUnavailable.
		foundOpus := false
		foundUnpriced := false
		for _, m := range stats.byModel {
			if m.Key == "claude-opus-4" {
				foundOpus = true
				if m.CostUSD <= 0 || m.CostUnavailable {
					t.Fatalf("%s expected zero-cost fallback cost > 0 for claude-opus-4, got %+v", name, m)
				}
			}
			if m.Key == "unpriced-custom-alpha" {
				foundUnpriced = true
				if m.CostUSD != 0 || !m.CostUnavailable {
					t.Fatalf("%s expected CostUnavailable=true for unpriced-custom-alpha, got %+v", name, m)
				}
			}
		}
		if !foundOpus || !foundUnpriced {
			t.Fatalf("%s missing expected models in byModel: opus=%v unpriced=%v", name, foundOpus, foundUnpriced)
		}
		if stats.byDevice[devA1].TotalTokens <= 0 {
			t.Fatalf("%s expected positive tokens for devA1", name)
		}
	}

	verifyWindow("recent-raw-window", analyticsWindow{
		from:     now.Add(-7 * 24 * time.Hour),
		to:       now.Add(time.Minute),
		location: time.UTC,
	})
	verifyWindow("archive-hybrid-window", analyticsWindow{
		from:     time.Time{},
		to:       now.Add(time.Minute),
		location: time.UTC,
	})
}

func TestAnalyticsFilterOptionsCacheAndInvalidation(t *testing.T) {
	env := newTestEnv(t)

	aliceUser, aliceTok := env.createUser(t, "cache-alice@example.com", "member", "alpha", false)
	_, bobTok := env.createUser(t, "cache-bob@example.com", "member", "beta", false)

	createDev := func(tok, name string) (string, string) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: name})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create device %s: %d %s", name, rec.Code, rec.Body.String())
		}
		var out protocol.CreateDeviceResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.DeviceID, out.DeviceToken
	}
	aliceDevID, aliceDevTok := createDev(aliceTok, "alice-box")
	_, bobDevTok := createDev(bobTok, "bob-box")

	now := time.Now().UTC().Add(-10 * time.Minute)
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", aliceDevTok, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "cache-a1", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 100, OutputTokens: 50, RecordedAt: now},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("alice ingest: %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", bobDevTok, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "cache-b1", Tool: "codex", Model: "gpt-4o", InputTokens: 100, OutputTokens: 50, RecordedAt: now},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("bob ingest: %d %s", rec.Code, rec.Body.String())
	}

	getFilters := func(tok string) protocol.FilterOptions {
		rec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC", tok, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("analytics: %d %s", rec.Code, rec.Body.String())
		}
		var resp protocol.AnalyticsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp.Filters
	}

	// 1. Prime caches for alice and bob; verify owner visibility isolation.
	aliceF := getFilters(aliceTok)
	bobF := getFilters(bobTok)
	if !slices.Equal(aliceF.Tools, []string{"claude-code"}) || !slices.Equal(aliceF.Models, []string{"claude-sonnet-4"}) {
		t.Fatalf("unexpected initial alice filters: %+v", aliceF)
	}
	if !slices.Equal(bobF.Tools, []string{"codex"}) || !slices.Equal(bobF.Models, []string{"gpt-4o"}) {
		t.Fatalf("unexpected initial bob filters: %+v", bobF)
	}

	// 2. Insert a row directly into SQLite (bypassing /ingest) and verify cache hit returns stale cached options.
	urCol, err := env.app.FindCollectionByNameOrId("usage_records")
	if err != nil {
		t.Fatal(err)
	}
	directRec := core.NewRecord(urCol)
	directRec.Set("dedup_key", "cache-direct-sql")
	directRec.Set("device", aliceDevID)
	directRec.Set("owner", aliceUser.Id)
	directRec.Set("tool", "direct-sql-tool")
	directRec.Set("model", "direct-sql-model")
	directRec.Set("input_tokens", 10)
	directRec.Set("recorded_at", now)
	if err := env.app.Save(directRec); err != nil {
		t.Fatal(err)
	}
	aliceCached := getFilters(aliceTok)
	if !slices.Equal(aliceCached.Tools, []string{"claude-code"}) {
		t.Fatalf("expected cache hit returning [claude-code], got %v", aliceCached.Tools)
	}

	// 3. Duplicate-only /ingest (accepted == 0) must NOT invalidate the cache.
	dupRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", aliceDevTok, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "cache-a1", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 100, OutputTokens: 50, RecordedAt: now},
		},
	})
	if dupRec.Code != http.StatusOK {
		t.Fatalf("dup ingest: %d %s", dupRec.Code, dupRec.Body.String())
	}
	aliceStillCached := getFilters(aliceTok)
	if !slices.Equal(aliceStillCached.Tools, []string{"claude-code"}) {
		t.Fatalf("duplicate-only ingest should not invalidate filter cache, got %v", aliceStillCached.Tools)
	}

	// 4. New accepted /ingest (accepted > 0) MUST invalidate the cache immediately.
	newRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", aliceDevTok, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "cache-a2", Tool: "cursor", Model: "gpt-4o", InputTokens: 50, OutputTokens: 25, RecordedAt: now},
		},
	})
	if newRec.Code != http.StatusOK {
		t.Fatalf("new ingest: %d %s", newRec.Code, newRec.Body.String())
	}
	aliceRefreshed := getFilters(aliceTok)
	if !slices.Equal(aliceRefreshed.Tools, []string{"claude-code", "cursor", "direct-sql-tool"}) {
		t.Fatalf("expected invalidated filter cache to return refreshed tools, got %v", aliceRefreshed.Tools)
	}

	// 5. DELETE /devices/{id} MUST invalidate the cache immediately.
	delRec := env.doJSON(t, http.MethodDelete, "/api/tokenpulse/devices/"+aliceDevID, aliceTok, nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("delete device: %d %s", delRec.Code, delRec.Body.String())
	}
	aliceAfterDel := getFilters(aliceTok)
	if len(aliceAfterDel.Tools) != 0 || len(aliceAfterDel.Models) != 0 {
		t.Fatalf("expected empty filters after device deletion, got tools=%v models=%v", aliceAfterDel.Tools, aliceAfterDel.Models)
	}

	// 6. Verify singleflight coalescing and generation guard on analyticsFilterCache directly.
	c := newAnalyticsFilterCache(time.Minute, 2)
	key1 := analyticsFilterCacheKey{appScope: profileCacheAppScope(env.app), visibilityOwnersKey: "u1", hasArchive: false}
	started1 := make(chan struct{})
	release1 := make(chan struct{})
	var calls int
	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		got, err := c.getOrLoad(context.Background(), key1, func(context.Context) (analyticsFilterOptions, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			close(started1)
			<-release1
			return analyticsFilterOptions{tools: []string{"coalesced-tool"}}, nil
		})
		if err != nil || !slices.Equal(got.tools, []string{"coalesced-tool"}) {
			t.Errorf("caller 1 unexpected result: got=%+v err=%v", got, err)
		}
	}()
	<-started1
	// Second concurrent caller joins the in-flight call (or cached entry once released) without invoking loader again.
	wg.Add(1)
	go func() {
		defer wg.Done()
		got, err := c.getOrLoad(context.Background(), key1, func(context.Context) (analyticsFilterOptions, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return analyticsFilterOptions{tools: []string{"duplicate-loader"}}, nil
		})
		if err != nil || !slices.Equal(got.tools, []string{"coalesced-tool"}) {
			t.Errorf("caller 2 unexpected result: got=%+v err=%v", got, err)
		}
	}()
	close(release1)
	wg.Wait()
	if calls != 1 {
		t.Fatalf("expected singleflight loader to run once, ran %d times", calls)
	}

	// Generation guard: invalidation while a load is in flight must prevent stale data from being stored.
	key2 := analyticsFilterCacheKey{appScope: profileCacheAppScope(env.app), visibilityOwnersKey: "u2", hasArchive: false}
	started2 := make(chan struct{})
	release2 := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := c.getOrLoad(context.Background(), key2, func(context.Context) (analyticsFilterOptions, error) {
			close(started2)
			<-release2
			return analyticsFilterOptions{tools: []string{"stale-tool"}}, nil
		})
		if err != nil {
			t.Errorf("generation-guard getOrLoad error: %v", err)
		}
	}()
	<-started2
	c.invalidateApp(env.app)
	close(release2)
	wg.Wait()
	c.mu.Lock()
	_, cached := c.entries[key2]
	c.mu.Unlock()
	if cached {
		t.Fatalf("generation guard failed: stale in-flight load was stored after invalidation")
	}
}

func TestAnalyticsWeakETagAndConditional304(t *testing.T) {
	env := newTestEnv(t)
	_, aliceTok := env.createUser(t, "etag-alice@example.com", "member", "", false)

	createRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: "etag-dev"})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create device: %d %s", createRec.Code, createRec.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(createRec.Body.Bytes(), &dev)

	now := time.Now().UTC().Add(-15 * time.Minute)
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "etag-1", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 500, OutputTokens: 200, CacheReadTokens: 12345, RecordedAt: now},
			{DedupKey: "etag-1b", Tool: "codex", Model: "gpt-4o", InputTokens: 300, OutputTokens: 100, CacheReadTokens: 54321, RecordedAt: now.Add(time.Second)},
			{DedupKey: "etag-1c", Tool: "cursor", Model: "claude-opus-4", InputTokens: 400, OutputTokens: 150, CacheReadTokens: 67890, RecordedAt: now.Add(2 * time.Second)},
			{DedupKey: "etag-1d", Tool: "gemini-cli", Model: "gemini-2.5-pro", InputTokens: 250, OutputTokens: 100, CacheReadTokens: 98765, RecordedAt: now.Add(3 * time.Second)},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("ingest: %d %s", rec.Code, rec.Body.String())
	}

	doAnalytics := func(path, ifNoneMatch string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+aliceTok)
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		return rec
	}

	isWeak16HexETag := func(tag string) bool {
		if len(tag) != 20 || !strings.HasPrefix(tag, `W/"`) || !strings.HasSuffix(tag, `"`) {
			return false
		}
		for _, ch := range tag[3:19] {
			if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
				return false
			}
		}
		return true
	}

	// 1. Initial GET returns 200 with Cache-Control: no-store, Vary: Authorization, and weak 16-hex ETag.
	r1 := doAnalytics("/api/tokenpulse/analytics?range=30d&tz=UTC", "")
	if r1.Code != http.StatusOK {
		t.Fatalf("initial analytics status=%d body=%s", r1.Code, r1.Body.String())
	}
	var initial protocol.AnalyticsResponse
	if err := json.Unmarshal(r1.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode initial analytics: %v", err)
	}
	if got := r1.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected Cache-Control=no-store, got %q", got)
	}
	if got := r1.Header().Get("Vary"); !strings.Contains(got, "Authorization") {
		t.Fatalf("expected Vary to contain Authorization, got %q", got)
	}
	etag1 := r1.Header().Get("ETag")
	if !isWeak16HexETag(etag1) {
		t.Fatalf("expected weak 16-hex ETag W/\"<16-hex>\", got %q", etag1)
	}

	// Sleep briefly so wall-clock milliseconds advance (simulating rolling-window poll).
	time.Sleep(5 * time.Millisecond)

	// 2. Repeated conditional GETs with matching weak ETag -> deterministic 304 Not Modified every time
	// (guards against map-iteration float64 ULP drift in cache savings / cost sums).
	for attempt := 0; attempt < 15; attempt++ {
		r2 := doAnalytics("/api/tokenpulse/analytics?range=30d&tz=UTC", etag1)
		if r2.Code != http.StatusNotModified {
			t.Fatalf("attempt %d: expected 304 Not Modified on matching ETag %q, got %d (ETag=%q)", attempt, etag1, r2.Code, r2.Header().Get("ETag"))
		}
		if r2.Body.Len() != 0 {
			t.Fatalf("attempt %d: expected empty body on 304, got %d bytes", attempt, r2.Body.Len())
		}
		if r2.Header().Get("ETag") != etag1 || r2.Header().Get("Cache-Control") != "no-store" || !strings.Contains(r2.Header().Get("Vary"), "Authorization") {
			t.Fatalf("attempt %d: unexpected 304 headers: ETag=%q Cache-Control=%q Vary=%q", attempt, r2.Header().Get("ETag"), r2.Header().Get("Cache-Control"), r2.Header().Get("Vary"))
		}
	}

	// 3. RFC 9110 weak comparison: strong form of same opaque tag, comma-separated list, and wildcard '*'.
	strongTag := strings.TrimPrefix(etag1, "W/")
	for _, hdr := range []string{
		strongTag,
		`W/"0000000000000000", ` + etag1 + `, "ffffffffffffffff"`,
		`*`,
	} {
		rec := doAnalytics("/api/tokenpulse/analytics?range=30d&tz=UTC", hdr)
		if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
			t.Fatalf("If-None-Match=%q: expected 304 empty body, got status=%d len=%d", hdr, rec.Code, rec.Body.Len())
		}
	}

	// 4. Non-matching and malformed lowercase 'w/' tags must return 200 OK.
	for _, hdr := range []string{
		`W/"0000000000000000"`,
		`w/` + strongTag,
	} {
		rec := doAnalytics("/api/tokenpulse/analytics?range=30d&tz=UTC", hdr)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("If-None-Match=%q: expected 200 with body, got status=%d len=%d", hdr, rec.Code, rec.Body.Len())
		}
	}

	// 5. Rolling partial range (range=today, where burn_rate_tokens_per_hour & period.to tick) also returns 304.
	today1 := doAnalytics("/api/tokenpulse/analytics?range=today&tz=UTC", "")
	if today1.Code != http.StatusOK {
		t.Fatalf("today initial: %d", today1.Code)
	}
	todayETag := today1.Header().Get("ETag")
	time.Sleep(5 * time.Millisecond)
	today2 := doAnalytics("/api/tokenpulse/analytics?range=today&tz=UTC", todayETag)
	if today2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for rolling range=today, got %d", today2.Code)
	}

	// 6. After new data is ingested, old ETag returns 200 OK with a new ETag and updated totals.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "etag-2", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 300, OutputTokens: 100, RecordedAt: now.Add(time.Minute)},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("second ingest: %d %s", rec.Code, rec.Body.String())
	}
	r3 := doAnalytics("/api/tokenpulse/analytics?range=30d&tz=UTC", etag1)
	if r3.Code != http.StatusOK {
		t.Fatalf("expected 200 after new ingest, got %d", r3.Code)
	}
	etag2 := r3.Header().Get("ETag")
	if !isWeak16HexETag(etag2) || etag2 == etag1 {
		t.Fatalf("expected new distinct ETag after ingest: old=%q new=%q", etag1, etag2)
	}
	var updated protocol.AnalyticsResponse
	if err := json.Unmarshal(r3.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated analytics: %v", err)
	}
	if updated.KPI.TotalTokens != initial.KPI.TotalTokens+400 {
		t.Fatalf("expected updated TotalTokens=%d, got %d", initial.KPI.TotalTokens+400, updated.KPI.TotalTokens)
	}
}

func TestProjectAliasesSyncAndExport(t *testing.T) {
	env := newTestEnv(t)

	alice, aliceTok := env.createUser(t, "alias-alice@example.com", "member", "core", true)
	_, bobTok := env.createUser(t, "alias-bob@example.com", "member", "core", true)

	// Allow self-view on users collection to verify Hidden: true on PocketBase generic records API.
	usersCol, err := env.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	selfRule := "id = @request.auth.id"
	usersCol.ViewRule = &selfRule
	if err := env.app.Save(usersCol); err != nil {
		t.Fatal(err)
	}

	const (
		hash1 = "1111111111111111"
		hash2 = "2222222222222222"
		hash3 = "3333333333333333"
		hash4 = "4444444444444444"
		hash5 = "5555555555555555"
	)

	getProfile := func(tok string) protocol.UserProfileDTO {
		t.Helper()
		rec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/me", tok, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /me: %d %s", rec.Code, rec.Body.String())
		}
		var out protocol.UserProfileDTO
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. Initial GET /me has no project_aliases.
	if initProf := getProfile(aliceTok); len(initProf.ProjectAliases) != 0 {
		t.Fatalf("expected empty initial project_aliases, got %+v", initProf.ProjectAliases)
	}

	// 2. PATCH /me sets & trims aliases.
	patch1 := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", aliceTok, protocol.UpdateProfileRequest{
		ProjectAliases: map[string]string{
			hash1: "  tokenpulse  ",
			hash2: "monorepo",
		},
	})
	if patch1.Code != http.StatusOK {
		t.Fatalf("PATCH /me #1: %d %s", patch1.Code, patch1.Body.String())
	}
	var prof1 protocol.UserProfileDTO
	_ = json.Unmarshal(patch1.Body.Bytes(), &prof1)
	if len(prof1.ProjectAliases) != 2 || prof1.ProjectAliases[hash1] != "tokenpulse" || prof1.ProjectAliases[hash2] != "monorepo" {
		t.Fatalf("unexpected aliases after patch #1: %+v", prof1.ProjectAliases)
	}

	// 3. Incremental merge + delete via "" + name-only patch preserves aliases.
	patch2 := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", aliceTok, protocol.UpdateProfileRequest{
		ProjectAliases: map[string]string{
			hash1: "",
			hash3: "monorepo",
			hash4: "=SUM(A1)",
		},
	})
	if patch2.Code != http.StatusOK {
		t.Fatalf("PATCH /me #2: %d %s", patch2.Code, patch2.Body.String())
	}
	newName := "Alice Dev"
	patch3 := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", aliceTok, protocol.UpdateProfileRequest{
		Name: &newName,
	})
	if patch3.Code != http.StatusOK {
		t.Fatalf("PATCH /me #3: %d %s", patch3.Code, patch3.Body.String())
	}
	profAfter := getProfile(aliceTok)
	if profAfter.Name != "Alice Dev" || len(profAfter.ProjectAliases) != 3 ||
		profAfter.ProjectAliases[hash1] != "" ||
		profAfter.ProjectAliases[hash2] != "monorepo" ||
		profAfter.ProjectAliases[hash3] != "monorepo" ||
		profAfter.ProjectAliases[hash4] != "=SUM(A1)" {
		t.Fatalf("unexpected profile after merge/delete/name patch: %+v", profAfter)
	}

	// 4. Validation errors return 400 and leave stored aliases intact.
	tooManyShared := make(map[string]string, protocol.MaxProjectsPerAlias+1)
	for i := 0; i < protocol.MaxProjectsPerAlias+1; i++ {
		tooManyShared[strings.Repeat("a", 12)+strconv.FormatInt(int64(1000+i), 10)] = "crowded"
	}
	tooManyTotal := make(map[string]string, protocol.MaxProjectAliases+1)
	for i := 0; i < protocol.MaxProjectAliases+1; i++ {
		tooManyTotal[strings.Repeat("b", 12)+strconv.FormatInt(int64(1000+i), 10)] = "p-" + strconv.Itoa(i)
	}
	for name, badPatch := range map[string]map[string]string{
		"bad hash":          {"not-a-valid-hash": "app"},
		"bad hash delete":   {"UPPERCASE0123456": ""},
		"control newline":   {hash2: "line1\nline2"},
		"control del":       {hash2: "bad\x7fname"},
		"too long runes":    {hash2: strings.Repeat("项", protocol.MaxProjectAliasLen+1)},
		"too many per name": tooManyShared,
		"too many total":    tooManyTotal,
	} {
		rec := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", aliceTok, protocol.UpdateProfileRequest{
			ProjectAliases: badPatch,
		})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("case %q: expected 400, got %d body=%s", name, rec.Code, rec.Body.String())
		}
	}
	if checkProf := getProfile(aliceTok); len(checkProf.ProjectAliases) != 3 {
		t.Fatalf("failed patches mutated stored aliases: %+v", checkProf.ProjectAliases)
	}

	// 5. PocketBase generic users record API MUST NOT expose hidden project_aliases field.
	pbRec := env.doJSON(t, http.MethodGet, "/api/collections/users/records/"+alice.Id, aliceTok, nil)
	if pbRec.Code != http.StatusOK {
		t.Fatalf("GET users record: %d %s", pbRec.Code, pbRec.Body.String())
	}
	if strings.Contains(pbRec.Body.String(), "project_aliases") || strings.Contains(pbRec.Body.String(), "monorepo") {
		t.Fatalf("PocketBase generic users API leaked hidden project_aliases: %s", pbRec.Body.String())
	}

	// 6. Cross-user isolation: Bob (same team_group + share_team_view=true) does not see Alice's aliases.
	if bobProf := getProfile(bobTok); len(bobProf.ProjectAliases) != 0 {
		t.Fatalf("bob should not see alice's project_aliases: %+v", bobProf.ProjectAliases)
	}

	// 7. Ingest usage with aliased (shared & formula), unaliased, and unknown project hashes, then check JSON & CSV export.
	devRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: "alias-dev"})
	if devRec.Code != http.StatusCreated {
		t.Fatalf("create device: %d %s", devRec.Code, devRec.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(devRec.Body.Bytes(), &dev)

	now := time.Now().UTC().Add(-10 * time.Minute)
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "pa-1", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 500, ProjectHash: hash2, RecordedAt: now},
			{DedupKey: "pa-2", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 400, ProjectHash: hash3, RecordedAt: now.Add(time.Second)},
			{DedupKey: "pa-3", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 300, ProjectHash: hash4, RecordedAt: now.Add(2 * time.Second)},
			{DedupKey: "pa-4", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 200, ProjectHash: hash5, RecordedAt: now.Add(3 * time.Second)},
			{DedupKey: "pa-5", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 100, ProjectHash: "", RecordedAt: now.Add(4 * time.Second)},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("ingest: %d %s", rec.Code, rec.Body.String())
	}

	// Alice JSON export: ByProject keeps 16-hex Key and populates readable alias in Label.
	jsonRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=json&range=30d&tz=UTC", aliceTok, nil)
	if jsonRec.Code != http.StatusOK {
		t.Fatalf("alice JSON export: %d %s", jsonRec.Code, jsonRec.Body.String())
	}
	var exported protocol.AnalyticsResponse
	if err := json.Unmarshal(jsonRec.Body.Bytes(), &exported); err != nil {
		t.Fatal(err)
	}
	labelByKey := make(map[string]string, len(exported.ByProject))
	for _, p := range exported.ByProject {
		labelByKey[p.Key] = p.Label
	}
	if labelByKey[hash2] != "monorepo" || labelByKey[hash3] != "monorepo" || labelByKey[hash4] != "=SUM(A1)" ||
		labelByKey[hash5] != "proj:"+hash5[:8] || labelByKey["unknown"] != "unknown" {
		t.Fatalf("unexpected JSON export ByProject labels: %+v", labelByKey)
	}

	// Alice CSV export: project section between tool and device, disambiguated shared alias, sanitized formula cell.
	csvRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=30d&tz=UTC", aliceTok, nil)
	if csvRec.Code != http.StatusOK {
		t.Fatalf("alice CSV export: %d %s", csvRec.Code, csvRec.Body.String())
	}
	csvText := strings.TrimPrefix(csvRec.Body.String(), "\xef\xbb\xbf")
	csvRows, err := csv.NewReader(strings.NewReader(csvText)).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	toolIdx, firstProjIdx, lastProjIdx, devIdx := -1, -1, -1, -1
	projKeys := make([]string, 0)
	for i, row := range csvRows {
		if len(row) < 2 {
			continue
		}
		switch row[0] {
		case "tool":
			toolIdx = i
		case "project":
			if firstProjIdx == -1 {
				firstProjIdx = i
			}
			lastProjIdx = i
			projKeys = append(projKeys, row[1])
		case "device":
			if devIdx == -1 {
				devIdx = i
			}
		}
	}
	if toolIdx < 0 || firstProjIdx <= toolIdx || devIdx <= lastProjIdx {
		t.Fatalf("expected project rows between tool and device sections: tool=%d proj=[%d..%d] device=%d", toolIdx, firstProjIdx, lastProjIdx, devIdx)
	}
	wantProjKeys := []string{
		"monorepo (" + hash2[:8] + ")",
		"monorepo (" + hash3[:8] + ")",
		"'=SUM(A1)",
		"proj:" + hash5[:8],
		"unknown",
	}
	if !slices.Equal(projKeys, wantProjKeys) {
		t.Fatalf("CSV project keys = %v, want %v", projKeys, wantProjKeys)
	}

	// Bob (teammate with shared team view) export MUST NOT contain Alice's private aliases.
	bobCSV := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=30d&tz=UTC", bobTok, nil)
	if bobCSV.Code != http.StatusOK {
		t.Fatalf("bob CSV export: %d %s", bobCSV.Code, bobCSV.Body.String())
	}
	if strings.Contains(bobCSV.Body.String(), "monorepo") || strings.Contains(bobCSV.Body.String(), "SUM(A1)") {
		t.Fatalf("bob CSV export leaked alice's project aliases: %s", bobCSV.Body.String())
	}

	// Guest mode: MUST NOT receive any project rows or aliases, and /me remains 401.
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/me", "", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("guest GET /me expected 401, got %d", r.Code)
	}
	if r := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", "", protocol.UpdateProfileRequest{ProjectAliases: map[string]string{hash1: "x"}}); r.Code != http.StatusUnauthorized {
		t.Fatalf("guest PATCH /me expected 401, got %d", r.Code)
	}
	guestCSV := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=30d&tz=UTC", "", nil)
	if guestCSV.Code != http.StatusOK {
		t.Fatalf("guest CSV export: %d %s", guestCSV.Code, guestCSV.Body.String())
	}
	if strings.Contains(guestCSV.Body.String(), "\nproject,") || strings.Contains(guestCSV.Body.String(), "monorepo") || strings.Contains(guestCSV.Body.String(), "SUM(A1)") {
		t.Fatalf("guest CSV export leaked project section or aliases: %s", guestCSV.Body.String())
	}
	guestJSON := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=json&range=30d&tz=UTC", "", nil)
	if guestJSON.Code != http.StatusOK {
		t.Fatalf("guest JSON export: %d %s", guestJSON.Code, guestJSON.Body.String())
	}
	var guestOut protocol.AnalyticsResponse
	if err := json.Unmarshal(guestJSON.Body.Bytes(), &guestOut); err != nil {
		t.Fatal(err)
	}
	if len(guestOut.ByProject) != 0 || strings.Contains(guestJSON.Body.String(), "monorepo") {
		t.Fatalf("guest JSON export leaked projects/aliases: %s", guestJSON.Body.String())
	}
}

func TestAnalyticsCommaGroupFilters(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)
	_, member := env.createUser(t, "groups@example.invalid", "member", "Private,Team", true)
	_, peer := env.createUser(t, "peer@example.invalid", "member", "Private,Team", true)
	_, private := env.createUser(t, "private@example.invalid", "member", "Private,Team", false)
	now := time.Now().UTC().Add(-time.Minute)
	for i, group := range []string{"A,B", "A", "B"} {
		token := member
		if group == "B" {
			token = peer
		}
		dev := env.addDeviceUsage(t, token, protocol.UsageRecordDTO{InputTokens: 1 << i, RecordedAt: now})
		resp := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/devices/"+dev.DeviceID, token, map[string]string{"group_name": group})
		if resp.Code != http.StatusOK {
			t.Fatalf("set group %q: HTTP %d", group, resp.Code)
		}
	}

	const path = "/api/tokenpulse/analytics"
	const exact = "group=&group=A%2CB"
	const legacy = "group=A%2CB"
	const all = "group=&group=A&group=A%2CB&group=B"
	const team = "group=&group=Private%2CTeam"
	for _, tc := range []struct {
		query, token string
		tokens       int64
		devices      int
	}{
		{legacy, member, 6, 2},
		{exact, member, 1, 1},
		{all, member, 7, 3},
		{"group=A,B", member, 6, 2},
		{"group=&group=a%2Cb&group=A%2CB", member, 1, 1},
		{"group=&group=A%252CB", member, 0, 0},
		{team, member, 7, 3},
		{exact, private, 0, 0},
		{team, "", 0, 0},
		{exact, "", 1, 1},
	} {
		for _, route := range []string{"?", "/export?format=json&", "/export?format=csv&"} {
			target := path + route + "range=all&tz=UTC&" + tc.query
			resp := env.doJSON(t, http.MethodGet, target, tc.token, nil)
			if resp.Code != http.StatusOK {
				t.Errorf("%s: HTTP %d, want 200", target, resp.Code)
				continue
			}
			if tc.token == "" && strings.Contains(resp.Body.String(), "Private,Team") {
				t.Errorf("%s: guest saw private team name", target)
			}
			if strings.Contains(route, "csv") {
				want := fmt.Sprintf("kpi,total,%d,0,0,0,%d,", tc.tokens, tc.tokens)
				if !strings.Contains(resp.Body.String(), want) {
					t.Errorf("%s: missing CSV total %q", target, want)
				}
				continue
			}
			var data protocol.AnalyticsResponse
			if err := json.Unmarshal(resp.Body.Bytes(), &data); err != nil {
				t.Fatal(err)
			}
			if data.KPI.TotalTokens != tc.tokens || len(data.ByDevice) != tc.devices {
				t.Errorf("%s: got %d tokens/%d devices, want %d/%d", target, data.KPI.TotalTokens, len(data.ByDevice), tc.tokens, tc.devices)
			}
		}
	}

	// A validator from the two-group request must not suppress the exact result.
	const base = path + "?range=all&tz=UTC&"
	etag := env.doJSON(t, http.MethodGet, base+legacy, member, nil).Header().Get("ETag")
	req := httptest.NewRequest(http.MethodGet, base+exact, nil)
	req.Header.Set("Authorization", "Bearer "+member)
	req.Header.Set("If-None-Match", etag)
	resp := httptest.NewRecorder()
	env.handler.ServeHTTP(resp, req)
	exactETag := resp.Header().Get("ETag")
	if etag == "" || resp.Code != http.StatusOK || exactETag == "" || exactETag == etag {
		t.Errorf("exact group must return a distinct response and ETag, got HTTP %d", resp.Code)
	}
}

func TestAnalyticsCommaGroupLimits(t *testing.T) {
	values := url.Values{"group": {""}}
	for i := range maxDimensionFilterItems {
		values.Add("group", fmt.Sprintf("a,%d", i))
	}
	if got, err := parseDimensionQueryParam(values, "group"); err != nil || len(got) != maxDimensionFilterItems {
		t.Fatalf("each group counts once: got %v, err %v", got, err)
	}
	for _, bad := range [][]string{
		{"A", "B"}, {"", "A,B", " "}, {"", strings.Repeat("x", maxDimensionFilterItemLen+1)},
		append(values["group"], "extra"),
		append([]string{""}, slices.Repeat([]string{"A,B"}, maxDimensionFilterItems*2+1)...),
	} {
		if _, err := parseDimensionQueryParam(url.Values{"group": bad}, "group"); err == nil {
			t.Errorf("accepted invalid group filter %q", bad)
		}
	}
	if _, err := parseDimensionQueryParam(url.Values{"tag": {"", "A,B"}}, "tag"); err == nil {
		t.Error("exact group syntax must not apply to other dimensions")
	}
}

func TestAnalyticsMultiDimensionFilters(t *testing.T) {
	env := newTestEnv(t)

	_, adminTok := env.createUser(t, "multi-admin@example.com", "admin", "core", true)
	alice, aliceTok := env.createUser(t, "multi-alice@example.com", "member", "alpha", true)
	bob, bobTok := env.createUser(t, "multi-bob@example.com", "member", "beta", true)
	carol, carolTok := env.createUser(t, "multi-carol@example.com", "member", "gamma", true)

	createDev := func(tok, name, group string, tags []string) (string, string) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{
			Name:      name,
			GroupName: group,
			Tags:      tags,
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create device %s: %d %s", name, rec.Code, rec.Body.String())
		}
		var out protocol.CreateDeviceResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.DeviceID, out.DeviceToken
	}

	devAlice, devAliceTok := createDev(aliceTok, "alice-mac", "workstations", []string{"macos", "laptop"})
	devBob, devBobTok := createDev(bobTok, "bob-gpu", "servers", []string{"linux", "gpu"})
	devCarol, devCarolTok := createDev(carolTok, "carol-box", "qa-lab", []string{"windows"})

	now := time.Now().UTC().Add(-10 * time.Minute)
	const sessHash = "0123456789abcdef"
	ingest := func(devTok string, recs []protocol.UsageRecordDTO) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", devTok, protocol.IngestBatchRequest{Records: recs})
		if rec.Code != http.StatusOK {
			t.Fatalf("ingest: %d %s", rec.Code, rec.Body.String())
		}
	}
	ingest(devAliceTok, []protocol.UsageRecordDTO{
		{DedupKey: "mf-a1", Tool: "claude-code", Model: "claude-sonnet-4-20250514", InputTokens: 100, SessionHash: sessHash, RecordedAt: now},
		{DedupKey: "mf-a2", Tool: "codex", Model: "gpt-4o", InputTokens: 200, RecordedAt: now.Add(time.Second)},
	})
	ingest(devBobTok, []protocol.UsageRecordDTO{
		{DedupKey: "mf-b1", Tool: "claude-code", Model: "anthropic/claude-sonnet-4", InputTokens: 300, RecordedAt: now.Add(2 * time.Second)},
		{DedupKey: "mf-b2", Tool: "cursor", Model: "gemini-2.5-pro", InputTokens: 400, RecordedAt: now.Add(3 * time.Second)},
	})
	ingest(devCarolTok, []protocol.UsageRecordDTO{
		{DedupKey: "mf-c1", Tool: "gemini-cli", Model: "deepseek-chat", InputTokens: 500, RecordedAt: now.Add(4 * time.Second)},
	})

	getAnalytics := func(query string) protocol.AnalyticsResponse {
		t.Helper()
		rec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&"+query, adminTok, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET analytics (%s): %d %s", query, rec.Code, rec.Body.String())
		}
		var out protocol.AnalyticsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. Multi-tool OR: claude-code (100+300) + codex (200) = 600.
	if resp := getAnalytics("tool=claude-code,codex"); resp.KPI.TotalTokens != 600 || len(resp.ByTool) != 2 {
		t.Fatalf("multi-tool filter: tokens=%d byTool=%+v, want 600 & 2 tools", resp.KPI.TotalTokens, resp.ByTool)
	}

	// 2. Multi-model canonical expansion: claude-sonnet-4 (100+300) + gpt-4o (200) = 600.
	if resp := getAnalytics("model=claude-sonnet-4,gpt-4o"); resp.KPI.TotalTokens != 600 || len(resp.ByModel) != 2 {
		t.Fatalf("multi-model filter: tokens=%d byModel=%+v, want 600 & 2 models", resp.KPI.TotalTokens, resp.ByModel)
	}

	// 3. Multi-device OR: devAlice (300) + devCarol (500) = 800, 2 devices in ByDevice.
	if resp := getAnalytics("device=" + devAlice + "," + devCarol); resp.KPI.TotalTokens != 800 || len(resp.ByDevice) != 2 || len(resp.ByOwner) != 2 {
		t.Fatalf("multi-device filter: tokens=%d devices=%d owners=%d, want 800/2/2", resp.KPI.TotalTokens, len(resp.ByDevice), len(resp.ByOwner))
	}

	// 4. Multi-owner OR: alice (300) + bob (700) = 1000, excludes carol.
	if resp := getAnalytics("owner=" + alice.Id + "," + bob.Id); resp.KPI.TotalTokens != 1000 || len(resp.ByOwner) != 2 || len(resp.ByDevice) != 2 {
		t.Fatalf("multi-owner filter: tokens=%d owners=%d devices=%d, want 1000/2/2", resp.KPI.TotalTokens, len(resp.ByOwner), len(resp.ByDevice))
	}

	// 5. Multi-group case-insensitive union (device group_name "WORKSTATIONS" + user team_group "BETA"): alice (300) + bob (700) = 1000.
	if resp := getAnalytics("group=WORKSTATIONS,BETA"); resp.KPI.TotalTokens != 1000 || len(resp.ByDevice) != 2 {
		t.Fatalf("multi-group filter: tokens=%d devices=%d, want 1000/2", resp.KPI.TotalTokens, len(resp.ByDevice))
	}

	// 6. Multi-tag case-insensitive union ("MACOS" + "GPU"): alice (300) + bob (700) = 1000.
	if resp := getAnalytics("tag=MACOS,GPU"); resp.KPI.TotalTokens != 1000 || len(resp.ByDevice) != 2 {
		t.Fatalf("multi-tag filter: tokens=%d devices=%d, want 1000/2", resp.KPI.TotalTokens, len(resp.ByDevice))
	}

	// 7. Cross-dimension AND + within-dimension OR:
	// (tool IN {claude-code, cursor}) AND (device IN {devAlice, devBob}) AND (model IN {claude-sonnet-4, gemini-2.5-pro})
	// Matches: mf-a1 (100), mf-b1 (300), mf-b2 (400) = 800 (excludes mf-a2 codex/gpt-4o and mf-c1 carol).
	combinedQ := "tool=claude-code,cursor&device=" + devAlice + "," + devBob + "&model=claude-sonnet-4,gemini-2.5-pro"
	if resp := getAnalytics(combinedQ); resp.KPI.TotalTokens != 800 || resp.KPI.RecordCount != 3 {
		t.Fatalf("cross-dimension filter: tokens=%d records=%d, want 800/3", resp.KPI.TotalTokens, resp.KPI.RecordCount)
	}

	// 8. Export (JSON & CSV) inherits multi-select filtering and matches KPI totals.
	expJSON := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=json&range=30d&tz=UTC&"+combinedQ, adminTok, nil)
	if expJSON.Code != http.StatusOK {
		t.Fatalf("multi-filter JSON export: %d %s", expJSON.Code, expJSON.Body.String())
	}
	var expData protocol.AnalyticsResponse
	if err := json.Unmarshal(expJSON.Body.Bytes(), &expData); err != nil || expData.KPI.TotalTokens != 800 {
		t.Fatalf("multi-filter JSON export mismatch: tokens=%d err=%v", expData.KPI.TotalTokens, err)
	}
	expCSV := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=30d&tz=UTC&"+combinedQ, adminTok, nil)
	if expCSV.Code != http.StatusOK || !strings.Contains(expCSV.Body.String(), "kpi,total,800,0,0,0,800,") {
		t.Fatalf("multi-filter CSV export mismatch: %d %s", expCSV.Code, expCSV.Body.String())
	}

	// 9. ETag + 304 Not Modified works deterministically with multi-select query.
	r1 := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&"+combinedQ, adminTok, nil)
	etag := r1.Header().Get("ETag")
	req304 := httptest.NewRequest(http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&"+combinedQ, nil)
	req304.Header.Set("Authorization", "Bearer "+adminTok)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	env.handler.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("multi-filter conditional GET expected 304, got %d", rec304.Code)
	}

	// 10. Session drilldown requires exact cardinality 1 for device and tool.
	if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&session="+sessHash+"&device="+devAlice+"&tool=claude-code", adminTok, nil); r.Code != http.StatusOK {
		t.Fatalf("valid single-device single-tool session filter expected 200, got %d %s", r.Code, r.Body.String())
	}
	for name, badSessionQ := range map[string]string{
		"multi-tool":   "session=" + sessHash + "&device=" + devAlice + "&tool=claude-code,codex",
		"multi-device": "session=" + sessHash + "&device=" + devAlice + "," + devBob + "&tool=claude-code",
	} {
		if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&"+badSessionQ, adminTok, nil); r.Code != http.StatusBadRequest {
			t.Errorf("session %s expected 400, got %d body=%s", name, r.Code, r.Body.String())
		}
	}

	// 11. Validation 400 errors: >16 items, >128 byte item, empty segments, duplicate query keys.
	seventeen := make([]string, 17)
	for i := range seventeen {
		seventeen[i] = "t" + strconv.Itoa(i)
	}
	for name, badQ := range map[string]string{
		"over 16 items":     "tool=" + strings.Join(seventeen, ","),
		"over 128 bytes":    "model=" + strings.Repeat("m", 129),
		"trailing comma":    "tool=claude-code,",
		"leading comma":     "tool=,claude-code",
		"double comma":      "tool=claude-code,,codex",
		"duplicate param":   "tool=claude-code&tool=codex",
		"bad owner segment": "owner=" + alice.Id + ",",
	} {
		if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&"+badQ, adminTok, nil); r.Code != http.StatusBadRequest {
			t.Errorf("validation %q expected 400, got %d body=%s", name, r.Code, r.Body.String())
		}
	}
	_ = carol
}

func TestAnalyticsByToolModel(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)
	_, token := env.createUser(t, "matrix@example.invalid", "member", "core", true)
	now := time.Now().UTC().Add(-10 * time.Minute)
	env.addDeviceUsage(t, token,
		protocol.UsageRecordDTO{Tool: "claude-code", Model: "claude-sonnet-4-5-20250929", InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 8000, RecordedAt: now},
		protocol.UsageRecordDTO{Tool: "claude-code", Model: "claude-sonnet-4-5", InputTokens: 500, OutputTokens: 100, CacheReadTokens: 2000, RecordedAt: now.Add(time.Minute)},
		protocol.UsageRecordDTO{Tool: "cursor", Model: "claude-sonnet-4-5", InputTokens: 2000, OutputTokens: 400, CacheReadTokens: 1000, RecordedAt: now.Add(2 * time.Minute)},
		protocol.UsageRecordDTO{Tool: "opencode", Model: "unpriced-local-model", InputTokens: 300, OutputTokens: 50, RecordedAt: now.Add(3 * time.Minute)},
	)

	check := func(authToken string) {
		t.Helper()
		resp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", authToken, nil)
		if resp.Code != http.StatusOK {
			t.Fatalf("analytics HTTP %d: %s", resp.Code, resp.Body.String())
		}
		var data protocol.AnalyticsResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &data); err != nil {
			t.Fatalf("decode analytics: %v", err)
		}
		if len(data.ByToolModel) != 3 {
			t.Fatalf("expected 3 canonical (tool, model) pairs, got %d: %+v", len(data.ByToolModel), data.ByToolModel)
		}
		byPair := make(map[string]protocol.ToolModelBreakdown, len(data.ByToolModel))
		for _, item := range data.ByToolModel {
			byPair[item.Tool+"\x00"+item.Model] = item
		}
		cc := byPair["claude-code\x00claude-sonnet-4-5"]
		if cc.TotalTokens != 11800 || cc.CacheReadTokens != 10000 || cc.RecordCount != 2 || cc.CostUSD <= 0 || cc.CostUnavailable || cc.CacheSavingsUSD <= 0 {
			t.Fatalf("expected merged canonical claude-code pair with cost & cache savings, got %+v", cc)
		}
		cur := byPair["cursor\x00claude-sonnet-4-5"]
		if cur.TotalTokens != 3400 || cur.CacheReadTokens != 1000 || cur.RecordCount != 1 || cur.CostUSD <= 0 || cur.CostUnavailable || cur.CacheSavingsUSD <= 0 {
			t.Fatalf("expected cursor pair with cost & cache savings, got %+v", cur)
		}
		unpriced := byPair["opencode\x00unpriced-local-model"]
		if unpriced.TotalTokens != 350 || unpriced.CostUSD != 0 || !unpriced.CostUnavailable {
			t.Fatalf("expected unpriced pair with CostUnavailable=true, got %+v", unpriced)
		}
	}

	check(token)
	check("") // public read-only guest view also receives non-sensitive tool x model matrix
}

func TestFXSyncEndpointAndPublicConfig(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"success","rates":{"CNY":7.18,"EUR":0.91,"JPY":152.5,"GBP":0.78,"HKD":7.77,"TWD":32.2}}`))
	}))
	defer upstream.Close()

	app, err := tests.NewTestApp(templateDataDir)
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)

	pricingSvc := pricing.NewService(app)
	updatesSvc := updates.NewService("0.4.4")
	updatesSvc.SetCheckEnabled(false)
	fxSvc := fx.NewService()
	fxSvc.SetSyncEnabled(true)
	fxSvc.SetURLs(upstream.URL, "")

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	Register(r, pricingSvc, updatesSvc, fxSvc)
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}
	env := &testEnv{app: app, handler: mux, pricingSvc: pricingSvc, updatesSvc: updatesSvc}
	_, userTok := env.createUser(t, "fx@example.invalid", "member", "", false)

	// Guest cannot trigger POST /api/tokenpulse/fx/sync.
	if res := env.doJSON(t, http.MethodPost, "/api/tokenpulse/fx/sync", "", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated fx sync, got %d", res.Code)
	}

	// Authenticated user triggers sync -> returns live rates & updates public-config.
	t.Setenv("TOKENPULSE_FX_RATES", "EUR=0.95")
	syncRes := env.doJSON(t, http.MethodPost, "/api/tokenpulse/fx/sync", userTok, nil)
	if syncRes.Code != http.StatusOK {
		t.Fatalf("expected 200 from fx sync, got %d: %s", syncRes.Code, syncRes.Body.String())
	}
	var snap fx.Snapshot
	if err := json.Unmarshal(syncRes.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode fx sync response: %v", err)
	}
	if !snap.SyncEnabled || snap.UpdatedAt == "" || snap.Rates["CNY"] != 7.18 || snap.Sources["CNY"] != "live" || snap.Rates["EUR"] != 0.95 || snap.Sources["EUR"] != "env" {
		t.Fatalf("unexpected fx sync snapshot: %+v", snap)
	}

	pubRes := env.doJSON(t, http.MethodGet, "/api/tokenpulse/public-config", "", nil)
	if pubRes.Code != http.StatusOK {
		t.Fatalf("expected 200 from public-config, got %d", pubRes.Code)
	}
	var pubSnap fx.Snapshot
	if err := json.Unmarshal(pubRes.Body.Bytes(), &pubSnap); err != nil {
		t.Fatalf("decode public-config: %v", err)
	}
	if pubSnap.Rates["CNY"] != 7.18 || pubSnap.Sources["CNY"] != "live" || pubSnap.Rates["EUR"] != 0.95 || pubSnap.Sources["EUR"] != "env" || pubSnap.UpdatedAt == "" || !pubSnap.SyncEnabled {
		t.Fatalf("unexpected public-config fx fields: %+v", pubSnap)
	}
}

func TestAnalyticsDeviceSparkline24hAndETag(t *testing.T) {
	env := newTestEnv(t)
	_, ownerTok := env.createUser(t, "spark@example.com", "member", "", false)

	createDev := func(name string) protocol.CreateDeviceResponse {
		t.Helper()
		res := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", ownerTok, protocol.CreateDeviceRequest{Name: name})
		if res.Code != http.StatusCreated {
			t.Fatalf("create device %s: status=%d body=%s", name, res.Code, res.Body.String())
		}
		var out protocol.CreateDeviceResponse
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	devA := createDev("dev-active")
	devB := createDev("dev-idle")

	nowHour := time.Now().UTC().Truncate(time.Hour)
	records := []protocol.UsageRecordDTO{
		{
			DedupKey:     "spark-cur-hour",
			Tool:         protocol.ToolClaudeCode,
			Model:        "claude-sonnet-4-5",
			InputTokens:  400,
			OutputTokens: 100,
			RecordedAt:   nowHour,
		},
		{
			DedupKey:     "spark-3h-ago",
			Tool:         protocol.ToolCodex,
			Model:        "gpt-5.3-codex",
			InputTokens:  1000,
			OutputTokens: 200,
			RecordedAt:   nowHour.Add(-3 * time.Hour),
		},
		{
			DedupKey:     "spark-outside-24h",
			Tool:         protocol.ToolClaudeCode,
			Model:        "claude-sonnet-4-5",
			InputTokens:  9999,
			OutputTokens: 1,
			RecordedAt:   nowHour.Add(-25 * time.Hour),
		},
	}
	if res := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", devA.DeviceToken, protocol.IngestBatchRequest{Records: records}); res.Code != http.StatusOK {
		t.Fatalf("ingest failed: status=%d body=%s", res.Code, res.Body.String())
	}

	res := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d", ownerTok, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("analytics failed: status=%d body=%s", res.Code, res.Body.String())
	}
	etag := res.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header")
	}

	var analytics protocol.AnalyticsResponse
	if err := json.Unmarshal(res.Body.Bytes(), &analytics); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]protocol.DeviceSummary, len(analytics.ByDevice))
	for _, d := range analytics.ByDevice {
		byID[d.DeviceID] = d
	}
	active := byID[devA.DeviceID]
	if len(active.Sparkline24h) != 24 {
		t.Fatalf("expected 24 sparkline buckets for active device, got %d (%v)", len(active.Sparkline24h), active.Sparkline24h)
	}
	if active.Sparkline24h[23] != 500 || active.Sparkline24h[20] != 1200 {
		t.Fatalf("unexpected sparkline bucket values: [23]=%d [20]=%d all=%v", active.Sparkline24h[23], active.Sparkline24h[20], active.Sparkline24h)
	}
	var sum int64
	for _, v := range active.Sparkline24h {
		sum += v
	}
	if sum != 1700 {
		t.Fatalf("expected 24h sparkline sum 1700 (excluding -25h record), got %d", sum)
	}
	idle := byID[devB.DeviceID]
	if len(idle.Sparkline24h) != 0 {
		t.Fatalf("expected omitted sparkline for idle device, got %v", idle.Sparkline24h)
	}
	for _, fd := range analytics.Filters.Devices {
		if len(fd.Sparkline24h) != 0 {
			t.Fatalf("filters.devices must omit sparkline_24h: %+v", fd)
		}
	}

	// Tool filter must scope sparkline_24h as well.
	filtered := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tool="+protocol.ToolClaudeCode, ownerTok, nil)
	if filtered.Code != http.StatusOK {
		t.Fatalf("filtered analytics failed: %d", filtered.Code)
	}
	var filteredResp protocol.AnalyticsResponse
	if err := json.Unmarshal(filtered.Body.Bytes(), &filteredResp); err != nil {
		t.Fatal(err)
	}
	for _, d := range filteredResp.ByDevice {
		if d.DeviceID == devA.DeviceID {
			if len(d.Sparkline24h) != 24 || d.Sparkline24h[23] != 500 || d.Sparkline24h[20] != 0 {
				t.Fatalf("tool filter should scope sparkline_24h, got %v", d.Sparkline24h)
			}
		}
	}

	// Export must not contain sparkline_24h.
	if expRes := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=json&range=30d", ownerTok, nil); expRes.Code != http.StatusOK || strings.Contains(expRes.Body.String(), "sparkline_24h") {
		t.Fatalf("export must omit sparkline_24h (status %d)", expRes.Code)
	}

	// Weak ETag remains stable for immediate silent poll.
	req := httptest.NewRequest(http.MethodGet, "/api/tokenpulse/analytics?range=30d", nil)
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	req.Header.Set("If-None-Match", etag)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on unchanged sparkline poll, got %d", rec.Code)
	}
}

func TestQueryPlanPartialIndexesAndSplicedRollups(t *testing.T) {
	env := newTestEnv(t)
	owner, ownerTok := env.createUser(t, "perf-owner@example.com", "member", "", false)
	devRes := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", ownerTok, protocol.CreateDeviceRequest{Name: "perf-box"})
	if devRes.Code != http.StatusCreated {
		t.Fatalf("create device: %d %s", devRes.Code, devRes.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	if err := json.Unmarshal(devRes.Body.Bytes(), &dev); err != nil {
		t.Fatal(err)
	}

	explain := func(sqlStr string, params dbx.Params) string {
		t.Helper()
		type planRow struct {
			Detail string `db:"detail"`
		}
		var rows []planRow
		if err := env.app.DB().NewQuery("EXPLAIN QUERY PLAN " + sqlStr).Bind(params).All(&rows); err != nil {
			t.Fatalf("EXPLAIN QUERY PLAN failed: %v\nSQL: %s", err, sqlStr)
		}
		var parts []string
		for _, r := range rows {
			parts = append(parts, r.Detail)
		}
		return strings.Join(parts, " | ")
	}

	// 1. Device token lookup must hit partial index idx_devices_token_hash.
	devPlan := explain(
		"SELECT * FROM devices WHERE token_hash != '' AND token_hash = {:hash} LIMIT 1",
		dbx.Params{"hash": "deadbeef"},
	)
	if !strings.Contains(devPlan, "idx_devices_token_hash") {
		t.Fatalf("expected device auth query to use idx_devices_token_hash, got: %s", devPlan)
	}

	// 2. Pricing backfill distinct zero-cost query must hit idx_usage_records_zero_cost.
	backfillPlan := explain(
		"SELECT DISTINCT model FROM usage_records WHERE cost_usd <= 0",
		nil,
	)
	if !strings.Contains(backfillPlan, "idx_usage_records_zero_cost") {
		t.Fatalf("expected backfill query to use idx_usage_records_zero_cost, got: %s", backfillPlan)
	}

	// 3. Zero-cost analytics fallback query must hit idx_usage_records_zero_cost_recorded.
	fallbackPlan := explain(
		"SELECT model FROM usage_records WHERE recorded_at >= {:f} AND recorded_at < {:t} AND cost_usd <= 0",
		dbx.Params{"f": "2026-01-01 00:00:00.000Z", "t": "2026-12-31 00:00:00.000Z"},
	)
	if !strings.Contains(fallbackPlan, "idx_usage_records_zero_cost_recorded") {
		t.Fatalf("expected fallbackCosts query to use idx_usage_records_zero_cost_recorded, got: %s", fallbackPlan)
	}

	// 4. Rolling non-hour-aligned 30d window with spliced rollups must match rawUsage identically.
	now := time.Date(2026, 12, 22, 12, 34, 56, 0, time.UTC)
	from := now.Add(-30 * 24 * time.Hour)
	records := []protocol.UsageRecordDTO{
		// Leading partial hour [12:34:56, 13:00:00) on start day
		{DedupKey: "k-before", Tool: protocol.ToolClaudeCode, Model: "claude-sonnet-4-5-20250929", InputTokens: 999, OutputTokens: 111, RecordedAt: from.Add(-5 * time.Minute)},
		{DedupKey: "k-lead", Tool: protocol.ToolClaudeCode, Model: "claude-sonnet-4-5-20250929", InputTokens: 100, OutputTokens: 50, RecordedAt: from.Add(5 * time.Minute)},
		// Interior full rollup hours
		{DedupKey: "k-mid-1", Tool: protocol.ToolClaudeCode, Model: "claude-sonnet-4-5-20250929", InputTokens: 400, OutputTokens: 200, CacheReadTokens: 100, RecordedAt: from.Add(24 * time.Hour)},
		{DedupKey: "k-mid-2", Tool: protocol.ToolCodex, Model: "gpt-4o", InputTokens: 300, OutputTokens: 150, RecordedAt: from.Add(10 * 24 * time.Hour)},
		// Trailing current hour [12:00:00, 12:34:56)
		{DedupKey: "k-trail", Tool: protocol.ToolCodex, Model: "gpt-4o", InputTokens: 200, OutputTokens: 80, RecordedAt: now.Add(-10 * time.Minute)},
		// After window
		{DedupKey: "k-after", Tool: protocol.ToolCodex, Model: "gpt-4o", InputTokens: 888, OutputTokens: 222, RecordedAt: now.Add(5 * time.Minute)},
	}
	res := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		DeviceID: dev.DeviceID,
		Records:  records,
	})
	if res.Code != http.StatusOK {
		t.Fatalf("ingest failed: %d %s", res.Code, res.Body.String())
	}

	ctx := context.Background()
	ready, hasArchive, err := rollupCoverage(ctx, env.app)
	if err != nil || !ready || hasArchive {
		t.Fatalf("expected ready=true hasArchive=false, got ready=%v hasArchive=%v err=%v", ready, hasArchive, err)
	}
	visWhere, visParams := buildVisibilityWhere(false, []string{owner.Id})
	win := analyticsWindow{location: time.UTC, from: from, to: now}

	splicedScope := analyticsScope{app: env.app, pricing: env.pricingSvc, where: visWhere, params: visParams, archived: false, rollupsReady: true, rankings: true, rhythm: true, now: now}
	rawScope := splicedScope.withRetainedOnly()

	gotSpliced, err := splicedScope.queryPeriod(ctx, win, true)
	if err != nil {
		t.Fatalf("spliced queryPeriod: %v", err)
	}
	gotRaw, err := rawScope.queryPeriod(ctx, win, true)
	if err != nil {
		t.Fatalf("raw queryPeriod: %v", err)
	}

	if gotSpliced.kpi.TotalTokens != gotRaw.kpi.TotalTokens ||
		gotSpliced.kpi.RecordCount != gotRaw.kpi.RecordCount ||
		math.Abs(gotSpliced.kpi.TotalCostUSD-gotRaw.kpi.TotalCostUSD) > 1e-9 ||
		len(gotSpliced.timeseries) != len(gotRaw.timeseries) {
		t.Fatalf("spliced rollup mismatch vs raw:\nspliced=%+v (ts=%d)\nraw=%+v (ts=%d)",
			gotSpliced.kpi, len(gotSpliced.timeseries), gotRaw.kpi, len(gotRaw.timeseries))
	}
	// Verify k-before and k-after were excluded (exact expected tokens: 150 + 700 + 450 + 280 = 1580).
	if gotSpliced.kpi.TotalTokens != 1580 || gotSpliced.kpi.RecordCount != 4 {
		t.Fatalf("unexpected spliced totals: tokens=%d records=%d", gotSpliced.kpi.TotalTokens, gotSpliced.kpi.RecordCount)
	}
}

func BenchmarkHandleIngest(b *testing.B) {
	b.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	t := &testing.T{}
	env := newTestEnv(t)
	_, ownerTok := env.createUser(t, "bench-ingest@example.com", "member", "", false)
	devRes := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", ownerTok, protocol.CreateDeviceRequest{Name: "bench-box"})
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(devRes.Body.Bytes(), &dev)
	baseTS := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		recs := make([]protocol.UsageRecordDTO, 50)
		for j := range recs {
			recs[j] = protocol.UsageRecordDTO{
				DedupKey:        fmt.Sprintf("bench-%d-%d", i, j),
				Tool:            protocol.ToolClaudeCode,
				Model:           "claude-sonnet-4-5-20250929",
				InputTokens:     1000,
				OutputTokens:    250,
				CacheReadTokens: 500,
				RecordedAt:      baseTS.Add(time.Duration(i*50+j) * time.Second),
			}
		}
		payload, _ := json.Marshal(protocol.IngestBatchRequest{DeviceID: dev.DeviceID, Records: recs})
		req := httptest.NewRequest(http.MethodPost, "/api/tokenpulse/ingest", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+dev.DeviceToken)
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("ingest failed: %d", rec.Code)
		}
	}
}

func BenchmarkComputeAnalytics(b *testing.B) {
	t := &testing.T{}
	env := newTestEnv(t)
	_, ownerTok := env.createUser(t, "bench-analytics@example.com", "member", "", false)
	devRes := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", ownerTok, protocol.CreateDeviceRequest{Name: "bench-box"})
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(devRes.Body.Bytes(), &dev)
	now := time.Now().UTC()
	recs := make([]protocol.UsageRecordDTO, 500)
	for i := range recs {
		recs[i] = protocol.UsageRecordDTO{
			DedupKey:        fmt.Sprintf("ba-%d", i),
			Tool:            protocol.ToolClaudeCode,
			Model:           "claude-sonnet-4-5-20250929",
			InputTokens:     1000,
			OutputTokens:    200,
			CacheReadTokens: 300,
			RecordedAt:      now.Add(-time.Duration(i+1) * time.Hour),
		}
	}
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		DeviceID: dev.DeviceID,
		Records:  recs,
	})

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC", nil)
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("analytics failed: %d", rec.Code)
		}
	}
}

func TestUnifiedLiteLLMBillingReconciliationAndActivityScope(t *testing.T) {
	env := newTestEnv(t)
	_, tok := env.createUser(t, "unified-bill@example.com", "admin", "", false)

	// 1. Archived historical rate reconciliation:
	// Insert an old record, prune it into archive with a historical rollup cost ($10) different from current rate ($3),
	// and verify KPI, Timeseries, and ToolModel cost breakdowns strictly reconcile to the archived $10 cost.
	oldDay := time.Now().UTC().AddDate(0, 0, -20).Truncate(time.Hour)
	reported := 99.0
	env.addDeviceUsage(t, tok,
		protocol.UsageRecordDTO{
			Tool:            "claude-code",
			Model:           "claude-sonnet-4-20250514",
			InputTokens:     1_000_000, // current rate: $3
			OutputTokens:    200_000,   // current rate: $3 (total current = $6)
			CacheReadTokens: 0,
			CostUSD:         &reported, // must be preserved in reported_cost_usd, NOT used for cost_usd
			RecordedAt:      oldDay,
		},
	)
	// Confirm reported_cost_usd is preserved while cost_usd is Hub LiteLLM rate ($6).
	rawRec, err := env.app.FindFirstRecordByData("usage_records", "model", "claude-sonnet-4-20250514")
	if err != nil {
		t.Fatalf("find usage_record: %v", err)
	}
	if !rawRec.GetBool("cost_reported") || math.Abs(rawRec.GetFloat("reported_cost_usd")-99.0) > 1e-9 || math.Abs(rawRec.GetFloat("cost_usd")-6.0) > 1e-9 {
		t.Fatalf("unexpected ingested record: reported=%v reported_cost=%v cost=%v", rawRec.GetBool("cost_reported"), rawRec.GetFloat("reported_cost_usd"), rawRec.GetFloat("cost_usd"))
	}

	// Simulate archived historical cost of $12 (2x current rate) and prune raw row.
	if _, err := env.app.DB().NewQuery(`UPDATE usage_hourly_rollups SET cost_usd = 12.0 WHERE model = 'claude-sonnet-4-20250514'`).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.PruneExpiredUsageRecords(t.Context(), env.app, 10); err != nil {
		t.Fatalf("prune old record: %v", err)
	}

	resp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC", tok, nil)
	var data protocol.AnalyticsResponse
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &data) != nil {
		t.Fatalf("analytics 30d: HTTP %d %s", resp.Code, resp.Body.String())
	}
	if math.Abs(data.KPI.TotalCostUSD-12.0) > 1e-9 {
		t.Fatalf("archived KPI TotalCostUSD = %v, want 12.0", data.KPI.TotalCostUSD)
	}
	kpiBreakdownSum := data.KPI.InputCostUSD + data.KPI.OutputCostUSD + data.KPI.CacheReadCostUSD + data.KPI.CacheWriteCostUSD
	if math.Abs(kpiBreakdownSum-12.0) > 1e-9 || math.Abs(data.KPI.InputCostUSD-6.0) > 1e-9 || math.Abs(data.KPI.OutputCostUSD-6.0) > 1e-9 {
		t.Fatalf("archived KPI breakdown not reconciled to $12 (6+6): %+v", data.KPI)
	}
	var tsIn, tsOut float64
	for _, pt := range data.Timeseries {
		tsIn += pt.InputCostUSD
		tsOut += pt.OutputCostUSD
	}
	var tmIn, tmOut float64
	for _, tm := range data.ByToolModel {
		tmIn += tm.InputCostUSD
		tmOut += tm.OutputCostUSD
	}
	if math.Abs(tsIn-data.KPI.InputCostUSD) > 1e-9 || math.Abs(tsOut-data.KPI.OutputCostUSD) > 1e-9 ||
		math.Abs(tmIn-data.KPI.InputCostUSD) > 1e-9 || math.Abs(tmOut-data.KPI.OutputCostUSD) > 1e-9 {
		t.Fatalf("breakdown mismatch across KPI/TS/ToolModel: kpi=(%v,%v) ts=(%v,%v) tm=(%v,%v)",
			data.KPI.InputCostUSD, data.KPI.OutputCostUSD, tsIn, tsOut, tmIn, tmOut)
	}

	// 2. Mid-day export todayByDev isolation:
	// Add two zero-cost gpt-4o records today: one at 01:00 UTC and one at 10:00 UTC.
	// Export starting at 08:00 UTC must NOT include the 01:00 UTC zero-cost fallback in device.TodayCostUSD.
	todayBase := time.Now().UTC().Truncate(24 * time.Hour)
	earlyToday := todayBase.Add(1 * time.Hour)
	lateToday := todayBase.Add(10 * time.Hour)
	if lateToday.After(time.Now().UTC()) {
		// If test runs before 10:00 UTC, use two timestamps within the past hour on the same UTC day.
		nowUTC := time.Now().UTC()
		if nowUTC.Sub(todayBase) >= 20*time.Minute {
			earlyToday = todayBase.Add(2 * time.Minute)
			lateToday = nowUTC.Add(-2 * time.Minute)
		}
	}
	if !lateToday.After(time.Now().UTC()) && lateToday.After(earlyToday.Add(2*time.Minute)) {
		dev := env.addDeviceUsage(t, tok,
			protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 1_000_000, RecordedAt: earlyToday},
			protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 1_000_000, RecordedAt: lateToday},
		)
		if _, err := env.app.DB().NewQuery(`UPDATE usage_records SET cost_usd = 0 WHERE device = {:dev}`).Bind(dbx.Params{"dev": dev.DeviceID}).Execute(); err != nil {
			t.Fatal(err)
		}
		midCut := earlyToday.Add(time.Minute).Format(time.RFC3339)
		expResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=json&from="+url.QueryEscape(midCut)+"&tz=UTC", tok, nil)
		var expData protocol.AnalyticsResponse
		if expResp.Code != http.StatusOK || json.Unmarshal(expResp.Body.Bytes(), &expData) != nil {
			t.Fatalf("export json: HTTP %d %s", expResp.Code, expResp.Body.String())
		}
		for _, d := range expData.ByDevice {
			if d.DeviceID == dev.DeviceID {
				if math.Abs(d.TodayCostUSD-2.5) > 1e-8 {
					t.Fatalf("mid-day export device TodayCostUSD = %v, want 2.5 (must exclude earlyToday fallback)", d.TodayCostUSD)
				}
			}
		}
	}
}

func TestGuestAnalyticsHidesTeamGroupAndBlocksTeamGroupFilter(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)

	_, aliceTok := env.createUser(t, "alice-gtg@example.com", "member", "SecretAlphaTeam", true)
	_, bobTok := env.createUser(t, "bob-gtg@example.com", "member", "SoloSecretTeam", true)

	// Alice has a device with a public group_name; Bob has a device with no group_name.
	devAlice := env.createDevice(t, aliceTok, "Alice Dev")
	env.doJSON(t, http.MethodPatch, "/api/tokenpulse/devices/"+devAlice.DeviceID, aliceTok, map[string]any{"group_name": "PublicLab"})
	devBob := env.createDevice(t, bobTok, "Bob Dev")

	now := time.Now().UTC()
	env.ingestRecords(t, devAlice.DeviceToken, []protocol.UsageRecordDTO{
		{DedupKey: "gtg-a1", Tool: "codex", Model: "gpt-5", InputTokens: 1000, OutputTokens: 200, RecordedAt: now},
	})
	env.ingestRecords(t, devBob.DeviceToken, []protocol.UsageRecordDTO{
		{DedupKey: "gtg-b1", Tool: "codex", Model: "gpt-5", InputTokens: 5000, OutputTokens: 500, RecordedAt: now},
	})

	// 1. Guest analytics must NOT expose team_group in Filters.Groups (only device group_name).
	guestResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d&tz=UTC", "", nil)
	if guestResp.Code != http.StatusOK {
		t.Fatalf("guest analytics: HTTP %d %s", guestResp.Code, guestResp.Body.String())
	}
	var guestData protocol.AnalyticsResponse
	if err := json.Unmarshal(guestResp.Body.Bytes(), &guestData); err != nil {
		t.Fatalf("decode guest analytics: %v", err)
	}
	if !slices.Contains(guestData.Filters.Groups, "PublicLab") {
		t.Fatalf("expected PublicLab in guest Filters.Groups, got %v", guestData.Filters.Groups)
	}
	for _, secret := range []string{"SecretAlphaTeam", "SoloSecretTeam"} {
		if slices.Contains(guestData.Filters.Groups, secret) {
			t.Fatalf("guest Filters.Groups leaked team_group %q: %v", secret, guestData.Filters.Groups)
		}
	}

	// 2. Guest ?group=SoloSecretTeam must NOT match Bob's team_group.
	guestFilterResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d&tz=UTC&group=SoloSecretTeam", "", nil)
	if guestFilterResp.Code != http.StatusOK {
		t.Fatalf("guest ?group=SoloSecretTeam: HTTP %d %s", guestFilterResp.Code, guestFilterResp.Body.String())
	}
	var guestFilterData protocol.AnalyticsResponse
	if err := json.Unmarshal(guestFilterResp.Body.Bytes(), &guestFilterData); err != nil {
		t.Fatalf("decode guest filtered analytics: %v", err)
	}
	if guestFilterData.KPI.TotalTokens != 0 || len(guestFilterData.ByDevice) != 0 {
		t.Fatalf("guest ?group=SoloSecretTeam leaked Bob's usage: tokens=%d devices=%d",
			guestFilterData.KPI.TotalTokens, len(guestFilterData.ByDevice))
	}

	// 3. Guest ?group=PublicLab still matches Alice's device.group_name.
	guestDevGroupResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d&tz=UTC&group=PublicLab", "", nil)
	var guestDevGroupData protocol.AnalyticsResponse
	if err := json.Unmarshal(guestDevGroupResp.Body.Bytes(), &guestDevGroupData); err != nil {
		t.Fatalf("decode guest device group analytics: %v", err)
	}
	if guestDevGroupData.KPI.TotalTokens != 1200 || len(guestDevGroupData.ByDevice) != 1 {
		t.Fatalf("guest ?group=PublicLab got tokens=%d devices=%d, want 1200 / 1",
			guestDevGroupData.KPI.TotalTokens, len(guestDevGroupData.ByDevice))
	}

	// 4. Logged-in user still sees and filters by team_group.
	authedResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d&tz=UTC&group=SecretAlphaTeam", aliceTok, nil)
	var authedData protocol.AnalyticsResponse
	if err := json.Unmarshal(authedResp.Body.Bytes(), &authedData); err != nil {
		t.Fatalf("decode authed analytics: %v", err)
	}
	if !slices.Contains(authedData.Filters.Groups, "SecretAlphaTeam") {
		t.Fatalf("expected authed Filters.Groups to include SecretAlphaTeam, got %v", authedData.Filters.Groups)
	}
	if authedData.KPI.TotalTokens != 1200 {
		t.Fatalf("authed ?group=SecretAlphaTeam tokens = %d, want 1200", authedData.KPI.TotalTokens)
	}
}

func TestExportSecurityBoundaries(t *testing.T) {
	formulaCases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "equals", input: "=SUM(A1)", want: "'=SUM(A1)"},
		{name: "plus", input: "+SUM(A1)", want: "'+SUM(A1)"},
		{name: "minus", input: "-SUM(A1)", want: "'-SUM(A1)"},
		{name: "at", input: "@SUM(A1)", want: "'@SUM(A1)"},
		{name: "tab", input: "\t=SUM(A1)", want: "'\t=SUM(A1)"},
		{name: "carriage return", input: "\r=SUM(A1)", want: "'\r=SUM(A1)"},
		{name: "line feed", input: "\n=SUM(A1)", want: "'\n=SUM(A1)"},
		{name: "tab before text", input: "\treport", want: "'\treport"},
		{name: "carriage return before text", input: "\rreport", want: "'\rreport"},
		{name: "tab only", input: "\t", want: "'\t"},
		{name: "carriage return only", input: "\r", want: "'\r"},
		{name: "control followed by ordinary text", input: "\nordinary", want: "'\nordinary"},
		{name: "control only", input: "\n", want: "'\n"},
		{name: "space then formula", input: " =SUM(A1)", want: "' =SUM(A1)"},
		{name: "unicode space formula", input: "\u00a0=SUM(A1)", want: "'\u00a0=SUM(A1)"},
		{name: "BOM then formula", input: "\uFEFF=SUM(A1:A2)", want: "'\uFEFF=SUM(A1:A2)"},
		{name: "safe text", input: " report", want: " report"},
		{name: "safe model", input: "gpt-6.3", want: "gpt-6.3"},
		{name: "safe Chinese", input: "正常中文", want: "正常中文"},
	}
	for _, tc := range formulaCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeCSVCell(tc.input); got != tc.want {
				t.Fatalf("sanitizeCSVCell(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}

	for raw, want := range map[string]string{"": "csv", " CSV ": "csv", "json": "json"} {
		if got, ok := parseAnalyticsExportFormat(raw); !ok || got != want {
			t.Fatalf("parseAnalyticsExportFormat(%q) = %q, %t, want %q, true", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"xml", "csv\r\nfilename=unsafe"} {
		if got, ok := parseAnalyticsExportFormat(raw); ok || got != "" {
			t.Fatalf("parseAnalyticsExportFormat(%q) = %q, %t, want empty, false", raw, got, ok)
		}
	}

	stamp := time.Date(2026, time.December, 27, 23, 59, 59, 0, time.FixedZone("test", -5*60*60))
	header, ok := exportContentDisposition("csv", stamp)
	if !ok || header != `attachment; filename="tokenpulse-report-2026-12-28.csv"` || strings.ContainsAny(header, "\r\n") {
		t.Fatalf("exportContentDisposition = %q, %t", header, ok)
	}

	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)
	for _, format := range []string{"", "csv", "json"} {
		path := "/api/tokenpulse/analytics/export?range=7d"
		wantFormat := format
		if format != "" {
			path += "&format=" + format
		} else {
			wantFormat = "csv"
		}
		export := env.doJSON(t, http.MethodGet, path, "", nil)
		if export.Code != http.StatusOK {
			t.Fatalf("empty %s export returned HTTP %d: %s", wantFormat, export.Code, export.Body.String())
		}
		disposition := export.Header().Get("Content-Disposition")
		if strings.ContainsAny(disposition, "\r\n") || !strings.HasPrefix(disposition, `attachment; filename="tokenpulse-report-`) || !strings.HasSuffix(disposition, "."+wantFormat+`"`) {
			t.Fatalf("empty %s export has unsafe Content-Disposition %q", wantFormat, disposition)
		}
	}

	resp := protocol.AnalyticsResponse{
		ByProject: []protocol.BreakdownItem{{Key: "project-hash"}},
		BySession: []protocol.SessionUsage{{Key: "session-hash"}},
		ByOwner: []protocol.OwnerSummary{{
			OwnerID: "owner-id", OwnerName: "member-name", Email: "hidden-email", TeamGroup: "hidden-group",
		}},
		ByDevice: []protocol.DeviceSummary{{
			OS: "linux", Arch: "amd64", AgentVersion: "1.0.0", Owner: "owner-id", OwnerName: "member-name",
			DeployMode: "service", CanSelfUpdate: true, DesiredVersion: "2.0.0", UpdateStatus: "pending",
			UpdateError: "internal detail", HealthSummary: &protocol.DeviceHealthSummary{Status: "error"},
		}},
		Filters: protocol.FilterOptions{
			Owners:  []protocol.OwnerFilterOption{{ID: "owner-id", Email: "hidden-email", TeamGroup: "hidden-group"}},
			Devices: []protocol.DeviceSummary{{OS: "linux", Owner: "owner-id", DeployMode: "service"}},
		},
	}
	redactGuestAnalyticsExport(&resp)
	if len(resp.ByProject) != 0 || len(resp.BySession) != 0 || len(resp.Filters.Owners) != 0 {
		t.Fatalf("guest export retained private project/session/owner filters: %+v", resp)
	}
	if len(resp.ByOwner) != 1 || resp.ByOwner[0].OwnerID != "" || resp.ByOwner[0].OwnerName != "Member" || resp.ByOwner[0].Email != "" || resp.ByOwner[0].TeamGroup != "" {
		t.Fatalf("guest export owner fields were not redacted: %+v", resp.ByOwner)
	}
	for _, device := range append(resp.ByDevice, resp.Filters.Devices...) {
		if device.OS != "" || device.Arch != "" || device.AgentVersion != "" || device.Owner != "" || device.OwnerName != "" || device.DeployMode != "" || device.CanSelfUpdate || device.DesiredVersion != "" || device.UpdateStatus != "" || device.UpdateError != "" || device.HealthSummary != nil {
			t.Fatalf("guest export device fields were not redacted: %+v", device)
		}
	}
}

func TestGuestJSONExportRedactsNonEmptySensitiveDimensions(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)
	owner, ownerTok := env.createUser(t, "owner@example.com", "member", "team-a", true)
	owner.Set("name", "fixture-member-label")
	if err := env.app.Save(owner); err != nil {
		t.Fatal(err)
	}
	projectHash := protocol.HashOneWay("project-fixture")
	sessionHash := protocol.HashOneWay("session-fixture")
	device := env.addDeviceUsage(t, ownerTok, protocol.UsageRecordDTO{
		ProjectHash: projectHash,
		SessionHash: sessionHash,
		Tool:        "fixture-tool",
		Model:       "fixture-model",
		InputTokens: 42,
		RecordedAt:  time.Now().UTC().Add(-time.Minute),
	})
	deviceRecord, err := env.app.FindRecordById("devices", device.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	deviceRecord.Set("os", "linux")
	deviceRecord.Set("arch", "amd64")
	deviceRecord.Set("agent_version", "fixture-agent")
	deviceRecord.Set("deploy_mode", "service")
	deviceRecord.Set("can_self_update", true)
	deviceRecord.Set("update_error", "fixture-update-detail")
	deviceRecord.Set("desired_version", "fixture-next")
	deviceRecord.Set("update_status", "pending")
	if err := env.app.Save(deviceRecord); err != nil {
		t.Fatal(err)
	}

	const path = "/api/tokenpulse/analytics/export?range=7d&tz=UTC&format=json"
	full := env.doJSON(t, http.MethodGet, path, ownerTok, nil)
	var member protocol.AnalyticsResponse
	if full.Code != http.StatusOK || json.Unmarshal(full.Body.Bytes(), &member) != nil ||
		len(member.ByProject) != 1 || member.ByProject[0].Key != projectHash ||
		len(member.BySession) != 1 || member.BySession[0].Key != sessionHash ||
		len(member.ByOwner) != 1 || member.ByOwner[0].OwnerID != owner.Id ||
		member.ByOwner[0].Email != owner.GetString("email") || member.ByOwner[0].TeamGroup != owner.GetString("team_group") ||
		len(member.Filters.Owners) != 1 || len(member.ByDevice) != 1 || len(member.Filters.Devices) != 1 ||
		member.ByDevice[0].OwnerName != owner.GetString("name") || member.Filters.Devices[0].AgentVersion != "fixture-agent" {
		t.Fatalf("authenticated export missing fixture data (HTTP %d)", full.Code)
	}
	response := env.doJSON(t, http.MethodGet, path, "", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("guest JSON export status=%d", response.Code)
	}
	var exported protocol.AnalyticsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &exported); err != nil {
		t.Fatal(err)
	}
	if exported.KPI.TotalTokens != 42 || len(exported.ByOwner) != 1 || len(exported.ByDevice) != 1 || len(exported.Filters.Devices) != 1 || len(exported.Filters.Owners) != 0 {
		t.Fatal("guest export lost aggregates or retained owner filters")
	}
	if len(exported.ByProject) != 0 || len(exported.BySession) != 0 || exported.Detail != nil {
		t.Fatal("guest export included project or session details")
	}
	for _, value := range []string{projectHash, sessionHash, owner.Id, owner.GetString("name"), owner.GetString("email"), owner.GetString("team_group")} {
		if strings.Contains(response.Body.String(), value) {
			t.Fatal("guest JSON contains a private identifier")
		}
	}
	summary := exported.ByOwner[0]
	if summary.TotalTokens != 42 || summary.DeviceCount != 1 {
		t.Fatal("guest export lost member usage or device count")
	}
	if summary.OwnerID != "" || summary.Email != "" || summary.TeamGroup != "" || summary.OwnerName != "Member" {
		t.Fatal("guest export owner fields were not redacted")
	}
	for _, deviceSummary := range append(exported.ByDevice, exported.Filters.Devices...) {
		if deviceSummary.DeviceID != device.DeviceID || deviceSummary.TotalTokens != 42 {
			t.Fatal("guest export lost device usage")
		}
		if deviceSummary.OS != "" || deviceSummary.Arch != "" || deviceSummary.AgentVersion != "" || deviceSummary.Owner != "" || deviceSummary.OwnerName != "" || deviceSummary.DeployMode != "" || deviceSummary.CanSelfUpdate || deviceSummary.DesiredVersion != "" || deviceSummary.UpdateStatus != "" || deviceSummary.UpdateError != "" || deviceSummary.HealthSummary != nil {
			t.Fatal("guest export device fields were not redacted")
		}
	}
}
