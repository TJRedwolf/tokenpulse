package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	defaultBatchSize  = 500
	defaultMaxRetries = 3
)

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
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:      strings.TrimSpace(token),
		httpClient: &http.Client{Timeout: 15 * time.Second},
		batchSize:  defaultBatchSize,
		maxRetries: defaultMaxRetries,
		baseDelay:  500 * time.Millisecond,
	}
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

	batchSize := c.batchSize
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}

	agg := &protocol.IngestBatchResponse{}
	for start := 0; start < len(records); start += batchSize {
		end := start + batchSize
		if end > len(records) {
			end = len(records)
		}
		req := protocol.IngestBatchRequest{
			DeviceID: deviceID,
			Records:  records[start:end],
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
		retryable, err := c.doPost(ctx, path, body, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retryable || attempt == c.maxRetries {
			break
		}

		timer := time.NewTimer(delay)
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

func (c *Client) doPost(ctx context.Context, path string, body []byte, out any) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return true, err
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out != nil && len(respBody) > 0 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return false, err
			}
		}
		return false, nil
	}

	retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
	return retryable, fmt.Errorf("hub %s returned status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(respBody)))
}
