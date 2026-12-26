package receiver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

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
