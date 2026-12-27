package client

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func TestClientHeartbeatAndIngestWithRetry(t *testing.T) {
	var ingestAttempts atomic.Int32
	var gotAuth string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/tokenpulse/heartbeat":
			_ = json.NewEncoder(w).Encode(protocol.HeartbeatResponse{OK: true, ServerTime: time.Now().UTC()})
		case "/api/tokenpulse/ingest":
			if ingestAttempts.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			var req protocol.IngestBatchRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(protocol.IngestBatchResponse{Accepted: len(req.Records)})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := New(srv.URL, "secret-device-token")
	cli.baseDelay = 5 * time.Millisecond

	hb, err := cli.Heartbeat(context.Background(), protocol.HeartbeatRequest{
		DeviceID:   "dev-1",
		DeviceName: "laptop",
		Timestamp:  time.Now().UTC(),
	})
	if err != nil || !hb.OK {
		t.Fatalf("Heartbeat failed: %v, resp=%+v", err, hb)
	}
	if gotAuth != "Bearer secret-device-token" {
		t.Fatalf("expected Bearer auth header, got %q", gotAuth)
	}

	resp, err := cli.Ingest(context.Background(), "dev-1", []protocol.UsageRecordDTO{
		{
			DedupKey:    protocol.MakeDedupKey("dev-1", "claude-code", "s1", "m1"),
			Tool:        "claude-code",
			Model:       "claude-sonnet-4",
			InputTokens: 10,
			RecordedAt:  time.Now().UTC(),
		},
	})
	if err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}
	if resp.Accepted != 1 || ingestAttempts.Load() != 2 {
		t.Fatalf("unexpected ingest outcome: resp=%+v attempts=%d", resp, ingestAttempts.Load())
	}
}

func TestHTTPStatusErrorAndRetryAfter(t *testing.T) {
	if !(&HTTPStatusError{StatusCode: http.StatusTooManyRequests}).Retryable() {
		t.Fatal("expected 429 to be retryable")
	}
	if !(&HTTPStatusError{StatusCode: http.StatusServiceUnavailable}).Retryable() {
		t.Fatal("expected 503 to be retryable")
	}
	if (&HTTPStatusError{StatusCode: http.StatusBadRequest}).Retryable() {
		t.Fatal("expected 400 to be non-retryable")
	}
	if (&HTTPStatusError{StatusCode: http.StatusUnauthorized}).Retryable() {
		t.Fatal("expected 401 to be non-retryable")
	}

	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("slow down"))
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.IngestBatchResponse{Accepted: 1})
	}))
	defer srv.Close()

	cli := New(srv.URL, "tok")
	cli.baseDelay = 5 * time.Millisecond
	var slept time.Duration
	cli.sleepFunc = func(_ context.Context, d time.Duration) error {
		slept = d
		return nil
	}

	resp, err := cli.Ingest(context.Background(), "dev-1", []protocol.UsageRecordDTO{
		{
			DedupKey:    protocol.MakeDedupKey("dev-1", "claude-code", "s1", "m1"),
			Tool:        "claude-code",
			Model:       "claude-sonnet-4",
			InputTokens: 10,
			RecordedAt:  time.Now().UTC(),
		},
	})
	if err != nil || resp.Accepted != 1 {
		t.Fatalf("expected retry success, err=%v resp=%+v", err, resp)
	}
	if slept < 1*time.Second {
		t.Fatalf("expected Retry-After: 1 to request at least 1s wait, got %v", slept)
	}

	// Non-retryable 400 returns *HTTPStatusError.
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad payload"))
	}))
	defer badSrv.Close()
	badCli := New(badSrv.URL, "tok")
	_, err = badCli.Ingest(context.Background(), "dev-1", []protocol.UsageRecordDTO{
		{
			DedupKey:    protocol.MakeDedupKey("dev-1", "claude-code", "s1", "m1"),
			Tool:        "claude-code",
			Model:       "claude-sonnet-4",
			InputTokens: 10,
			RecordedAt:  time.Now().UTC(),
		},
	})
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected *HTTPStatusError 400, got %v", err)
	}
}

