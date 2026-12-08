package receiver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const maxBodyBytes = 4 << 20 // 4 MiB

// Receiver is an optional local passive HTTP server for OTLP metrics and webhook hooks.
type Receiver struct {
	listenAddr string
	deviceID   string
	onRecords  func([]protocol.UsageRecordDTO)
	seq        atomic.Uint64
}

// New creates a new passive HTTP Receiver.
func New(listenAddr, deviceID string, onRecords func([]protocol.UsageRecordDTO)) *Receiver {
	if deviceID == "" {
		deviceID = "local"
	}
	return &Receiver{
		listenAddr: listenAddr,
		deviceID:   deviceID,
		onRecords:  onRecords,
	}
}

// Handler returns the HTTP handler for /v1/metrics and /hook.
func (r *Receiver) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/metrics", r.handleOTLPMetrics)
	mux.HandleFunc("/hook", r.handleHook)
	return mux
}

// Start runs the HTTP server until ctx is cancelled.
func (r *Receiver) Start(ctx context.Context) error {
	srv := &http.Server{
		Addr:              r.listenAddr,
		Handler:           r.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

type hookPayload struct {
	Tool             string `json:"tool"`
	Model            string `json:"model"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	SessionID        string `json:"session_id"`
	MessageID        string `json:"message_id"`
	ProjectPath      string `json:"project_path"`
	RecordedAt       string `json:"recorded_at"`
}

func (r *Receiver) handleHook(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, maxBodyBytes))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	var p hookPayload
	if err := json.Unmarshal(body, &p); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}

	tool := strings.TrimSpace(p.Tool)
	if tool == "" {
		tool = protocol.ToolHook
	}
	model := strings.TrimSpace(p.Model)
	if model == "" {
		writeJSONError(w, http.StatusBadRequest, "model is required")
		return
	}
	if p.InputTokens < 0 || p.OutputTokens < 0 || p.CacheReadTokens < 0 || p.CacheWriteTokens < 0 {
		writeJSONError(w, http.StatusBadRequest, "token counts must be non-negative")
		return
	}

	msgID := strings.TrimSpace(p.MessageID)
	if msgID == "" {
		msgID = fmt.Sprintf("hook-%d-%d", time.Now().UnixNano(), r.seq.Add(1))
	}

	ts := time.Now().UTC()
	if strings.TrimSpace(p.RecordedAt) != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(p.RecordedAt)); err == nil {
			ts = parsed.UTC()
		}
	}

	rec := protocol.UsageRecordDTO{
		DedupKey:         protocol.MakeDedupKey(r.deviceID, tool, p.SessionID, msgID),
		Tool:             clampLen(tool, protocol.MaxToolLen),
		Model:            clampLen(model, protocol.MaxModelLen),
		InputTokens:      p.InputTokens,
		OutputTokens:     p.OutputTokens,
		CacheReadTokens:  p.CacheReadTokens,
		CacheWriteTokens: p.CacheWriteTokens,
		ProjectHash:      protocol.HashOneWay(p.ProjectPath),
		SessionHash:      protocol.HashOneWay(p.SessionID),
		RecordedAt:       ts,
	}

	if r.onRecords != nil {
		r.onRecords([]protocol.UsageRecordDTO{rec})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accepted": 1})
}

type otlpExportRequest struct {
	ResourceMetrics []struct {
		Resource struct {
			Attributes []otlpAttribute `json:"attributes"`
		} `json:"resource"`
		ScopeMetrics []struct {
			Metrics []struct {
				Name  string           `json:"name"`
				Sum   *otlpMetricData  `json:"sum"`
				Gauge *otlpMetricData  `json:"gauge"`
			} `json:"metrics"`
		} `json:"scopeMetrics"`
	} `json:"resourceMetrics"`
}

type otlpMetricData struct {
	DataPoints []otlpDataPoint `json:"dataPoints"`
}

type otlpDataPoint struct {
	TimeUnixNano any             `json:"timeUnixNano"`
	AsInt        any             `json:"asInt"`
	AsDouble     *float64        `json:"asDouble"`
	Attributes   []otlpAttribute `json:"attributes"`
}

type otlpAttribute struct {
	Key   string `json:"key"`
	Value struct {
		StringValue string `json:"stringValue"`
		IntValue    any    `json:"intValue"`
	} `json:"value"`
}

func (r *Receiver) handleOTLPMetrics(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, maxBodyBytes))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	var payload otlpExportRequest
	if err := json.Unmarshal(body, &payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid otlp json")
		return
	}

	type aggKey struct {
		tool      string
		model     string
		sessionID string
		project   string
		tsNano    int64
	}
	type aggVal struct {
		in, out, cacheRead, cacheWrite int64
	}
	grouped := make(map[aggKey]*aggVal)
	var order []aggKey

	for _, rm := range payload.ResourceMetrics {
		resAttrs := attrsToMap(rm.Resource.Attributes)
		resTool := firstNonEmpty(resAttrs["gen_ai.system"], resAttrs["service.name"], protocol.ToolOTLP)

		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if !strings.Contains(strings.ToLower(m.Name), "token") {
					continue
				}
				var dps []otlpDataPoint
				if m.Sum != nil {
					dps = append(dps, m.Sum.DataPoints...)
				}
				if m.Gauge != nil {
					dps = append(dps, m.Gauge.DataPoints...)
				}

				for _, dp := range dps {
					val := extractDataPointInt64(dp)
					if val <= 0 {
						continue
					}
					attrs := attrsToMap(dp.Attributes)
					model := firstNonEmpty(attrs["gen_ai.request.model"], attrs["gen_ai.response.model"], attrs["model"])
					if model == "" {
						continue
					}
					tool := firstNonEmpty(attrs["tool"], attrs["gen_ai.system"], resTool)
					sessionID := firstNonEmpty(attrs["session.id"], attrs["session_id"])
					projectPath := firstNonEmpty(attrs["project.path"], attrs["cwd"])
					tsNano := parseNano(dp.TimeUnixNano)

					key := aggKey{
						tool:      tool,
						model:     model,
						sessionID: sessionID,
						project:   projectPath,
						tsNano:    tsNano,
					}
					agg, ok := grouped[key]
					if !ok {
						agg = &aggVal{}
						grouped[key] = agg
						order = append(order, key)
					}

					tokenType := strings.ToLower(firstNonEmpty(attrs["gen_ai.token.type"], attrs["token_type"], attrs["type"]))
					switch tokenType {
					case "output", "completion", "candidates":
						agg.out += val
					case "cache_read", "cached", "cache_read_input_tokens":
						agg.cacheRead += val
					case "cache_creation", "cache_write", "cache_creation_input_tokens":
						agg.cacheWrite += val
					default:
						agg.in += val
					}
				}
			}
		}
	}

	var records []protocol.UsageRecordDTO
	for i, k := range order {
		agg := grouped[k]
		ts := time.Now().UTC()
		if k.tsNano > 0 {
			ts = time.Unix(0, k.tsNano).UTC()
		}
		msgID := fmt.Sprintf("otlp-%d-%d-%d", k.tsNano, i, r.seq.Add(1))
		records = append(records, protocol.UsageRecordDTO{
			DedupKey:         protocol.MakeDedupKey(r.deviceID, k.tool, k.sessionID, msgID),
			Tool:             clampLen(k.tool, protocol.MaxToolLen),
			Model:            clampLen(k.model, protocol.MaxModelLen),
			InputTokens:      agg.in,
			OutputTokens:     agg.out,
			CacheReadTokens:  agg.cacheRead,
			CacheWriteTokens: agg.cacheWrite,
			ProjectHash:      protocol.HashOneWay(k.project),
			SessionHash:      protocol.HashOneWay(k.sessionID),
			RecordedAt:       ts,
		})
	}

	if len(records) > 0 && r.onRecords != nil {
		r.onRecords(records)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accepted": len(records)})
}

func attrsToMap(attrs []otlpAttribute) map[string]string {
	out := make(map[string]string, len(attrs))
	for _, a := range attrs {
		if a.Value.StringValue != "" {
			out[a.Key] = a.Value.StringValue
		} else if a.Value.IntValue != nil {
			out[a.Key] = fmt.Sprintf("%v", a.Value.IntValue)
		}
	}
	return out
}

func extractDataPointInt64(dp otlpDataPoint) int64 {
	switch v := dp.AsInt.(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case string:
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	if dp.AsDouble != nil {
		return int64(*dp.AsDouble)
	}
	return 0
}

func parseNano(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case string:
		if parsed, err := strconv.ParseInt(n, 10, 64); err == nil {
			return parsed
		}
	}
	return 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func clampLen(s string, max int) string {
	if len(s) > max {
		return s[:max]
	}
	return s
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}
