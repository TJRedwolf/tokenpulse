package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/core"
)

func handleAnalyticsExport(pricingSvc *pricing.Service, updatesSvc *updates.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		format, ok := parseAnalyticsExportFormat(e.Request.URL.Query().Get("format"))
		if !ok {
			return e.BadRequestError("Unsupported export format (supported: csv, json).", nil)
		}

		resp, statusCode, errMsg, err := computeAnalytics(e, pricingSvc, updatesSvc, true)
		if err != nil {
			switch statusCode {
			case http.StatusBadRequest:
				return e.BadRequestError(errMsg, err)
			case http.StatusUnauthorized:
				return e.UnauthorizedError(errMsg, err)
			default:
				return e.InternalServerError(errMsg, err)
			}
		}

		isGuest := auth.IsGuest(e)
		if isGuest {
			redactGuestAnalyticsExport(&resp)
		}
		isAuthenticatedUser := !isGuest && e.Auth != nil
		var projectAliases map[string]string
		aliasCounts := make(map[string]int)
		if isAuthenticatedUser && len(resp.ByProject) > 0 {
			userRec := e.Auth
			if cachedUser, ok := e.Get("tp_export_user").(*core.Record); ok && cachedUser != nil {
				userRec = cachedUser
			} else if e.Auth.Collection() != nil && e.Auth.Collection().Name == "users" {
				if refreshed, err := e.App.FindRecordById("users", e.Auth.Id); err == nil && refreshed != nil {
					userRec = refreshed
				}
			}
			projectAliases = readUserProjectAliases(userRec)
			for i := range resp.ByProject {
				if alias, ok := projectAliases[resp.ByProject[i].Key]; ok && alias != "" {
					resp.ByProject[i].Label = alias
					aliasCounts[alias]++
				}
			}
		}

		contentDisposition, ok := exportContentDisposition(format, time.Now().UTC())
		if !ok {
			return e.BadRequestError("Unsupported export format (supported: csv, json).", nil)
		}

		switch format {
		case "json":
			data, err := json.MarshalIndent(resp, "", "  ")
			if err != nil {
				return e.InternalServerError("Failed to marshal export JSON.", err)
			}
			e.Response.Header().Set("Content-Disposition", contentDisposition)
			return e.Blob(http.StatusOK, "application/json; charset=utf-8", data)

		case "csv":
			var buf bytes.Buffer
			// UTF-8 BOM for seamless Excel compatibility.
			buf.Write([]byte{0xEF, 0xBB, 0xBF})
			cw := csv.NewWriter(&buf)

			_ = cw.Write([]string{
				"section", "key", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "total_tokens", "cost_usd", "records",
			})
			finish := func() error {
				cw.Flush()
				if err := cw.Error(); err != nil {
					return e.InternalServerError("Failed to generate CSV report.", err)
				}
				e.Response.Header().Set("Content-Disposition", contentDisposition)
				return e.Blob(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
			}
			if resp.Detail != nil && resp.Detail.Archived && !resp.Period.Approximate {
				if resp.KPI.RecordCount == 0 {
					_ = cw.Write([]string{"detail", "unavailable", "", "", "", "", "", "", ""})
					return finish()
				}
				_ = cw.Write([]string{"detail", "partial", "", "", "", "", "", "", ""})
			}
			coverage := resp.PricingCoverage
			if coverage != nil {
				for _, part := range []struct {
					source string
					tokens int64
				}{
					{"reported", coverage.ReportedTokens}, {"estimated", coverage.EstimatedTokens},
					{"unpriced", coverage.UnpricedTokens}, {"archived", coverage.ArchivedTokens},
				} {
					if part.tokens > 0 {
						_ = cw.Write([]string{"pricing", part.source, "", "", "", "", strconv.FormatInt(part.tokens, 10), "", ""})
					}
				}
			}
			formatCost := func(amount float64, unavailable bool) string {
				if unavailable {
					return ""
				}
				return fmt.Sprintf("%.6f", amount)
			}
			unknownTotal := resp.KPI.CostUnavailable
			_ = cw.Write([]string{
				"kpi", "total",
				strconv.FormatInt(resp.KPI.InputTokens, 10),
				strconv.FormatInt(resp.KPI.OutputTokens, 10),
				strconv.FormatInt(resp.KPI.CacheReadTokens, 10),
				strconv.FormatInt(resp.KPI.CacheWriteTokens, 10),
				strconv.FormatInt(resp.KPI.TotalTokens, 10),
				formatCost(resp.KPI.TotalCostUSD, unknownTotal),
				strconv.FormatInt(resp.KPI.RecordCount, 10),
			})
			for _, item := range resp.ByModel {
				_ = cw.Write([]string{
					"model", sanitizeCSVCell(item.Key),
					strconv.FormatInt(item.InputTokens, 10),
					strconv.FormatInt(item.OutputTokens, 10),
					strconv.FormatInt(item.CacheReadTokens, 10),
					strconv.FormatInt(item.CacheWriteTokens, 10),
					strconv.FormatInt(item.TotalTokens, 10),
					formatCost(item.CostUSD, item.CostUnavailable),
					strconv.FormatInt(item.RecordCount, 10),
				})
			}
			for _, item := range resp.ByTool {
				_ = cw.Write([]string{
					"tool", sanitizeCSVCell(item.Key),
					strconv.FormatInt(item.InputTokens, 10),
					strconv.FormatInt(item.OutputTokens, 10),
					strconv.FormatInt(item.CacheReadTokens, 10),
					strconv.FormatInt(item.CacheWriteTokens, 10),
					strconv.FormatInt(item.TotalTokens, 10),
					formatCost(item.CostUSD, item.CostUnavailable),
					strconv.FormatInt(item.RecordCount, 10),
				})
			}
			if isAuthenticatedUser {
				for _, item := range resp.ByProject {
					label := item.Label
					if alias, ok := projectAliases[item.Key]; ok && alias != "" {
						if aliasCounts[alias] > 1 && len(item.Key) >= 8 {
							label = fmt.Sprintf("%s (%s)", alias, item.Key[:8])
						} else {
							label = alias
						}
					} else if label == "" {
						if item.Key == "unknown" || len(item.Key) < 8 {
							label = item.Key
						} else {
							label = "proj:" + item.Key[:8]
						}
					}
					_ = cw.Write([]string{
						"project", sanitizeCSVCell(label),
						strconv.FormatInt(item.InputTokens, 10),
						strconv.FormatInt(item.OutputTokens, 10),
						strconv.FormatInt(item.CacheReadTokens, 10),
						strconv.FormatInt(item.CacheWriteTokens, 10),
						strconv.FormatInt(item.TotalTokens, 10),
						formatCost(item.CostUSD, item.CostUnavailable),
						strconv.FormatInt(item.RecordCount, 10),
					})
				}
			}
			for _, dev := range resp.ByDevice {
				_ = cw.Write([]string{
					"device", sanitizeCSVCell(dev.DeviceName),
					"", "", "", "",
					strconv.FormatInt(dev.TotalTokens, 10),
					formatCost(dev.CostUSD, dev.CostUnavailable),
					"",
				})
			}
			for _, pt := range resp.Timeseries {
				_ = cw.Write([]string{
					"timeseries", sanitizeCSVCell(pt.Timestamp),
					strconv.FormatInt(pt.InputTokens, 10),
					strconv.FormatInt(pt.OutputTokens, 10),
					strconv.FormatInt(pt.CacheReadTokens, 10),
					strconv.FormatInt(pt.CacheWriteTokens, 10),
					strconv.FormatInt(pt.TotalTokens, 10),
					formatCost(pt.CostUSD, pt.CostUnavailable),
					"",
				})
			}
			return finish()

		default:
			return e.BadRequestError("Unsupported export format (supported: csv, json).", nil)
		}
	}
}