func TestClientIngestPreValidatesRecords(t *testing.T) {
	var called atomic.Int32
	var receivedCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		var req protocol.IngestBatchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		receivedCount.Store(int32(len(req.Records)))
		_ = json.NewEncoder(w).Encode(protocol.IngestBatchResponse{Accepted: len(req.Records)})
	}))
	defer srv.Close()

	cli := New(srv.URL, "tok")

	// All invalid -> should not hit server.
	resp, err := cli.Ingest(context.Background(), "dev-1", []protocol.UsageRecordDTO{
		{Tool: "claude-code"}, // missing dedup_key, model, recorded_at
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if called.Load() != 0 || resp.Rejected != 1 || len(resp.Errors) != 1 {
		t.Fatalf("expected local rejection without HTTP call: called=%d resp=%+v", called.Load(), resp)
	}

	// Mixed valid and invalid -> only valid sent.
	resp, err = cli.Ingest(context.Background(), "dev-1", []protocol.UsageRecordDTO{
		{Tool: "claude-code"}, // invalid
		{
			DedupKey:    protocol.MakeDedupKey("dev-1", "claude-code", "s1", "m1"),
			Tool:        "claude-code",
			Model:       "claude-sonnet-4",
			InputTokens: 5,
			RecordedAt:  time.Now().UTC(),
		},
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if called.Load() != 1 || receivedCount.Load() != 1 || resp.Accepted != 1 || resp.Rejected != 1 {
		t.Fatalf("unexpected mixed outcome: called=%d received=%d resp=%+v", called.Load(), receivedCount.Load(), resp)
	}
}

func TestParseRetryAfterCapped(t *testing.T) {
	tests := []struct {
		raw  string
		want time.Duration
	}{
		{"", 0},
		{"   ", 0},
		{"0", 0},
		{"-10", 0},
		{"not-a-number", 0},
		{"1", 1 * time.Second},
		{"120", 120 * time.Second},
		{"300", 5 * time.Minute},
		{"301", maxRetryAfter},
		{"86400", maxRetryAfter},
		{"99999999999999999999999", maxRetryAfter},
		{"-99999999999999999999999", 0},
	}
	for _, tc := range tests {
		if got := parseRetryAfter(tc.raw); got != tc.want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}

	// HTTP-Date Retry-After format.
	future := time.Now().UTC().Add(45 * time.Second).Format(http.TimeFormat)
	if got := parseRetryAfter(future); got < 30*time.Second || got > 60*time.Second {
		t.Errorf("parseRetryAfter(HTTP-Date %q) = %v, want ~45s", future, got)
	}
}

func TestClientGzipIngestAndUserAgent(t *testing.T) {
	var sawGzip bool
	var sawUA string
	var decodedCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawUA = r.Header.Get("User-Agent")
		var reader io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			sawGzip = true
			gr, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Errorf("gzip reader: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer gr.Close()
			reader = gr
		}
		var req protocol.IngestBatchRequest
		if err := json.NewDecoder(reader).Decode(&req); err != nil {
			t.Errorf("decode ingest: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		decodedCount = len(req.Records)
		_ = json.NewEncoder(w).Encode(protocol.IngestBatchResponse{Accepted: decodedCount})
	}))
	defer srv.Close()

	cli, err := NewWithOptions(srv.URL, "tp_dev_test", Options{UserAgent: "tokenpulse-agent/test", EnableGzip: true})
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	recs := make([]protocol.UsageRecordDTO, 25)
	now := time.Now().UTC()
	for i := range recs {
		recs[i] = protocol.UsageRecordDTO{
			DedupKey:    protocol.MakeDedupKey("dev-1", "claude-code", "sess", strings.Repeat("a", 8)+string(rune('a'+i))),
			Tool:        "claude-code",
			Model:       "claude-sonnet-4",
			InputTokens: 100,
			RecordedAt:  now,
		}
	}
	resp, err := cli.Ingest(context.Background(), "dev-1", recs)
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if !sawGzip || sawUA != "tokenpulse-agent/test" || decodedCount != 25 || resp.Accepted != 25 {
		t.Fatalf("unexpected gzip ingest outcome: gzip=%v ua=%q count=%d resp=%+v", sawGzip, sawUA, decodedCount, resp)
	}
}

func TestClientSecurityHardening(t *testing.T) {
	// 1. Invalid proxy_url must not leak embedded credentials in error text.
	_, err := NewWithOptions("https://hub.example.com", "tok", Options{
		ProxyURL: "://user:supersecretpass@proxy.local",
	})
	if err == nil {
		t.Fatal("expected error for invalid proxy_url")
	}
	if strings.Contains(err.Error(), "supersecretpass") || strings.Contains(err.Error(), "proxy.local") {
		t.Fatalf("proxy_url error leaked sensitive value: %v", err)
	}

	// 2. Invalid baseURL scheme rejected.
	for _, badURL := range []string{"ftp://hub.example.com", "file:///etc/passwd", "not-a-url"} {
		if _, err := NewWithOptions(badURL, "tok", Options{}); err == nil {
			t.Fatalf("expected error for invalid baseURL %q", badURL)
		}
	}

	// 3. Plaintext HTTP to non-loopback host emits a warning.
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	if _, err := NewWithOptions("http://hub.example.com:8090", "tok", Options{}); err != nil {
		t.Fatalf("unexpected error for http non-loopback: %v", err)
	}
	if !strings.Contains(logBuf.String(), "WARNING") {
		t.Fatalf("expected security warning for non-loopback http hub url, got %q", logBuf.String())
	}

	// 4. HTTPStatusError strips control chars and truncates body to <= 512 bytes.
	rawBody := "hello\x00world\r\n\x1b[31mred\x7f" + strings.Repeat("x", 1000)
	httpErr := &HTTPStatusError{
		Path:       "/api/tokenpulse/ingest",
		StatusCode: http.StatusBadRequest,
		Body:       rawBody,
	}
	msg := httpErr.Error()
	const prefix = "hub /api/tokenpulse/ingest returned status 400: "
	if !strings.HasPrefix(msg, prefix) {
		t.Fatalf("unexpected error format: %q", msg)
	}
	bodyPart := strings.TrimPrefix(msg, prefix)
	if len(bodyPart) > maxErrorBodyBytes {
		t.Fatalf("sanitized error body length %d exceeds %d", len(bodyPart), maxErrorBodyBytes)
	}
	for _, r := range bodyPart {
		if r < 0x20 || r == 0x7f {
			t.Fatalf("control char %q remained in sanitized error body", r)
		}
	}
}

type clientTestRoundTripper func(*http.Request) (*http.Response, error)

func (f clientTestRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type clientTestReadCloser struct {
	reader    io.Reader
	readBytes atomic.Int64
	closed    atomic.Bool
}

func (b *clientTestReadCloser) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.readBytes.Add(int64(n))
	return n, err
}

func (b *clientTestReadCloser) Close() error {
	b.closed.Store(true)
	return nil
}

func TestClientRoundTripperRetryAfterAndBodyClose(t *testing.T) {
	cli, err := NewWithOptions("http://localhost", "client-credential-value", Options{})
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	var attempts atomic.Int32
	var firstBody *clientTestReadCloser
	var slept time.Duration
	cli.baseDelay = time.Millisecond
	cli.sleepFunc = func(_ context.Context, d time.Duration) error {
		slept = d
		return nil
	}
	cli.httpClient.Transport = clientTestRoundTripper(func(req *http.Request) (*http.Response, error) {
		if attempts.Add(1) == 1 {
			firstBody = &clientTestReadCloser{reader: strings.NewReader("busy")}
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Header:     http.Header{"Retry-After": []string{"2"}},
				Body:       firstBody,
				Request:    req,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"accepted":1}`)),
			Request:    req,
		}, nil
	})

	var out struct {
		Accepted int `json:"accepted"`
	}
	if err := cli.postJSONWithRetry(context.Background(), "/api/tokenpulse/ingest", map[string]string{"value": "x"}, &out); err != nil {
		t.Fatalf("postJSONWithRetry: %v", err)
	}
	if attempts.Load() != 2 || out.Accepted != 1 {
		t.Fatalf("unexpected retry outcome: attempts=%d out=%+v", attempts.Load(), out)
	}
	if slept < 2*time.Second || slept > maxRetryAfter {
		t.Fatalf("unexpected Retry-After wait: %v", slept)
	}
	if firstBody == nil || !firstBody.closed.Load() {
		t.Fatal("retry response body was not closed")
	}
}

func TestClientRoundTripperStopsRetryAfterContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cli, err := NewWithOptions("http://localhost", "client-credential-value", Options{})
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	cli.maxRetries = 3
	cli.sleepFunc = func(_ context.Context, _ time.Duration) error {
		t.Fatal("sleep should not run after context cancellation")
		return nil
	}
	var calls atomic.Int32
	cli.httpClient.Transport = clientTestRoundTripper(func(_ *http.Request) (*http.Response, error) {
		calls.Add(1)
		cancel()
		return nil, errors.New("transport failure")
	})

	err = cli.postJSONWithRetry(ctx, "/api/tokenpulse/heartbeat", map[string]string{"value": "x"}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected one transport call after cancellation, got %d", calls.Load())
	}
}

func TestClientRoundTripperBoundsErrorBodyAndClosesBody(t *testing.T) {
	credential := "client-credential-value"
	body := &clientTestReadCloser{
		reader: strings.NewReader(credential + "\x00" + strings.Repeat("x", maxResponseBodyBytes+64)),
	}
	cli, err := NewWithOptions("http://localhost", credential, Options{})
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	cli.httpClient.Transport = clientTestRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Body:       body,
			Request:    req,
		}, nil
	})

	err = cli.postJSONWithRetry(context.Background(), "/api/tokenpulse/ingest", map[string]string{"value": "x"}, nil)
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("expected *HTTPStatusError, got %v", err)
	}
	if len(statusErr.Body) > maxErrorBodyBytes {
		t.Fatalf("error body length %d exceeds %d", len(statusErr.Body), maxErrorBodyBytes)
	}
	if strings.Contains(statusErr.Body, credential) || strings.Contains(err.Error(), credential) {
		t.Fatalf("credential leaked in HTTP error: %v", err)
	}
	for _, r := range statusErr.Body {
		if r < 0x20 || r == 0x7f {
			t.Fatalf("control character remained in HTTP error body: %q", r)
		}
	}
	if body.readBytes.Load() > maxResponseBodyBytes+1 {
		t.Fatalf("response read exceeded limit: %d", body.readBytes.Load())
	}
	if !body.closed.Load() {
		t.Fatal("HTTP error response body was not closed")
	}
}

func TestClientRoundTripperGzipBoundary(t *testing.T) {
	var encodings []string
	var wireBodies [][]byte
	cli, err := NewWithOptions("http://localhost", "client-credential-value", Options{EnableGzip: true})
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	cli.httpClient.Transport = clientTestRoundTripper(func(req *http.Request) (*http.Response, error) {
		wireBody, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		encodings = append(encodings, req.Header.Get("Content-Encoding"))
		wireBodies = append(wireBodies, wireBody)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{}`)),
			Request:    req,
		}, nil
	})

	if err := cli.postJSONWithRetry(context.Background(), "/api/tokenpulse/ingest", map[string]string{"value": "small"}, nil); err != nil {
		t.Fatalf("small postJSONWithRetry: %v", err)
	}
	largeValue := strings.Repeat("a", gzipCompressMinSize)
	if err := cli.postJSONWithRetry(context.Background(), "/api/tokenpulse/ingest", map[string]string{"value": largeValue}, nil); err != nil {
		t.Fatalf("large postJSONWithRetry: %v", err)
	}
	if len(encodings) != 2 || encodings[0] != "" || encodings[1] != "gzip" {
		t.Fatalf("unexpected content encodings: %q", encodings)
	}
	reader, err := gzip.NewReader(bytes.NewReader(wireBodies[1]))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	decoded, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		t.Fatalf("read gzip body: %v", err)
	}
	var payload map[string]string
	if err := json.Unmarshal(decoded, &payload); err != nil {
		t.Fatalf("decode gzip body: %v", err)
	}
	if payload["value"] != largeValue {
		t.Fatal("gzip body did not preserve the original payload")
	}
}

