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

	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/pocketbase/pocketbase/core"
)

func handleAnalyticsExport(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		resp, statusCode, errMsg, err := computeAnalytics(e, pricingSvc, true)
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

		format := strings.ToLower(strings.TrimSpace(e.Request.URL.Query().Get("format")))
		if format == "" {
			format = "csv"
		}
		stamp := time.Now().UTC().Format("2006-01-02")

		switch format {
		case "json":
			data, err := json.MarshalIndent(resp, "", "  ")
			if err != nil {
				return e.InternalServerError("Failed to marshal export JSON.", err)
			}
			e.Response.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="tokenpulse-report-%s.json"`, stamp))
			e.Response.Header().Set("Cache-Control", "no-store")
			return e.Blob(http.StatusOK, "application/json; charset=utf-8", data)

		case "csv":
			var buf bytes.Buffer
			// UTF-8 BOM for seamless Excel compatibility.
			buf.Write([]byte{0xEF, 0xBB, 0xBF})
			cw := csv.NewWriter(&buf)

			_ = cw.Write([]string{
				"section", "key", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "total_tokens", "cost_usd", "records",
			})
			_ = cw.Write([]string{
				"kpi", "total",
				strconv.FormatInt(resp.KPI.InputTokens, 10),
				strconv.FormatInt(resp.KPI.OutputTokens, 10),
				strconv.FormatInt(resp.KPI.CacheReadTokens, 10),
				strconv.FormatInt(resp.KPI.CacheWriteTokens, 10),
				strconv.FormatInt(resp.KPI.TotalTokens, 10),
				fmt.Sprintf("%.6f", resp.KPI.TotalCostUSD),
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
					fmt.Sprintf("%.6f", item.CostUSD),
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
					fmt.Sprintf("%.6f", item.CostUSD),
					strconv.FormatInt(item.RecordCount, 10),
				})
			}
			for _, dev := range resp.ByDevice {
				_ = cw.Write([]string{
					"device", sanitizeCSVCell(dev.DeviceName),
					"", "", "", "",
					strconv.FormatInt(dev.TotalTokens, 10),
					fmt.Sprintf("%.6f", dev.CostUSD),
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
					fmt.Sprintf("%.6f", pt.CostUSD),
					"",
				})
			}
			cw.Flush()
			if err := cw.Error(); err != nil {
				return e.InternalServerError("Failed to generate CSV report.", err)
			}
			e.Response.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="tokenpulse-report-%s.csv"`, stamp))
			e.Response.Header().Set("Cache-Control", "no-store")
			return e.Blob(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())

		default:
			return e.BadRequestError("Unsupported export format (supported: csv, json).", nil)
		}
	}
}

// sanitizeCSVCell prefixes spreadsheet formula triggers (=, +, -, @, tab, CR) with a single quote.
func sanitizeCSVCell(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}
