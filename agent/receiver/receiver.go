package receiver

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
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

// Receiver is an optional local passive HTTP server for OTLP metrics/traces/logs and webhook hooks.
type Receiver struct {
	listenAddr string
	deviceID   string
	authToken  string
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

// SetAuthToken configures an optional shared Bearer/header token required for /hook and /v1/* endpoints.
func (r *Receiver) SetAuthToken(token string) {
	r.authToken = strings.TrimSpace(token)
}

func (r *Receiver) authorize(w http.ResponseWriter, req *http.Request) bool {
	if r.authToken == "" {
		return true
	}
	provided := strings.TrimSpace(req.Header.Get("X-TokenPulse-Token"))
	if provided == "" {
		if auth := strings.TrimSpace(req.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			provided = strings.TrimSpace(auth[7:])
		}
	}
	if len(provided) == 0 || subtle.ConstantTimeCompare([]byte(provided), []byte(r.authToken)) != 1 {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return false
	}
	return true
}

func (r *Receiver) stageRecords(checkpoint *store.Checkpoint, records []protocol.UsageRecordDTO) {
	if r.store != nil {
		if checkpoint != nil {
			checkpoint.Commit(records)
		} else {
			r.store.Enqueue(records)
		}
	} else if len(records) > 0 && r.onRecords != nil {
		r.onRecords(records)
	}
}

func (r *Receiver) persistAndAck(w http.ResponseWriter, accepted int) {
	if r.store != nil {
		if r.store.Dirty() {
			if err := r.store.Save(); err != nil {
				writeJSONError(w, http.StatusServiceUnavailable, "unable to save received usage")
				return
			}
		}
		if r.onQueued != nil && r.store.QueueLen() > 0 {
			r.onQueued()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accepted": accepted})
}

func (r *Receiver) accept(w http.ResponseWriter, checkpoint *store.Checkpoint, records []protocol.UsageRecordDTO) {
	r.stageRecords(checkpoint, records)
	r.persistAndAck(w, len(records))
}

// Handler returns the HTTP handler for /healthz, /v1/metrics, /v1/traces, /v1/logs, and /hook.
func (r *Receiver) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("/v1/metrics", r.handleOTLPMetrics)
	mux.HandleFunc("/v1/traces", r.handleOTLPTraces)
	mux.HandleFunc("/v1/logs", r.handleOTLPLogs)
	mux.HandleFunc("/hook", r.handleHook)
	return mux
}

// Start runs the HTTP server until ctx is cancelled.
func (r *Receiver) Start(ctx context.Context) error {
	if !isLoopbackListenAddr(r.listenAddr) && r.authToken == "" {
		log.Printf("WARNING: passive receiver binding to non-loopback address %q without receiver token; configure TOKENPULSE_RECEIVER_TOKEN to require authentication", r.listenAddr)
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
	Tool             string   `json:"tool"`
	Model            string   `json:"model"`
	InputTokens      int64    `json:"input_tokens"`
	OutputTokens     int64    `json:"output_tokens"`
	CacheReadTokens  int64    `json:"cache_read_tokens"`
	CacheWriteTokens int64    `json:"cache_write_tokens"`
	CostUSD          *float64 `json:"cost_usd,omitempty"`
	SessionID        string   `json:"session_id"`
	MessageID        string   `json:"message_id"`
	ProjectPath      string   `json:"project_path"`
	RecordedAt       any      `json:"recorded_at"`
}

func parseFlexibleTimestamp(raw any) time.Time {
	switch v := raw.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return time.Time{}
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05Z", "2006-01-02 15:04:05"} {
			if parsed, err := time.Parse(layout, s); err == nil {
				return parsed.UTC()
			}
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return unixTimestampToTime(n)
		}
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return unixTimestampToTime(n)
		}
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
			return unixTimestampToTime(int64(v))
		}
	case int64:
		return unixTimestampToTime(v)
	}
	return time.Time{}
}

