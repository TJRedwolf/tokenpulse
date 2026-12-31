package receiver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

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

// All new watermarks include this separator, even for empty scopes, so an
// unscoped sample can never become a legacy baseline for a different scope.
const otlpScopeSeparator = "#"

type otlpScopeMetrics struct {
	Scope struct {
		Name       string     `json:"name"`
		Version    string     `json:"version"`
		Attributes []struct{} `json:"attributes"` // Count only, never retain attribute values.
	} `json:"scope"`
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
	IsMonotonic            *bool           `json:"isMonotonic"`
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

func decodeOTLPJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("multiple json values")
		}
		return err
	}
	return nil
}

func (r *Receiver) handleOTLPMetrics(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !r.checkRequestSecurity(w, req) {
		return
	}
	if !r.authorize(w, req) {
		return
	}
	mediaType, ok := checkContentType(w, req, "application/json", "application/x-protobuf", "application/protobuf")
	if !ok {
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
	if mediaType == "application/x-protobuf" || mediaType == "application/protobuf" {
		payload, err = decodeOTLPMetricsProto(body)
		if err != nil {
			if errors.Is(err, errOTLPLimitExceeded) {
				writeJSONError(w, http.StatusRequestEntityTooLarge, err.Error())
				return
			}
			writeJSONError(w, http.StatusBadRequest, "invalid otlp protobuf")
			return
		}
	} else {
		if err := decodeOTLPJSON(body, &payload); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid otlp json")
			return
		}
	}

	// Pre-extract attribute maps and stream identities outside cumMu so concurrent OTLP requests
	// do not contend on JSON marshaling or SHA-256 hashing while holding the cumulative lock.
	type preparedMetricPoint struct {
		cumulative  bool
		monotonic   bool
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
	totalElements := 0
	for _, resource := range payload.ResourceMetrics {
		if len(resource.Resource.Attributes) > maxOTLPAttrsPerEntity {
			writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
			return
		}
		resAttrs := attrsToMap(resource.Resource.Attributes)
		for _, sm := range resource.ScopeMetrics {
			if len(sm.Scope.Attributes) > maxOTLPAttrsPerEntity {
				writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
				return
			}
			var scopeHash string
			if sm.Scope.Name != "" || sm.Scope.Version != "" {
				encoded, _ := json.Marshal([2]string{sm.Scope.Name, sm.Scope.Version})
				scopeHash = protocol.HashOneWay(string(encoded))
			}
			for _, metric := range sm.Metrics {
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
						totalElements++
						if totalElements > maxOTLPElementsPerRequest {
							writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
							return
						}
						if len(point.Attributes) > maxOTLPAttrsPerEntity {
							writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
							return
						}
						startNano, startOK := parseNanoValue(point.StartTimeUnixNano)
						tsNano, tsOK := parseNanoValue(point.TimeUnixNano)
						if !startOK || !tsOK {
							continue
						}
						value := extractDataPointInt64(point)
						if value < 0 || value > protocol.MaxTokenCount || (value == 0 && !cumulative) {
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
						identity := []string{resAttrs["service.instance.id"], metric.Name, tool, model, sessionID, projectPath, bucket, strconv.FormatInt(startNano, 10)}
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
							monotonic:   series.IsMonotonic == nil || *series.IsMonotonic,
							isGauge:     isGauge,
							temporality: series.AggregationTemporality,
							value:       value,
							tool:        tool,
							model:       model,
							sessionID:   sessionID,
							projectPath: projectPath,
							bucket:      bucket,
							streamKey:   "otlp:" + protocol.HashOneWay(string(stream)) + otlpScopeSeparator + scopeHash,
							tsNano:      tsNano,
						})
						if len(prepared) > maxOTLPRecordsPerRequest {
							writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
							return
						}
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
		now := time.Now().UTC()
		func() {
			r.cumMu.Lock()
			defer r.cumMu.Unlock()
			var checkpoint *store.Checkpoint
			if r.store != nil {
				checkpoint = r.store.BeginCollection("otlp", store.ToolRoots)
			}

			for _, p := range prepared {
				if p.value < 0 || p.value > protocol.MaxTokenCount {
					continue
				}
				if !isValidOTLPTimestamp(p.tsNano, now) {
					continue
				}
				value := p.value
				var pendingWM store.TokenWatermark
				var hasPendingWM bool
				if p.cumulative {
					delta, wm, shouldUpdate := r.computeSumDelta(checkpoint, p.streamKey, value, p.tsNano, p.monotonic)
					if !shouldUpdate {
						continue
					}
					value = delta
					pendingWM = wm
					hasPendingWM = true
				}
				tsNano := p.tsNano
				legacyKey, scopeHash, _ := strings.Cut(p.streamKey, otlpScopeSeparator)
				dedupStream := p.streamKey
				if scopeHash == "" {
					dedupStream = legacyKey
				} else if tsNano > 0 && (p.isGauge || p.temporality == otlpTempDelta) {
					// Only replays within this stream's pre-scope boundary can use
					// the old Hub identity. New samples keep their scope and version.
					if legacy, ok := r.metricWatermark(checkpoint, legacyKey); ok && tsNano <= legacy.SampleUnixNano {
						dedupStream = legacyKey
					}
				}
				messageID := fmt.Sprintf("%s|%t|%d|%d", dedupStream, p.isGauge, p.temporality, tsNano)
				if tsNano <= 0 {
					tsNano = now.UnixNano()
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
				if protocol.ValidateUsageRecord(record) != nil {
					continue
				}
				if hasPendingWM {
					r.commitCumulativeWatermark(checkpoint, p.streamKey, pendingWM)
				}
				if value > 0 {
					records = append(records, record)
				}
			}
			r.stageRecords(checkpoint, records)
		}()
	}

	r.persistAndAck(w, len(records), mediaType)
}

func isValidOTLPTimestamp(tsNano int64, now time.Time) bool {
	if tsNano == 0 {
		return true
	}
	if tsNano < 0 {
		return false
	}
	ts := time.Unix(0, tsNano).UTC()
	year := ts.Year()
	if year < 1970 || year > 2200 {
		return false
	}
	return !ts.After(now.Add(24 * time.Hour))
}

func (r *Receiver) metricWatermark(checkpoint *store.Checkpoint, key string) (store.TokenWatermark, bool) {
	if checkpoint != nil {
		return checkpoint.GetWatermark(key)
	}
	wm, ok := r.cumState[key]
	return wm, ok
}

func (r *Receiver) computeCumulativeDelta(checkpoint *store.Checkpoint, key string, val, ts int64) (int64, store.TokenWatermark, bool) {
	return r.computeSumDelta(checkpoint, key, val, ts, true)
}

func (r *Receiver) computeSumDelta(checkpoint *store.Checkpoint, key string, val, ts int64, monotonic bool) (int64, store.TokenWatermark, bool) {
	prev, exists := r.metricWatermark(checkpoint, key)
	baselineOnly := false
	if !exists {
		// Only an empty scope can resume the old total directly.
		if legacyKey, scopeHash, scoped := strings.Cut(key, otlpScopeSeparator); scoped {
			prev, exists = r.metricWatermark(checkpoint, legacyKey)
			baselineOnly = exists && scopeHash != ""
		}
	}
	// A new start time creates a separate stream. Within one stream, ignore
	// duplicate or older timestamps even if the counter also fell. Only a
	// fresh or untimestamped sample can reset the counter in place.
	if exists && ts > 0 && ts <= prev.SampleUnixNano {
		return 0, store.TokenWatermark{}, false
	}
	// Untimestamped samples can change the total but must preserve the last known timestamp for replay checks.
	wm := store.TokenWatermark{Total: val, SampleUnixNano: max(ts, prev.SampleUnixNano)}
	// After untimed growth, only monotonic sums need a fresh timed baseline.
	// Non-monotonic sums continue from the scope's high-water total.
	wm.UntimedBaseline = ts == 0 && prev.SampleUnixNano > 0 && (baselineOnly || prev.UntimedBaseline)
	if baselineOnly {
		return 0, wm, true
	}
	if !monotonic && val < prev.Total {
		// Keep the scope's high-water total even on its first timed sample
		// so a rebound cannot replay usage.
		wm.Total = prev.Total
		return 0, wm, true
	}
	if monotonic && prev.UntimedBaseline && ts > 0 {
		return 0, wm, true
	}
	if !exists || val < prev.Total {
		return val, wm, true
	}
	return val - prev.Total, wm, true
}

func (r *Receiver) commitCumulativeWatermark(checkpoint *store.Checkpoint, key string, wm store.TokenWatermark) {
	if checkpoint != nil {
		checkpoint.SetWatermark(key, wm)
		return
	}
	if _, exists := r.cumState[key]; !exists && len(r.cumState) >= maxCumulativeEntries {
		for k := range r.cumState {
			delete(r.cumState, k)
			break
		}
	}
	r.cumState[key] = wm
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
	now := time.Now().UTC()
	if !isValidOTLPTimestamp(tsNano, now) {
		return protocol.UsageRecordDTO{}, false
	}
	if tsNano <= 0 {
		tsNano = now.UnixNano()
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
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 && n <= protocol.MaxTokenCount {
			return n
		}
		if f, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 && f <= float64(protocol.MaxTokenCount) {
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
	if !r.checkRequestSecurity(w, req) {
		return
	}
	if !r.authorize(w, req) {
		return
	}
	if _, ok := checkContentType(w, req, "application/json"); !ok {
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
	if err := decodeOTLPJSON(body, &payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid otlp traces json")
		return
	}

	var records []protocol.UsageRecordDTO
	totalElements := 0
	for _, rs := range payload.ResourceSpans {
		if len(rs.Resource.Attributes) > maxOTLPAttrsPerEntity {
			writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
			return
		}
		resAttrs := attrsToMap(rs.Resource.Attributes)
		for _, ss := range rs.ScopeSpans {
			for _, sp := range ss.Spans {
				totalElements++
				if totalElements > maxOTLPElementsPerRequest {
					writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
					return
				}
				if len(sp.Attributes) > maxOTLPAttrsPerEntity {
					writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
					return
				}
				tsNano, tsOK := parseNanoValue(sp.EndTimeUnixNano)
				if !tsOK || tsNano < 0 {
					continue
				}
				if tsNano == 0 {
					tsNano, tsOK = parseNanoValue(sp.StartTimeUnixNano)
					if !tsOK || tsNano < 0 {
						continue
					}
				}
				if rec, ok := r.recordFromOTLPAttributes(resAttrs, attrsToMap(sp.Attributes), sp.SpanID, tsNano); ok {
					records = append(records, rec)
					if len(records) > maxOTLPRecordsPerRequest {
						writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
						return
					}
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
	if !r.checkRequestSecurity(w, req) {
		return
	}
	if !r.authorize(w, req) {
		return
	}
	if _, ok := checkContentType(w, req, "application/json"); !ok {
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
	if err := decodeOTLPJSON(body, &payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid otlp logs json")
		return
	}

	var records []protocol.UsageRecordDTO
	totalElements := 0
	for _, rl := range payload.ResourceLogs {
		if len(rl.Resource.Attributes) > maxOTLPAttrsPerEntity {
			writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
			return
		}
		resAttrs := attrsToMap(rl.Resource.Attributes)
		for _, sl := range rl.ScopeLogs {
			for _, lr := range sl.LogRecords {
				totalElements++
				if totalElements > maxOTLPElementsPerRequest {
					writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
					return
				}
				if len(lr.Attributes) > maxOTLPAttrsPerEntity {
					writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
					return
				}
				tsNano, tsOK := parseNanoValue(lr.TimeUnixNano)
				if !tsOK || tsNano < 0 {
					continue
				}
				if tsNano == 0 {
					tsNano, tsOK = parseNanoValue(lr.ObservedTimeUnixNano)
					if !tsOK || tsNano < 0 {
						continue
					}
				}
				if rec, ok := r.recordFromOTLPAttributes(resAttrs, attrsToMap(lr.Attributes), "", tsNano); ok {
					records = append(records, rec)
					if len(records) > maxOTLPRecordsPerRequest {
						writeJSONError(w, http.StatusRequestEntityTooLarge, errOTLPLimitExceeded.Error())
						return
					}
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
	// Missing or conflicting values must never reset a cumulative stream to zero.
	if (dp.AsInt == nil) == (dp.AsDouble == nil) {
		return -1
	}
	switch v := dp.AsInt.(type) {
	case nil:
		return wholeTokenCount(*dp.AsDouble)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		return decimalTokenCount(v)
	case float64:
		return wholeTokenCount(v)
	case int64:
		return v
	case string:
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return -1
}

// Accept integer-valued JSON decimals and exponents without rounding fractions
// to the nearest float64. Only the JSON decoder's validated numbers reach here.
func decimalTokenCount(v json.Number) int64 {
	mantissa := v.String()
	var exponent int64
	if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
		var err error
		exponent, err = strconv.ParseInt(mantissa[i+1:], 10, 32)
		if err != nil {
			return -1
		}
		mantissa = mantissa[:i]
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimRight(whole+fraction, "0")
	if digits == "" || digits == "-" {
		return 0
	}
	// After removing trailing zeros, a negative scale leaves a fraction.
	zeros := exponent + int64(len(whole)-len(digits))
	if zeros < 0 || zeros > 18 {
		return -1
	}
	n, err := strconv.ParseInt(digits+strings.Repeat("0", int(zeros)), 10, 64)
	if err != nil || n < 0 || n > protocol.MaxTokenCount {
		return -1
	}
	return n
}

func wholeTokenCount(f float64) int64 {
	if f < 0 || f > float64(protocol.MaxTokenCount) || f != math.Trunc(f) {
		return -1
	}
	return int64(f)
}

func parseNano(v any) int64 {
	parsed, _ := parseNanoValue(v)
	return parsed
}

func parseNanoValue(v any) (int64, bool) {
	switch n := v.(type) {
	case nil:
		return 0, true
	case json.Number:
		if parsed, err := n.Int64(); err == nil {
			return parsed, true
		}
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n < -1<<63 || n >= 1<<63 || n != math.Trunc(n) {
			return 0, false
		}
		return int64(n), true
	case int64:
		return n, true
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return parsed, true
		}
	}
	return 0, false
}