func TestParseRetryAfterBounds(t *testing.T) {
	if got := parseRetryAfter("2"); got != 2*time.Second {
		t.Fatalf("parseRetryAfter seconds = %v, want 2s", got)
	}
	future := time.Now().UTC().Add(45 * time.Second).Format(http.TimeFormat)
	if got := parseRetryAfter(future); got < 30*time.Second || got > 60*time.Second {
		t.Fatalf("parseRetryAfter HTTP date = %v, want about 45s", got)
	}
	if got := parseRetryAfter(time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC).Format(http.TimeFormat)); got != maxRetryAfter {
		t.Fatalf("parseRetryAfter distant HTTP date = %v, want %v", got, maxRetryAfter)
	}
	if got := parseRetryAfter("999999999999999999999999"); got != maxRetryAfter {
		t.Fatalf("parseRetryAfter oversized seconds = %v, want %v", got, maxRetryAfter)
	}
	for _, raw := range []string{"-1", "-999999999999999999999999", "not-a-duration"} {
		if got := parseRetryAfter(raw); got != 0 {
			t.Errorf("parseRetryAfter(%q) = %v, want 0", raw, got)
		}
	}
}

func TestClientRoundTripperRejectsOversizeSuccessWithoutRetry(t *testing.T) {
	body := &clientTestReadCloser{reader: strings.NewReader(strings.Repeat("x", maxResponseBodyBytes+1))}
	cli, err := NewWithOptions("http://localhost", "client-credential-value", Options{})
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	var attempts atomic.Int32
	cli.httpClient.Transport = clientTestRoundTripper(func(req *http.Request) (*http.Response, error) {
		attempts.Add(1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       body,
			Request:    req,
		}, nil
	})

	err = cli.postJSONWithRetry(context.Background(), "/api/tokenpulse/heartbeat", map[string]string{"value": "x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "response body exceeds size limit") {
		t.Fatalf("expected oversized response error, got %v", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("oversized 2xx response triggered retries: %d", attempts.Load())
	}
	if body.readBytes.Load() > maxResponseBodyBytes+1 {
		t.Fatalf("response read exceeded limit: %d", body.readBytes.Load())
	}
	if !body.closed.Load() {
		t.Fatal("oversized response body was not closed")
	}
}