func unixTimestampToTime(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	switch {
	case n > 1e16:
		return time.Unix(0, n).UTC()
	case n > 1e13:
		return time.UnixMicro(n).UTC()
	case n > 1e11:
		return time.UnixMilli(n).UTC()
	default:
		return time.Unix(n, 0).UTC()
	}
}

func (r *Receiver) hookPayloadToRecord(p hookPayload) (protocol.UsageRecordDTO, error) {
	tool := strings.TrimSpace(p.Tool)
	if tool == "" {
		tool = protocol.ToolHook
	}
	model := strings.TrimSpace(p.Model)
	if model == "" {
		return protocol.UsageRecordDTO{}, errors.New("model is required")
	}
	if p.InputTokens < 0 || p.OutputTokens < 0 || p.CacheReadTokens < 0 || p.CacheWriteTokens < 0 {
		return protocol.UsageRecordDTO{}, errors.New("token counts must be non-negative")
	}
	if p.InputTokens == 0 && p.OutputTokens == 0 && p.CacheReadTokens == 0 && p.CacheWriteTokens == 0 {
		return protocol.UsageRecordDTO{}, errors.New("at least one token count must be positive")
	}
	var costPtr *float64
	if p.CostUSD != nil {
		c := *p.CostUSD
		if math.IsNaN(c) || math.IsInf(c, 0) || c < 0 {
			return protocol.UsageRecordDTO{}, errors.New("cost_usd must be finite and non-negative")
		}
		costPtr = &c
	}

	msgID := strings.TrimSpace(p.MessageID)
	if msgID == "" {
		msgID = fmt.Sprintf("hook-%d-%d", time.Now().UnixNano(), r.seq.Add(1))
	}

	ts := parseFlexibleTimestamp(p.RecordedAt)
	if ts.IsZero() {
		ts = time.Now().UTC()
	}

	rec := protocol.UsageRecordDTO{
		DedupKey:         protocol.MakeDedupKey(r.deviceID, tool, p.SessionID, msgID),
		Tool:             clampUTF8Bytes(tool, protocol.MaxToolLen),
		Model:            clampUTF8Bytes(model, protocol.MaxModelLen),
		InputTokens:      p.InputTokens,
		OutputTokens:     p.OutputTokens,
		CacheReadTokens:  p.CacheReadTokens,
		CacheWriteTokens: p.CacheWriteTokens,
		CostUSD:          costPtr,
		ProjectHash:      protocol.HashOneWay(p.ProjectPath),
		SessionHash:      protocol.HashOneWay(p.SessionID),
		RecordedAt:       ts,
	}
	if err := protocol.ValidateUsageRecord(rec); err != nil {
		return protocol.UsageRecordDTO{}, err
	}
	return rec, nil
}

func (r *Receiver) handleHook(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !r.authorize(w, req) {
		return
	}
	body, tooLarge, err := readRequestBody(req, maxBodyBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	if tooLarge {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}

	var payloads []hookPayload
	if trimmed[0] == '[' {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&payloads); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid json")
			return
		}
		if len(payloads) > 1000 {
			writeJSONError(w, http.StatusBadRequest, "batch size exceeds 1000 records")
			return
		}
	} else {
		var p hookPayload
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&p); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid json")
			return
		}
		payloads = []hookPayload{p}
	}

	records := make([]protocol.UsageRecordDTO, 0, len(payloads))
	for _, p := range payloads {
		rec, err := r.hookPayloadToRecord(p)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		records = append(records, rec)
	}

	r.accept(w, nil, records)
}

type otlpTemporality int

func (t *otlpTemporality) UnmarshalJSON(data []byte) error {
	var n int
	if err := json.Unmarshal(data, &n); err == nil {
		*t = otlpTemporality(n)
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		switch strings.ToUpper(strings.TrimSpace(s)) {
		case "", "0", "AGGREGATION_TEMPORALITY_UNSPECIFIED", "UNSPECIFIED":
			*t = otlpTempUnspecified
		case "1", "AGGREGATION_TEMPORALITY_DELTA", "DELTA":
			*t = otlpTempDelta
		case "2", "AGGREGATION_TEMPORALITY_CUMULATIVE", "CUMULATIVE":
			*t = otlpTempCumulative
		default:
			*t = otlpTempUnspecified
		}
		return nil
	}
	return errors.New("invalid aggregationTemporality")
}

