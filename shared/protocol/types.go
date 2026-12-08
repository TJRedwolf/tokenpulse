package protocol

import "time"

// Supported AI coding tool identifiers.
const (
	ToolClaudeCode = "claude-code"
	ToolCodex      = "codex"
	ToolGeminiCLI  = "gemini-cli"
	ToolOpenCode   = "opencode"
	ToolCline      = "cline"
	ToolRooCode    = "roo-code"
	ToolCustom     = "custom"
	ToolOTLP       = "otlp"
	ToolHook       = "hook"
)

// HeartbeatRequest is sent periodically by an agent to register or refresh its online status.
type HeartbeatRequest struct {
	DeviceID     string    `json:"device_id"`
	DeviceName   string    `json:"device_name"`
	OS           string    `json:"os,omitempty"`
	Arch         string    `json:"arch,omitempty"`
	AgentVersion string    `json:"agent_version,omitempty"`
	Timestamp    time.Time `json:"timestamp"`
}

// HeartbeatResponse acknowledges a device heartbeat from the hub.
type HeartbeatResponse struct {
	OK         bool      `json:"ok"`
	ServerTime time.Time `json:"server_time"`
	Message    string    `json:"message,omitempty"`
}

// UsageRecordDTO represents a single anonymized token-usage record transmitted from agent to hub.
type UsageRecordDTO struct {
	DedupKey         string    `json:"dedup_key"`
	Tool             string    `json:"tool"`
	Model            string    `json:"model"`
	InputTokens      int64     `json:"input_tokens"`
	OutputTokens     int64     `json:"output_tokens"`
	CacheReadTokens  int64     `json:"cache_read_tokens"`
	CacheWriteTokens int64     `json:"cache_write_tokens"`
	ProjectHash      string    `json:"project_hash,omitempty"`
	SessionHash      string    `json:"session_hash,omitempty"`
	RecordedAt       time.Time `json:"recorded_at"`
	CostUSD          *float64  `json:"cost_usd,omitempty"`
}

// IngestBatchRequest carries a batch of usage records from an agent to the hub.
type IngestBatchRequest struct {
	DeviceID string           `json:"device_id"`
	Records  []UsageRecordDTO `json:"records"`
}

// IngestBatchResponse reports the outcome of a batch ingestion request.
type IngestBatchResponse struct {
	Accepted   int      `json:"accepted"`
	Duplicates int      `json:"duplicates"`
	Rejected   int      `json:"rejected,omitempty"`
	Errors     []string `json:"errors,omitempty"`
}

// AnalyticsResponse is the aggregated dashboard payload returned by the hub.
type AnalyticsResponse struct {
	KPI        KPISummary        `json:"kpi"`
	Timeseries []TimeseriesPoint `json:"timeseries"`
	ByTool     []BreakdownItem   `json:"by_tool"`
	ByModel    []BreakdownItem   `json:"by_model"`
	ByDevice   []DeviceSummary   `json:"by_device"`
	Heatmap    []HeatmapDay      `json:"heatmap"`
	Filters    FilterOptions     `json:"filters"`
}

// KPISummary holds top-level aggregated metrics for the selected time range and filters.
type KPISummary struct {
	TotalTokens      int64   `json:"total_tokens"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	TotalCostUSD     float64 `json:"total_cost_usd"`
	RecordCount      int64   `json:"record_count"`
	ActiveDevices    int     `json:"active_devices"`
}

// TimeseriesPoint represents aggregated token usage and cost for a single time bucket.
type TimeseriesPoint struct {
	Timestamp        string  `json:"timestamp"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	TotalTokens      int64   `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

// BreakdownItem represents aggregated usage grouped by a single dimension (e.g., tool or model).
type BreakdownItem struct {
	Key              string  `json:"key"`
	Label            string  `json:"label,omitempty"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	TotalTokens      int64   `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	RecordCount      int64   `json:"record_count"`
}

// DeviceSummary describes a reporting device and its aggregated usage.
type DeviceSummary struct {
	DeviceID     string    `json:"device_id"`
	DeviceName   string    `json:"device_name"`
	OS           string    `json:"os,omitempty"`
	Arch         string    `json:"arch,omitempty"`
	AgentVersion string    `json:"agent_version,omitempty"`
	LastSeenAt   time.Time `json:"last_seen_at"`
	Online       bool      `json:"online"`
	TotalTokens  int64     `json:"total_tokens"`
	CostUSD      float64   `json:"cost_usd"`
}

// HeatmapDay represents daily activity totals for a calendar heatmap.
type HeatmapDay struct {
	Date        string  `json:"date"`
	TotalTokens int64   `json:"total_tokens"`
	CostUSD     float64 `json:"cost_usd"`
	RecordCount int64   `json:"record_count"`
}

// FilterOptions lists available filter values for the analytics UI.
type FilterOptions struct {
	Tools   []string        `json:"tools"`
	Models  []string        `json:"models"`
	Devices []DeviceSummary `json:"devices"`
}
