package receiver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	maxBodyBytes         = 4 << 20 // 4 MiB
	maxCumulativeEntries = 10000
	otlpTempUnspecified  = 0
	otlpTempDelta        = 1
	otlpTempCumulative   = 2
)

// Receiver is an optional local passive HTTP server for OTLP metrics and webhook hooks.
type Receiver struct {
	listenAddr string
	deviceID   string
	onRecords  func([]protocol.UsageRecordDTO)
	seq        atomic.Uint64

	cumMu    sync.Mutex
	cumState map[string]store.TokenWatermark
	store    *store.Store
	onQueued func()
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
		cumState:   make(map[string]store.TokenWatermark),
	}
}

// NewPersistent commits incoming records and cumulative watermarks together before acknowledging them.
func NewPersistent(listenAddr string, st *store.Store, onQueued func()) *Receiver {
	r := New(listenAddr, st.DeviceID(), nil)
	r.store, r.onQueued = st, onQueued
	return r
}

func (r *Receiver) accept(w http.ResponseWriter, checkpoint *store.Checkpoint, records []protocol.UsageRecordDTO) {
	if r.store != nil {
		if checkpoint != nil {
			checkpoint.Commit(records)
		} else {
			r.store.Enqueue(records)
		}
		if r.store.Dirty() {
			if err := r.store.Save(); err != nil {
				writeJSONError(w, http.StatusServiceUnavailable, "unable to save received usage")
				return
			}
		}
		if r.onQueued != nil && r.store.QueueLen() > 0 {
			r.onQueued()
		}
	} else if len(records) > 0 && r.onRecords != nil {
		r.onRecords(records)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accepted": len(records)})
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
	if !isLoopbackListenAddr(r.listenAddr) {
		log.Printf("WARNING: passive receiver binding to non-loopback address %q; /hook and /v1/metrics are unauthenticated", r.listenAddr)
	}

	srv := &http.Server{
		Addr:              r.listenAddr,
		Handler:           r.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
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
	body, tooLarge, err := readLimitedBody(req.Body, maxBodyBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	if tooLarge {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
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
	if p.InputTokens == 0 && p.OutputTokens == 0 && p.CacheReadTokens == 0 && p.CacheWriteTokens == 0 {
		writeJSONError(w, http.StatusBadRequest, "at least one token count must be positive")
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
		Tool:             clampUTF8Bytes(tool, protocol.MaxToolLen),
		Model:            clampUTF8Bytes(model, protocol.MaxModelLen),
		InputTokens:      p.InputTokens,
		OutputTokens:     p.OutputTokens,
		CacheReadTokens:  p.CacheReadTokens,
		CacheWriteTokens: p.CacheWriteTokens,
		ProjectHash:      protocol.HashOneWay(p.ProjectPath),
		SessionHash:      protocol.HashOneWay(p.SessionID),
		RecordedAt:       ts,
	}
	if err := protocol.ValidateUsageRecord(rec); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	r.accept(w, nil, []protocol.UsageRecordDTO{rec})
}

type otlpExportRequest struct {
	ResourceMetrics []struct {
		Resource struct {
			Attributes []otlpAttribute `json:"attributes"`
		} `json:"resource"`
		ScopeMetrics []struct {
			Metrics []struct {
				Name  string          `json:"name"`
				Sum   *otlpMetricData `json:"sum"`
				Gauge *otlpMetricData `json:"gauge"`
			} `json:"metrics"`
		} `json:"scopeMetrics"`
	} `json:"resourceMetrics"`
}

type otlpMetricData struct {
	DataPoints             []otlpDataPoint `json:"dataPoints"`
	AggregationTemporality int             `json:"aggregationTemporality"`
}

type otlpDataPoint struct {
	StartTimeUnixNano any             `json:"startTimeUnixNano"`
	TimeUnixNano      any             `json:"timeUnixNano"`
	AsInt             any             `json:"asInt"`
	AsDouble          *float64        `json:"asDouble"`
	Attributes        []otlpAttribute `json:"attributes"`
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
	body, tooLarge, err := readLimitedBody(req.Body, maxBodyBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	if tooLarge {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	var payload otlpExportRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid otlp json")
		return
	}

	// Serialize the read/compute/commit cycle across concurrent OTLP requests.
	r.cumMu.Lock()
	defer r.cumMu.Unlock()
	var checkpoint *store.Checkpoint
	if r.store != nil {
		checkpoint = r.store.BeginCollection("otlp", store.ToolRoots)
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
				type metricSeries struct {
					dps         []otlpDataPoint
					temporality int
				}
				var seriesList []metricSeries
				if m.Sum != nil {
					seriesList = append(seriesList, metricSeries{
						dps:         m.Sum.DataPoints,
						temporality: m.Sum.AggregationTemporality,
					})
				}
				if m.Gauge != nil {
					seriesList = append(seriesList, metricSeries{
						dps:         m.Gauge.DataPoints,
						temporality: otlpTempDelta,
					})
				}

				for _, series := range seriesList {
					for _, dp := range series.dps {
						val := extractDataPointInt64(dp)
						if val < 0 || (val == 0 && series.temporality != otlpTempCumulative) {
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

						tokenType := strings.ToLower(firstNonEmpty(attrs["gen_ai.token.type"], attrs["token_type"], attrs["type"]))
						bucket := normalizeTokenBucket(tokenType)

						if series.temporality == otlpTempCumulative {
							stream, _ := json.Marshal([]string{resAttrs["service.instance.id"], m.Name, tool, model, sessionID, projectPath, bucket, strconv.FormatInt(parseNano(dp.StartTimeUnixNano), 10)})
							key := "otlp:" + protocol.HashOneWay(string(stream))
							val = r.applyCumulativeDelta(checkpoint, key, val, tsNano)
							if val <= 0 {
								continue
							}
						}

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

						switch bucket {
						case "output":
							agg.out += val
						case "cache_read":
							agg.cacheRead += val
						case "cache_write":
							agg.cacheWrite += val
						default:
							agg.in += val
						}
					}
				}
			}
		}
	}

	var records []protocol.UsageRecordDTO
	for _, k := range order {
		agg := grouped[k]
		ts := time.Now().UTC()
		projectHash := protocol.HashOneWay(k.project)
		var msgID string
		if k.tsNano > 0 {
			ts = time.Unix(0, k.tsNano).UTC()
			msgID = fmt.Sprintf("otlp|%d|%s|%s", k.tsNano, k.model, projectHash)
		} else {
			msgID = fmt.Sprintf("otlp|0|%s|%s|%d", k.model, projectHash, r.seq.Add(1))
		}
		rec := protocol.UsageRecordDTO{
			DedupKey:         protocol.MakeDedupKey(r.deviceID, k.tool, k.sessionID, msgID),
			Tool:             clampUTF8Bytes(k.tool, protocol.MaxToolLen),
			Model:            clampUTF8Bytes(k.model, protocol.MaxModelLen),
			InputTokens:      agg.in,
			OutputTokens:     agg.out,
			CacheReadTokens:  agg.cacheRead,
			CacheWriteTokens: agg.cacheWrite,
			ProjectHash:      projectHash,
			SessionHash:      protocol.HashOneWay(k.sessionID),
			RecordedAt:       ts,
		}
		if err := protocol.ValidateUsageRecord(rec); err != nil {
			continue
		}
		records = append(records, rec)
	}

	r.accept(w, checkpoint, records)
}

func (r *Receiver) applyCumulativeDelta(checkpoint *store.Checkpoint, key string, val, ts int64) int64 {
	prev, exists := r.cumState[key]
	if checkpoint != nil {
		prev, exists = checkpoint.GetWatermark(key)
	}
	if exists && ts > 0 && ts <= prev.SampleUnixNano {
		return 0
	}
	wm := store.TokenWatermark{Total: val, SampleUnixNano: ts}
	if checkpoint != nil {
		checkpoint.SetWatermark(key, wm)
	} else {
		if !exists && len(r.cumState) >= maxCumulativeEntries {
			for k := range r.cumState {
				delete(r.cumState, k)
				break
			}
		}
		r.cumState[key] = wm
	}
	if !exists || val < prev.Total {
		return val
	}
	return val - prev.Total
}

func normalizeTokenBucket(tokenType string) string {
	switch tokenType {
	case "output", "completion", "candidates":
		return "output"
	case "cache_read", "cached", "cache_read_input_tokens":
		return "cache_read"
	case "cache_creation", "cache_write", "cache_creation_input_tokens":
		return "cache_write"
	default:
		return "input"
	}
}

func readLimitedBody(r io.Reader, maxBytes int64) ([]byte, bool, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(body)) > maxBytes {
		return nil, true, nil
	}
	return body, false, nil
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
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		if f, err := v.Float64(); err == nil {
			return int64(f)
		}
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
	case json.Number:
		if parsed, err := n.Int64(); err == nil {
			return parsed
		}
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

func clampUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for n < len(s) {
		_, size := utf8.DecodeRuneInString(s[n:])
		if n+size > maxBytes {
			break
		}
		n += size
	}
	return s[:n]
}

func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}