type otlpExportRequest struct {
	ResourceMetrics []otlpResourceMetrics `json:"resourceMetrics"`
}

type otlpResourceMetrics struct {
	Resource struct {
		Attributes []otlpAttribute `json:"attributes"`
	} `json:"resource"`
	ScopeMetrics []otlpScopeMetrics `json:"scopeMetrics"`
}

type otlpScopeMetrics struct {
	Metrics []otlpMetric `json:"metrics"`
}

type otlpMetric struct {
	Name  string          `json:"name"`
	Sum   *otlpMetricData `json:"sum"`
	Gauge *otlpMetricData `json:"gauge"`
}

type otlpMetricData struct {
	DataPoints             []otlpDataPoint `json:"dataPoints"`
	AggregationTemporality otlpTemporality `json:"aggregationTemporality"`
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
		StringValue string   `json:"stringValue"`
		IntValue    any      `json:"intValue"`
		DoubleValue *float64 `json:"doubleValue"`
	} `json:"value"`
}

func (r *Receiver) handleOTLPMetrics(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !r.authorize(w, req) {
		return
	}
	body, tooLarge, err := readRequestBody(req, maxBodyBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	if tooLarge {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	var payload otlpExportRequest
	ct := strings.ToLower(strings.TrimSpace(req.Header.Get("Content-Type")))
	if strings.Contains(ct, "application/x-protobuf") || strings.Contains(ct, "application/protobuf") {
		payload, err = decodeOTLPMetricsProto(body)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid otlp protobuf")
			return
		}
	} else {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		if err := dec.Decode(&payload); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid otlp json")
			return
		}
	}

	// Pre-extract attribute maps and stream identities outside cumMu so concurrent OTLP requests
	// do not contend on JSON marshaling or SHA-256 hashing while holding the cumulative lock.
	type preparedMetricPoint struct {
		cumulative  bool
		isGauge     bool
		temporality otlpTemporality
		value       int64
		tool        string
		model       string
		sessionID   string
		projectPath string
		bucket      string
		streamKey   string
		tsNano      int64
	}
	var prepared []preparedMetricPoint
	for _, resource := range payload.ResourceMetrics {
		resAttrs := attrsToMap(resource.Resource.Attributes)
		for _, scope := range resource.ScopeMetrics {
			for _, metric := range scope.Metrics {
				if !strings.Contains(strings.ToLower(metric.Name), "token") {
					continue
				}
				for _, series := range []*otlpMetricData{metric.Sum, metric.Gauge} {
					if series == nil {
						continue
					}
					cumulative := series == metric.Sum && series.AggregationTemporality == otlpTempCumulative
					isGauge := series == metric.Gauge
					for _, point := range series.DataPoints {
						value := extractDataPointInt64(point)
						if value < 0 || (value == 0 && !cumulative) {
							continue
						}
						attrs := attrsToMap(point.Attributes)
						model := firstNonEmpty(attrs["gen_ai.request.model"], attrs["gen_ai.response.model"], attrs["model"])
						if model == "" {
							continue
						}
						tool := firstNonEmpty(attrs["tool"], attrs["gen_ai.system"], resAttrs["gen_ai.system"], resAttrs["service.name"], protocol.ToolOTLP)
						sessionID := firstNonEmpty(attrs["session.id"], attrs["session_id"])
						projectPath := firstNonEmpty(attrs["project.path"], attrs["cwd"])
						tokenType := strings.ToLower(firstNonEmpty(attrs["gen_ai.token.type"], attrs["token_type"], attrs["type"]))
						bucket := normalizeTokenBucket(tokenType)
						identity := []string{resAttrs["service.instance.id"], metric.Name, tool, model, sessionID, projectPath, bucket, strconv.FormatInt(parseNano(point.StartTimeUnixNano), 10)}
						if tokenType != "" && tokenType != bucket {
							identity = append(identity, "token_type", tokenType)
						}
						for _, dimension := range []string{"gen_ai.operation.name", "gen_ai.provider.name", "gen_ai.response.model", "gen_ai.system", "service.name"} {
							label := firstNonEmpty(attrs[dimension], resAttrs[dimension])
							if label == "" || (dimension == "gen_ai.response.model" && label == model) || ((dimension == "gen_ai.system" || dimension == "service.name") && label == tool) {
								continue
							}
							identity = append(identity, dimension, label)
						}
						stream, _ := json.Marshal(identity)
						prepared = append(prepared, preparedMetricPoint{
							cumulative:  cumulative,
							isGauge:     isGauge,
							temporality: series.AggregationTemporality,
							value:       value,
							tool:        tool,
							model:       model,
							sessionID:   sessionID,
							projectPath: projectPath,
							bucket:      bucket,
							streamKey:   "otlp:" + protocol.HashOneWay(string(stream)),
							tsNano:      parseNano(point.TimeUnixNano),
						})
					}
				}
			}
		}
	}

	// Hold cumMu only for cumulative delta computation and in-memory checkpoint staging,
	// releasing before disk fsync so concurrent OTLP requests coalesce via Store.Save group commit.
	var records []protocol.UsageRecordDTO
	if len(prepared) > 0 {
		records = make([]protocol.UsageRecordDTO, 0, len(prepared))
		func() {
			r.cumMu.Lock()
			defer r.cumMu.Unlock()
			var checkpoint *store.Checkpoint
			if r.store != nil {
				checkpoint = r.store.BeginCollection("otlp", store.ToolRoots)
			}

			for _, p := range prepared {
				value := p.value
				if p.cumulative {
					value = r.applyCumulativeDelta(checkpoint, p.streamKey, value, p.tsNano)
					if value <= 0 {
						continue
					}
				}
				tsNano := p.tsNano
				messageID := fmt.Sprintf("%s|%t|%d|%d", p.streamKey, p.isGauge, p.temporality, tsNano)
				if tsNano <= 0 {
					tsNano = time.Now().UnixNano()
					messageID = fmt.Sprintf("%s|%d|%d", messageID, tsNano, r.seq.Add(1))
				}
				record := protocol.UsageRecordDTO{
					DedupKey:    protocol.MakeDedupKey(r.deviceID, p.tool, p.sessionID, messageID),
					Tool:        clampUTF8Bytes(p.tool, protocol.MaxToolLen),
					Model:       clampUTF8Bytes(p.model, protocol.MaxModelLen),
					ProjectHash: protocol.HashOneWay(p.projectPath),
					SessionHash: protocol.HashOneWay(p.sessionID),
					RecordedAt:  time.Unix(0, tsNano).UTC(),
				}
				switch p.bucket {
				case "output":
					record.OutputTokens = value
				case "cache_read":
					record.CacheReadTokens = value
				case "cache_write":
					record.CacheWriteTokens = value
				default:
					record.InputTokens = value
				}
				if protocol.ValidateUsageRecord(record) == nil {
					records = append(records, record)
				}
			}
			r.stageRecords(checkpoint, records)
		}()
	}

	r.persistAndAck(w, len(records))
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
	case "output", "completion", "candidates", "reasoning", "thought", "thoughts":
		return "output"
	case "cache_read", "cached", "cacheread", "cache_read_tokens", "cache_read_input_tokens":
		return "cache_read"
	case "cache_creation", "cache_write", "cachecreation", "cachewrite", "cache_creation_tokens", "cache_write_tokens", "cache_creation_input_tokens":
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

var receiverGzipReaderPool sync.Pool

func readRequestBody(req *http.Request, maxBytes int64) ([]byte, bool, error) {
	var reader io.Reader = req.Body
	if strings.EqualFold(strings.TrimSpace(req.Header.Get("Content-Encoding")), "gzip") {
		var gr *gzip.Reader
		if pooled := receiverGzipReaderPool.Get(); pooled != nil {
			gr = pooled.(*gzip.Reader)
			if err := gr.Reset(req.Body); err != nil {
				receiverGzipReaderPool.Put(gr)
				return nil, false, err
			}
		} else {
			var err error
			gr, err = gzip.NewReader(req.Body)
			if err != nil {
				return nil, false, err
			}
		}
		defer func() {
			_ = gr.Close()
			receiverGzipReaderPool.Put(gr)
		}()
		reader = gr
	}
	return readLimitedBody(reader, maxBytes)
}

func (r *Receiver) recordFromOTLPAttributes(resAttrs, itemAttrs map[string]string, fallbackID string, tsNano int64) (protocol.UsageRecordDTO, bool) {
	tool := firstNonEmpty(itemAttrs["tokenpulse.tool"], itemAttrs["tool"], itemAttrs["gen_ai.system"], resAttrs["tokenpulse.tool"], resAttrs["gen_ai.system"], resAttrs["service.name"], protocol.ToolOTLP)
	model := firstNonEmpty(
		itemAttrs["gen_ai.response.model"],
		itemAttrs["gen_ai.request.model"],
		itemAttrs["model"],
		itemAttrs["llm.model"],
	)
	if model == "" {
		return protocol.UsageRecordDTO{}, false
	}

	inTok := parseAttrInt64(itemAttrs, "gen_ai.usage.input_tokens")
	outTok := parseAttrInt64(itemAttrs, "gen_ai.usage.output_tokens", "output_tokens", "completion_tokens")
	cacheRead := parseAttrInt64(itemAttrs, "gen_ai.usage.cache_read.input_tokens", "cache_read_tokens", "cache_read_input_tokens")
	cacheWrite := parseAttrInt64(itemAttrs, "gen_ai.usage.cache_creation.input_tokens", "cache_creation_tokens", "cache_write_tokens", "cache_creation_input_tokens")
	if inTok > 0 {
		inTok = max(max(inTok-cacheRead, 0)-cacheWrite, 0)
	} else {
		inTok = parseAttrInt64(itemAttrs, "input_tokens", "prompt_tokens")
	}
	if inTok <= 0 && outTok <= 0 && cacheRead <= 0 && cacheWrite <= 0 {
		return protocol.UsageRecordDTO{}, false
	}

	var costPtr *float64
	if rawCost := firstNonEmpty(itemAttrs["cost_usd"], itemAttrs["gen_ai.usage.cost"]); rawCost != "" {
		if c, err := strconv.ParseFloat(rawCost, 64); err == nil && !math.IsNaN(c) && !math.IsInf(c, 0) && c >= 0 {
			costPtr = &c
		}
	}

	sessionID := firstNonEmpty(itemAttrs["session.id"], itemAttrs["session_id"], itemAttrs["gen_ai.conversation.id"], itemAttrs["conversation_id"])
	project := firstNonEmpty(itemAttrs["project.path"], itemAttrs["cwd"], resAttrs["project.path"], resAttrs["working_directory"], resAttrs["cwd"])
	if tsNano <= 0 {
		tsNano = time.Now().UTC().UnixNano()
	}
	msgID := firstNonEmpty(itemAttrs["gen_ai.response.id"], itemAttrs["request.id"], fallbackID)
	if msgID == "" {
		msgID = fmt.Sprintf("otlp-evt-%d-%d", tsNano, r.seq.Add(1))
	}

	rec := protocol.UsageRecordDTO{
		DedupKey:         protocol.MakeDedupKey(r.deviceID, tool, sessionID, msgID),
		Tool:             clampUTF8Bytes(tool, protocol.MaxToolLen),
		Model:            clampUTF8Bytes(model, protocol.MaxModelLen),
		InputTokens:      max(inTok, 0),
		OutputTokens:     max(outTok, 0),
		CacheReadTokens:  max(cacheRead, 0),
		CacheWriteTokens: max(cacheWrite, 0),
		CostUSD:          costPtr,
		ProjectHash:      protocol.HashOneWay(project),
		SessionHash:      protocol.HashOneWay(sessionID),
		RecordedAt:       time.Unix(0, tsNano).UTC(),
	}
	if err := protocol.ValidateUsageRecord(rec); err != nil {
		return protocol.UsageRecordDTO{}, false
	}
	return rec, true
}

func parseAttrInt64(attrs map[string]string, keys ...string) int64 {
	for _, k := range keys {
		raw := strings.TrimSpace(attrs[k])
		if raw == "" {
			continue
		}
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return n
		}
		if f, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 {
			return int64(f)
		}
	}
	return 0
}

