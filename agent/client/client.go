package client

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	defaultBatchSize     = 500
	defaultMaxRetries    = 3
	maxRetryAfter        = 5 * time.Minute
	gzipCompressMinSize  = 2048
	maxResponseBodyBytes = 1 << 20
	maxErrorBodyBytes    = 512
)

// Options configures optional HTTP transport features for the Hub API client.
type Options struct {
	UserAgent  string
	TLSCAFile  string
	ProxyURL   string
	EnableGzip bool
}

// HTTPStatusError represents a non-2xx HTTP response from the TokenPulse Hub.
type HTTPStatusError struct {
	Path       string
	StatusCode int
	Body       string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("hub %s returned status %d: %s", e.Path, e.StatusCode, sanitizeErrorBody(e.Body))
}

func sanitizeErrorBody(s string, secrets ...string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[REDACTED]")
		}
	}
	var b strings.Builder
	b.Grow(min(len(s), maxErrorBodyBytes))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		n := utf8.RuneLen(r)
		if n < 0 {
			continue
		}
		if b.Len()+n > maxErrorBodyBytes {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Retryable reports whether the HTTP status code warrants a retry (429 or 5xx).
func (e *HTTPStatusError) Retryable() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.StatusCode >= 500
}

// Client communicates with the TokenPulse Hub API over HTTPS/HTTP.
type Client struct {
	baseURL    string
	token      string
	userAgent  string
	enableGzip bool
	httpClient *http.Client
	batchSize  int
	maxRetries int
	baseDelay  time.Duration
	sleepFunc  func(ctx context.Context, d time.Duration) error
}

// New creates a new Hub API client with default transport settings.
func New(baseURL, token string) *Client {
	c, _ := NewWithOptions(baseURL, token, Options{EnableGzip: true})
	return c
}

// NewWithOptions creates a Hub API client with optional custom CA, proxy, User-Agent, and gzip settings.
func NewWithOptions(baseURL, token string, opts Options) (*Client, error) {
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmedBase != "" {
		parsedBase, err := url.Parse(trimmedBase)
		if err != nil || parsedBase.Host == "" {
			return nil, errors.New("invalid hub url: must include scheme and host")
		}
		scheme := strings.ToLower(parsedBase.Scheme)
		if scheme != "http" && scheme != "https" {
			return nil, fmt.Errorf("invalid hub url scheme %q: must be http or https", parsedBase.Scheme)
		}
		if scheme == "http" && !isLoopbackHost(parsedBase.Hostname()) {
			log.Printf("WARNING: hub url uses plaintext HTTP to non-loopback host %q; device token and usage metadata will be transmitted unencrypted — use HTTPS in production", parsedBase.Hostname())
		}
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	if proxyRaw := strings.TrimSpace(opts.ProxyURL); proxyRaw != "" {
		proxyURL, err := url.Parse(proxyRaw)
		if err != nil || proxyURL.Scheme == "" || proxyURL.Host == "" {
			return nil, errors.New("invalid proxy_url: must include scheme and host")
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	if caFile := strings.TrimSpace(opts.TLSCAFile); caFile != "" {
		pemBytes, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read tls_ca_file %q: %w", caFile, err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("no valid PEM certificates found in tls_ca_file %q", caFile)
		}
		transport.TLSClientConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    pool,
		}
	}

	ua := strings.TrimSpace(opts.UserAgent)
	if ua == "" {
		ua = "tokenpulse-agent"
	}

	return &Client{
		baseURL:    trimmedBase,
		token:      strings.TrimSpace(token),
		userAgent:  ua,
		enableGzip: opts.EnableGzip,
		httpClient: &http.Client{
			Timeout:   15 * time.Second,
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				origin := via[0].URL
				if len(via) >= 10 || req.URL.Scheme != origin.Scheme || !strings.EqualFold(req.URL.Host, origin.Host) {
					return http.ErrUseLastResponse
				}
				return nil
			},
		},
		batchSize:  defaultBatchSize,
		maxRetries: defaultMaxRetries,
		baseDelay:  500 * time.Millisecond,
	}, nil
}