func parseAnalyticsExportFormat(raw string) (string, bool) {
	format := strings.ToLower(strings.TrimSpace(raw))
	if format == "" {
		return "csv", true
	}
	if format != "csv" && format != "json" {
		return "", false
	}
	return format, true
}

func exportContentDisposition(format string, stamp time.Time) (string, bool) {
	if format != "csv" && format != "json" {
		return "", false
	}
	filename := "tokenpulse-report-" + stamp.UTC().Format(time.DateOnly) + "." + format
	return fmt.Sprintf(`attachment; filename="%s"`, filename), true
}

func redactGuestAnalyticsExport(resp *protocol.AnalyticsResponse) {
	resp.ByProject = nil
	resp.BySession = nil
	for i := range resp.ByOwner {
		resp.ByOwner[i].OwnerID = ""
		resp.ByOwner[i].OwnerName = "Member"
		resp.ByOwner[i].Email = ""
		resp.ByOwner[i].TeamGroup = ""
	}
	resp.Filters.Owners = []protocol.OwnerFilterOption{}
	redactDevice := func(device *protocol.DeviceSummary) {
		device.OS = ""
		device.OSDistro = ""
		device.Arch = ""
		device.AgentVersion = ""
		device.Owner = ""
		device.OwnerName = ""
		device.DeployMode = ""
		device.CanSelfUpdate = false
		device.DesiredVersion = ""
		device.UpdateStatus = ""
		device.UpdateError = ""
		device.HealthSummary = nil
	}
	for i := range resp.ByDevice {
		redactDevice(&resp.ByDevice[i])
	}
	for i := range resp.Filters.Devices {
		redactDevice(&resp.Filters.Devices[i])
	}
}

func isCSVFormulaTrigger(r rune) bool {
	switch r {
	case '=', '+', '-', '@':
		return true
	default:
		return false
	}
}

func firstRune(s string) rune {
	for _, r := range s {
		return r
	}
	return 0
}

// sanitizeCSVCell prefixes spreadsheet formula triggers (=, +, -, @, tab, CR, LF,
// or leading whitespace followed by a formula trigger) with a single quote.
func sanitizeCSVCell(s string) string {
	if s == "" {
		return ""
	}
	first := firstRune(s)
	if isCSVFormulaTrigger(first) || first == '\t' || first == '\r' || first == '\n' {
		return "'" + s
	}
	trimmed := strings.TrimLeftFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\uFEFF'
	})
	if trimmed != s && isCSVFormulaTrigger(firstRune(trimmed)) {
		return "'" + s
	}
	return s
}