type otlpTracesRequest struct {
	ResourceSpans []struct {
		Resource struct {
			Attributes []otlpAttribute `json:"attributes"`
		} `json:"resource"`
		ScopeSpans []struct {
			Spans []struct {
				SpanID            string          `json:"spanId"`
				StartTimeUnixNano any             `json:"startTimeUnixNano"`
				EndTimeUnixNano   any             `json:"endTimeUnixNano"`
				Attributes        []otlpAttribute `json:"attributes"`
			} `json:"spans"`
		} `json:"scopeSpans"`
	} `json:"resourceSpans"`
}

func (r *Receiver) handleOTLPTraces(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !r.authorize(w, req) {
		return
	}
	body, tooLarge, err := readRequestBody(req, maxBodyBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	if tooLarge {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	var payload otlpTracesRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid otlp traces json")
		return
	}

	var records []protocol.UsageRecordDTO
	for _, rs := range payload.ResourceSpans {
		resAttrs := attrsToMap(rs.Resource.Attributes)
		for _, ss := range rs.ScopeSpans {
			for _, sp := range ss.Spans {
				tsNano := parseNano(sp.EndTimeUnixNano)
				if tsNano <= 0 {
					tsNano = parseNano(sp.StartTimeUnixNano)
				}
				if rec, ok := r.recordFromOTLPAttributes(resAttrs, attrsToMap(sp.Attributes), sp.SpanID, tsNano); ok {
					records = append(records, rec)
				}
			}
		}
	}
	r.accept(w, nil, records)
}

type otlpLogsRequest struct {
	ResourceLogs []struct {
		Resource struct {
			Attributes []otlpAttribute `json:"attributes"`
		} `json:"resource"`
		ScopeLogs []struct {
			LogRecords []struct {
				TimeUnixNano         any             `json:"timeUnixNano"`
				ObservedTimeUnixNano any             `json:"observedTimeUnixNano"`
				Attributes           []otlpAttribute `json:"attributes"`
			} `json:"logRecords"`
		} `json:"scopeLogs"`
	} `json:"resourceLogs"`
}

func (r *Receiver) handleOTLPLogs(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !r.authorize(w, req) {
		return
	}
	body, tooLarge, err := readRequestBody(req, maxBodyBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	if tooLarge {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	var payload otlpLogsRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid otlp logs json")
		return
	}

	var records []protocol.UsageRecordDTO
	for _, rl := range payload.ResourceLogs {
		resAttrs := attrsToMap(rl.Resource.Attributes)
		for _, sl := range rl.ScopeLogs {
			for _, lr := range sl.LogRecords {
				tsNano := parseNano(lr.TimeUnixNano)
				if tsNano <= 0 {
					tsNano = parseNano(lr.ObservedTimeUnixNano)
				}
				if rec, ok := r.recordFromOTLPAttributes(resAttrs, attrsToMap(lr.Attributes), "", tsNano); ok {
					records = append(records, rec)
				}
			}
		}
	}
	r.accept(w, nil, records)
}

func attrsToMap(attrs []otlpAttribute) map[string]string {
	out := make(map[string]string, len(attrs))
	for _, a := range attrs {
		if a.Value.StringValue != "" {
			out[a.Key] = a.Value.StringValue
		} else if a.Value.IntValue != nil {
			out[a.Key] = fmt.Sprintf("%v", a.Value.IntValue)
		} else if a.Value.DoubleValue != nil {
			out[a.Key] = strconv.FormatFloat(*a.Value.DoubleValue, 'f', -1, 64)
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