// BaseURL returns the normalized Hub base URL.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// Heartbeat sends a device heartbeat to POST /api/tokenpulse/heartbeat.
func (c *Client) Heartbeat(ctx context.Context, req protocol.HeartbeatRequest) (*protocol.HeartbeatResponse, error) {
	if c.baseURL == "" {
		return nil, errors.New("hub url is not configured")
	}
	var resp protocol.HeartbeatResponse
	if err := c.postJSONWithRetry(ctx, "/api/tokenpulse/heartbeat", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Ingest sends usage records in batches to POST /api/tokenpulse/ingest with exponential backoff.
func (c *Client) Ingest(ctx context.Context, deviceID string, records []protocol.UsageRecordDTO) (*protocol.IngestBatchResponse, error) {
	if c.baseURL == "" {
		return nil, errors.New("hub url is not configured")
	}
	if len(records) == 0 {
		return &protocol.IngestBatchResponse{}, nil
	}

	agg := &protocol.IngestBatchResponse{}
	// Fast path: avoid copying the records slice when all records pass validation.
	valid := records
	copied := false
	for i, rec := range records {
		if err := protocol.ValidateUsageRecord(rec); err != nil {
			agg.Rejected++
			agg.Errors = append(agg.Errors, fmt.Sprintf("record %d: %v", i, err))
			if !copied {
				valid = make([]protocol.UsageRecordDTO, i, len(records)-1)
				copy(valid, records[:i])
				copied = true
			}
			continue
		}
		if copied {
			valid = append(valid, rec)
		}
	}
	if len(valid) == 0 {
		return agg, nil
	}

	batchSize := c.batchSize
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}

	for start := 0; start < len(valid); start += batchSize {
		end := start + batchSize
		if end > len(valid) {
			end = len(valid)
		}
		req := protocol.IngestBatchRequest{
			DeviceID: deviceID,
			Records:  valid[start:end],
		}
		var resp protocol.IngestBatchResponse
		if err := c.postJSONWithRetry(ctx, "/api/tokenpulse/ingest", req, &resp); err != nil {
			return agg, err
		}
		agg.Accepted += resp.Accepted
		agg.Duplicates += resp.Duplicates
		agg.Rejected += resp.Rejected
		agg.Errors = append(agg.Errors, resp.Errors...)
	}
	return agg, nil
}

var clientGzipWriterPool = sync.Pool{
	New: func() any {
		return gzip.NewWriter(io.Discard)
	},
}

func (c *Client) postJSONWithRetry(ctx context.Context, path string, payload any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	// Compress once before the retry loop using a pooled gzip.Writer (~800 KiB deflate state reuse).
	wireBody := body
	compressed := false
	if c.enableGzip && path == "/api/tokenpulse/ingest" && len(body) >= gzipCompressMinSize {
		var buf bytes.Buffer
		gw := clientGzipWriterPool.Get().(*gzip.Writer)
		gw.Reset(&buf)
		_, writeErr := gw.Write(body)
		closeErr := gw.Close()
		gw.Reset(io.Discard)
		clientGzipWriterPool.Put(gw)
		if writeErr == nil && closeErr == nil && buf.Len() < len(body) {
			wireBody = buf.Bytes()
			compressed = true
		}
	}

	var lastErr error
	delay := c.baseDelay
	if delay <= 0 {
		delay = 500 * time.Millisecond
	}
	if delay > maxRetryAfter {
		delay = maxRetryAfter
	}
	maxRetries := c.maxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		retryable, retryAfter, err := c.doPost(ctx, path, wireBody, compressed, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if !retryable || attempt == maxRetries {
			break
		}

		wait := delay
		if half := delay / 2; half > 0 {
			wait += time.Duration(rand.Int64N(int64(half) + 1))
		}
		if retryAfter > wait {
			wait = retryAfter
		}
		if wait > maxRetryAfter {
			wait = maxRetryAfter
		}

		if c.sleepFunc != nil {
			if err := c.sleepFunc(ctx, wait); err != nil {
				return err
			}
		} else {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		if delay > maxRetryAfter/2 {
			delay = maxRetryAfter
		} else {
			delay *= 2
		}
	}
	return lastErr
}

func readResponseBody(body io.Reader, maxBytes int) ([]byte, bool, error) {
	respBody, err := io.ReadAll(io.LimitReader(body, int64(maxBytes)+1))
	if err != nil {
		return nil, false, err
	}
	if len(respBody) > maxBytes {
		return respBody[:maxBytes], true, nil
	}
	return respBody, false, nil
}

func (c *Client) doPost(ctx context.Context, path string, payload []byte, compressed bool, out any) (bool, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return false, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if compressed {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return true, 0, err
	}
	defer resp.Body.Close()

	respBody, truncated, err := readResponseBody(resp.Body, maxResponseBodyBytes)
	if err != nil {
		return true, 0, err
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if truncated {
			return false, 0, errors.New("hub response body exceeds size limit")
		}
		if out != nil && len(respBody) > 0 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return false, 0, err
			}
		}
		return false, 0, nil
	}

	var retryAfter time.Duration
	if httpErr := (&HTTPStatusError{StatusCode: resp.StatusCode}); httpErr.Retryable() {
		retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
	}

	httpErr := &HTTPStatusError{
		Path:       path,
		StatusCode: resp.StatusCode,
		Body:       sanitizeErrorBody(string(respBody), c.token),
	}
	return httpErr.Retryable(), retryAfter, httpErr
}

func parseRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if secs <= 0 {
			return 0
		}
		if secs > int64(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}
		return time.Duration(secs) * time.Second
	} else if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(raw, "-") {
		return maxRetryAfter
	}
	if targetTime, err := http.ParseTime(raw); err == nil {
		wait := time.Until(targetTime)
		if wait <= 0 {
			return 0
		}
		if wait > maxRetryAfter {
			return maxRetryAfter
		}
		return wait
	}
	return 0
}
