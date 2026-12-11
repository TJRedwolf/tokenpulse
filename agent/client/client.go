package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	defaultBatchSize  = 500
	defaultMaxRetries = 3
	maxRetryAfter     = 5 * time.Minute
)

// HTTPStatusError represents a non-2xx HTTP response from the TokenPulse Hub.
type HTTPStatusError struct {
	Path       string
	StatusCode int
	Body       string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("hub %s returned status %d: %s", e.Path, e.StatusCode, e.Body)
}

// Retryable reports whether the HTTP status code warrants a retry (429 or 5xx).
func (e *HTTPStatusError) Retryable() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.StatusCode >= 500
}

// Client communicates with the TokenPulse Hub API over HTTPS/HTTP.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
	batchSize  int
	maxRetries int
	baseDelay  time.Duration
}

// New creates a new Hub API client.
func New(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		httpClient: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			origin := via[0].URL
			if len(via) >= 10 || req.URL.Scheme != origin.Scheme || !strings.EqualFold(req.URL.Host, origin.Host) {
				return http.ErrUseLastResponse
			}
			return nil
		}},
		batchSize:  defaultBatchSize,
		maxRetries: defaultMaxRetries,
		baseDelay:  500 * time.Millisecond,
	}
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
	valid := make([]protocol.UsageRecordDTO, 0, len(records))
	for i, rec := range records {
		if err := protocol.ValidateUsageRecord(rec); err != nil {
			agg.Rejected++
			agg.Errors = append(agg.Errors, fmt.Sprintf("record %d: %v", i, err))
			continue
		}
		valid = append(valid, rec)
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

func (c *Client) postJSONWithRetry(ctx context.Context, path string, payload any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	var lastErr error
	delay := c.baseDelay
	if delay <= 0 {
		delay = 500 * time.Millisecond
	}

	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		retryable, retryAfter, err := c.doPost(ctx, path, body, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retryable || attempt == c.maxRetries {
			break
		}

		wait := delay
		if half := delay / 2; half > 0 {
			wait += time.Duration(rand.Int64N(int64(half) + 1))
		}
		if retryAfter > wait {
			wait = retryAfter
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		delay *= 2
	}
	return lastErr
}

func (c *Client) doPost(ctx context.Context, path string, body []byte, out any) (bool, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return false, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return true, 0, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return true, 0, err
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out != nil && len(respBody) > 0 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return false, 0, err
			}
		}
		return false, 0, nil
	}

	var retryAfter time.Duration
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
	}

	httpErr := &HTTPStatusError{
		Path:       path,
		StatusCode: resp.StatusCode,
		Body:       strings.TrimSpace(string(respBody)),
	}
	return httpErr.Retryable(), retryAfter, httpErr
}

func parseRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	secs, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(raw, "-") {
			return maxRetryAfter
		}
		return 0
	}
	if secs <= 0 {
		return 0
	}
	if secs > int64(maxRetryAfter/time.Second) {
		return maxRetryAfter
	}
	return time.Duration(secs) * time.Second
}
