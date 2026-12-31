package protocol

import "time"

// Supported AI coding tool identifiers.
const (
	ToolClaudeCode      = "claude-code"
	ToolCodex           = "codex"
	ToolGeminiCLI       = "gemini-cli"
	ToolOpenCode        = "opencode"
	ToolCline           = "cline"
	ToolRooCode         = "roo-code"
	ToolAntigravity     = "antigravity"
	ToolPi              = "pi"
	ToolHermes          = "hermes"
	ToolCursor          = "cursor"
	ToolKiloCode        = "kilocode"
	ToolOpenClaw        = "openclaw"
	ToolCopilot         = "copilot"
	ToolKimi            = "kimi"
	ToolCodeBuddy       = "codebuddy"
	ToolWorkBuddy       = "workbuddy"
	ToolDeepSeekHarness = "deepseek-harness"
	ToolCodeFuse        = "codefuse"
	ToolQoder           = "qoder"
	ToolGrok            = "grok"
	ToolZed             = "zed"
	ToolGoose           = "goose"
	ToolZCode           = "zcode"
	ToolKiro            = "kiro"
	ToolOMP             = "omp"
	ToolCraft           = "craft"
	ToolDroid           = "droid"
	ToolDevin           = "devin"
	ToolMiniMaxCode     = "minimax-code"
	ToolRaft            = "raft"
	ToolCindy           = "cindy"
	ToolStepCode        = "stepcode"
	ToolAlma            = "alma"
	ToolCatPaw          = "catpaw"
	ToolDim             = "dim"
	ToolLiveAgent       = "liveagent"
	ToolOpenMausBot     = "openmausbot"
	ToolCustom          = "custom"
	ToolOTLP            = "otlp"
	ToolHook            = "hook"
)

// Agent and Hub deployment modes.
const (
	DeployModeDocker  = "docker"
	DeployModeBinary  = "binary"
	DeployModeUnknown = "unknown"
)

// Self-update status values reported by agents and hub.
const (
	UpdateStatusIdle        = ""
	UpdateStatusPending     = "pending"
	UpdateStatusDownloading = "downloading"
	UpdateStatusApplying    = "applying"
	UpdateStatusSucceeded   = "succeeded"
	UpdateStatusFailed      = "failed"
)

// HeartbeatRequest is sent periodically by an agent to register or refresh its online status.
type HeartbeatRequest struct {
	DeviceID            string    `json:"device_id"`
	DeviceName          string    `json:"device_name"`
	OS                  string    `json:"os,omitempty"`
	OSDistro            string    `json:"os_distro,omitempty"`
	Arch                string    `json:"arch,omitempty"`
	AgentVersion        string    `json:"agent_version,omitempty"`
	ActiveTools         []string  `json:"active_tools,omitzero"` // nil preserves the previous snapshot, [] clears it.
	Offline             bool      `json:"offline,omitempty"`
	Timestamp           time.Time `json:"timestamp"`
	DeployMode          string    `json:"deploy_mode,omitempty"`
	CanSelfUpdate       *bool     `json:"can_self_update,omitempty"`
	UpdateStatus        string    `json:"update_status,omitempty"`
	UpdateError         string    `json:"update_error,omitempty"`
	UpdateTargetVersion string    `json:"update_target_version,omitempty"`

	CollectionHealth *CollectionHealth `json:"collection_health,omitempty"`
}

// AgentUpdateCommand instructs an agent to self-update to a target version.
type AgentUpdateCommand struct {
	TargetVersion string `json:"target_version"`
	DownloadURL   string `json:"download_url"`
	ChecksumURL   string `json:"checksum_url,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
}

// HeartbeatResponse acknowledges a device heartbeat from the hub.
type HeartbeatResponse struct {
	OK            bool                `json:"ok"`
	DeviceID      string              `json:"device_id,omitempty"`
	ServerTime    time.Time           `json:"server_time"`
	Message       string              `json:"message,omitempty"`
	UpdateCommand *AgentUpdateCommand `json:"update_command,omitempty"`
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
	Period          AnalyticsPeriod      `json:"period"`
	Previous        *AnalyticsPrevious   `json:"previous,omitempty"`
	KPI             KPISummary           `json:"kpi"`
	Timeseries      []TimeseriesPoint    `json:"timeseries"`
	ToolTimeseries  []DimensionSeries    `json:"tool_timeseries,omitempty"`
	ModelTimeseries []DimensionSeries    `json:"model_timeseries,omitempty"`
	ByTool          []BreakdownItem      `json:"by_tool"`
	ByModel         []BreakdownItem      `json:"by_model"`
	ByToolModel     []ToolModelBreakdown `json:"by_tool_model,omitempty"`
	ByOwner         []OwnerSummary       `json:"by_owner,omitempty"`
	ByProject       []BreakdownItem      `json:"by_project,omitempty"`
	BySession       []SessionUsage       `json:"by_session,omitempty"`
	Detail          *UsageDetail         `json:"detail,omitempty"`
	ByDevice        []DeviceSummary      `json:"by_device"`
	Heatmap         []HeatmapDay         `json:"heatmap"`
	ActivityRhythm  []ActivitySlot       `json:"activity_rhythm"`
	Filters         FilterOptions        `json:"filters"`
	PricingCoverage *PricingCoverage     `json:"pricing_coverage,omitempty"`
}

type SessionUsage struct {
	Key         string `json:"key"`
	DeviceID    string `json:"device_id"`
	Tool        string `json:"tool"`
	TotalTokens int64  `json:"total_tokens"`
	RecordCount int64  `json:"record_count"`
	FirstAt     string `json:"first_at"`
	LastAt      string `json:"last_at"`
}

type UsageDetail struct {
	FirstAt                   string `json:"first_at,omitempty"`
	LastAt                    string `json:"last_at,omitempty"`
	Archived                  bool   `json:"archived"`
	PreviousArchived          bool   `json:"previous_archived,omitempty"`
	ProjectsTruncated         bool   `json:"projects_truncated"`
	SessionsTruncated         bool   `json:"sessions_truncated"`
	UnidentifiedSessionTokens int64  `json:"unidentified_session_tokens"`
}

type PricingCoverage struct {
	ReportedTokens  int64           `json:"reported_tokens"`
	EstimatedTokens int64           `json:"estimated_tokens"`
	UnpricedTokens  int64           `json:"unpriced_tokens"`
	ArchivedTokens  int64           `json:"archived_tokens"`
	CoverageRate    *float64        `json:"coverage_rate"`
	UnpricedModels  []UnpricedModel `json:"unpriced_models"`
}

type UnpricedModel struct {
	Model       string `json:"model"`
	TotalTokens int64  `json:"total_tokens"`
}

type AnalyticsPeriod struct {
	From        string `json:"from,omitempty"`
	To          string `json:"to"`
	TZ          string `json:"tz"`
	Bucket      string `json:"bucket"`
	Approximate bool   `json:"approximate"`
}

type AnalyticsPrevious struct {
	Period          AnalyticsPeriod   `json:"period"`
	KPI             KPISummary        `json:"kpi"`
	Timeseries      []TimeseriesPoint `json:"timeseries"`
	Available       bool              `json:"available"`
	PricingCoverage *PricingCoverage  `json:"pricing_coverage,omitempty"`
}

// KPISummary holds top-level aggregated metrics for the selected time range and filters.
type KPISummary struct {
	TotalTokens           int64   `json:"total_tokens"`
	InputTokens           int64   `json:"input_tokens"`
	OutputTokens          int64   `json:"output_tokens"`
	CacheReadTokens       int64   `json:"cache_read_tokens"`
	CacheWriteTokens      int64   `json:"cache_write_tokens"`
	TotalCostUSD          float64 `json:"total_cost_usd"`
	InputCostUSD          float64 `json:"input_cost_usd,omitempty"`
	OutputCostUSD         float64 `json:"output_cost_usd,omitempty"`
	CacheReadCostUSD      float64 `json:"cache_read_cost_usd,omitempty"`
	CacheWriteCostUSD     float64 `json:"cache_write_cost_usd,omitempty"`
	CostUnavailable       bool    `json:"cost_unavailable,omitempty"`
	PartialCost           bool    `json:"partial_cost,omitempty"`
	RecordCount           int64   `json:"record_count"`
	ActiveDevices         int     `json:"active_devices"`
	CacheHitRate          float64 `json:"cache_hit_rate"`
	CacheSavingsUSD       float64 `json:"cache_savings_usd"`
	BurnRateTokensPerHour float64 `json:"burn_rate_tokens_per_hour"`
}

// TimeseriesPoint represents aggregated token usage and cost for a single time bucket.
type TimeseriesPoint struct {
	Timestamp         string  `json:"timestamp"`
	InputTokens       int64   `json:"input_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	CacheReadTokens   int64   `json:"cache_read_tokens"`
	CacheWriteTokens  int64   `json:"cache_write_tokens"`
	TotalTokens       int64   `json:"total_tokens"`
	CostUSD           float64 `json:"cost_usd"`
	InputCostUSD      float64 `json:"input_cost_usd,omitempty"`
	OutputCostUSD     float64 `json:"output_cost_usd,omitempty"`
	CacheReadCostUSD  float64 `json:"cache_read_cost_usd,omitempty"`
	CacheWriteCostUSD float64 `json:"cache_write_cost_usd,omitempty"`
	CostUnavailable   bool    `json:"cost_unavailable,omitempty"`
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
	CostUnavailable  bool    `json:"cost_unavailable,omitempty"`
	PartialCost      bool    `json:"partial_cost,omitempty"`
	CacheSavingsUSD  float64 `json:"cache_savings_usd,omitempty"`
	RecordCount      int64   `json:"record_count"`
}

// ToolModelBreakdown represents aggregated usage for a single (tool, canonical model) pair.
type ToolModelBreakdown struct {
	Tool              string  `json:"tool"`
	Model             string  `json:"model"`
	InputTokens       int64   `json:"input_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	CacheReadTokens   int64   `json:"cache_read_tokens"`
	CacheWriteTokens  int64   `json:"cache_write_tokens"`
	TotalTokens       int64   `json:"total_tokens"`
	CostUSD           float64 `json:"cost_usd"`
	InputCostUSD      float64 `json:"input_cost_usd,omitempty"`
	OutputCostUSD     float64 `json:"output_cost_usd,omitempty"`
	CacheReadCostUSD  float64 `json:"cache_read_cost_usd,omitempty"`
	CacheWriteCostUSD float64 `json:"cache_write_cost_usd,omitempty"`
	CostUnavailable   bool    `json:"cost_unavailable,omitempty"`
	PartialCost       bool    `json:"partial_cost,omitempty"`
	CacheSavingsUSD   float64 `json:"cache_savings_usd,omitempty"`
	RecordCount       int64   `json:"record_count"`
}

// SeriesPoint holds aggregated tokens and cost for one time bucket within a dimension series.
type SeriesPoint struct {
	Timestamp       string  `json:"timestamp"`
	TotalTokens     int64   `json:"total_tokens"`
	CostUSD         float64 `json:"cost_usd"`
	CostUnavailable bool    `json:"cost_unavailable,omitempty"`
}

// DimensionSeries represents a time-series breakdown for a single tool or canonical model.
type DimensionSeries struct {
	Key    string        `json:"key"`
	Label  string        `json:"label,omitempty"`
	Points []SeriesPoint `json:"points"`
}

// OwnerSummary represents aggregated usage grouped by visible user/member.
type OwnerSummary struct {
	OwnerID          string  `json:"owner_id"`
	OwnerName        string  `json:"owner_name"`
	Email            string  `json:"email,omitempty"`
	TeamGroup        string  `json:"team_group,omitempty"`
	DeviceCount      int     `json:"device_count"`
	OnlineDevices    int     `json:"online_devices"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	TotalTokens      int64   `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	CostUnavailable  bool    `json:"cost_unavailable,omitempty"`
	PartialCost      bool    `json:"partial_cost,omitempty"`
	CacheSavingsUSD  float64 `json:"cache_savings_usd,omitempty"`
	RecordCount      int64   `json:"record_count"`
}

// DeviceHealthSummary is a redacted, owner/admin-only summary of a device's collection health.
type DeviceHealthSummary struct {
	Status          string   `json:"status"` // "ok" | "warning" | "error" | "historical" | "unknown"
	IssueCount      int      `json:"issue_count,omitempty"`
	IssueCodes      []string `json:"issue_codes,omitempty"`
	SharedRootError bool     `json:"shared_root_error,omitempty"`
	UploadFailures  int      `json:"upload_failures,omitempty"`
	ErrorTools      []string `json:"error_tools,omitempty"`
}

// DeviceSummary describes a reporting device and its aggregated usage.
type DeviceSummary struct {
	DeviceID             string               `json:"device_id"`
	DeviceName           string               `json:"device_name"`
	OS                   string               `json:"os,omitempty"`
	OSDistro             string               `json:"os_distro,omitempty"`
	Arch                 string               `json:"arch,omitempty"`
	AgentVersion         string               `json:"agent_version,omitempty"`
	LastSeenAt           *time.Time           `json:"last_seen_at,omitempty"`
	Online               bool                 `json:"online"`
	Disabled             bool                 `json:"disabled,omitempty"`
	TotalTokens          int64                `json:"total_tokens"`
	CostUSD              float64              `json:"cost_usd"`
	CostUnavailable      bool                 `json:"cost_unavailable,omitempty"`
	PartialCost          bool                 `json:"partial_cost,omitempty"`
	TodayTokens          int64                `json:"today_tokens"`
	TodayCostUSD         float64              `json:"today_cost_usd"`
	TodayCostUnavailable bool                 `json:"today_cost_unavailable,omitempty"`
	TodayPartialCost     bool                 `json:"today_partial_cost,omitempty"`
	GroupName            string               `json:"group_name,omitempty"`
	Tags                 []string             `json:"tags,omitempty"`
	Owner                string               `json:"owner,omitempty"`
	OwnerName            string               `json:"owner_name,omitempty"`
	ActiveTools          []string             `json:"active_tools,omitempty"`
	DeployMode           string               `json:"deploy_mode,omitempty"`
	CanSelfUpdate        bool                 `json:"can_self_update,omitempty"`
	DesiredVersion       string               `json:"desired_version,omitempty"`
	UpdateStatus         string               `json:"update_status,omitempty"`
	UpdateError          string               `json:"update_error,omitempty"`
	Sparkline24h         []int64              `json:"sparkline_24h,omitempty"`
	HealthSummary        *DeviceHealthSummary `json:"health_summary,omitempty"`
}

// HeatmapDay represents daily activity totals for a calendar heatmap.
type HeatmapDay struct {
	Date            string  `json:"date"`
	TotalTokens     int64   `json:"total_tokens"`
	CostUSD         float64 `json:"cost_usd"`
	CostUnavailable bool    `json:"cost_unavailable,omitempty"`
	RecordCount     int64   `json:"record_count"`
}

// ActivitySlot represents aggregated usage for a local weekday and hour-of-day (7x24 matrix).
// Weekday uses ISO order (0=Monday .. 6=Sunday); Hour is 0..23 in the query's resolved timezone.
type ActivitySlot struct {
	Weekday         int     `json:"weekday"`
	Hour            int     `json:"hour"`
	TotalTokens     int64   `json:"total_tokens"`
	CostUSD         float64 `json:"cost_usd"`
	CostUnavailable bool    `json:"cost_unavailable,omitempty"`
	RecordCount     int64   `json:"record_count"`
}

// OwnerFilterOption identifies an owner available in analytics filters.
type OwnerFilterOption struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Email     string `json:"email,omitempty"`
	TeamGroup string `json:"team_group,omitempty"`
}

// FilterOptions lists available filter values for the analytics UI.
type FilterOptions struct {
	Tools   []string            `json:"tools"`
	Models  []string            `json:"models"`
	Devices []DeviceSummary     `json:"devices"`
	Groups  []string            `json:"groups,omitempty"`
	Tags    []string            `json:"tags,omitempty"`
	Owners  []OwnerFilterOption `json:"owners,omitempty"`
}

// DeviceDTO represents a device returned by the Hub device management API.
type DeviceDTO struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Owner          string     `json:"owner"`
	GroupName      string     `json:"group_name,omitempty"`
	Tags           []string   `json:"tags,omitempty"`
	OS             string     `json:"os,omitempty"`
	OSDistro       string     `json:"os_distro,omitempty"`
	Arch           string     `json:"arch,omitempty"`
	AgentVersion   string     `json:"agent_version,omitempty"`
	ActiveTools    []string   `json:"active_tools,omitempty"`
	LastSeen       *time.Time `json:"last_seen,omitempty"`
	Online         bool       `json:"online"`
	Disabled       bool       `json:"disabled,omitempty"`
	DeployMode     string     `json:"deploy_mode,omitempty"`
	CanSelfUpdate  bool       `json:"can_self_update,omitempty"`
	DesiredVersion string     `json:"desired_version,omitempty"`
	UpdateStatus   string     `json:"update_status,omitempty"`
	UpdateError    string     `json:"update_error,omitempty"`
}

// CreateDeviceRequest creates a new device and issues a one-time Bearer token.
type CreateDeviceRequest struct {
	Name      string   `json:"name"`
	GroupName string   `json:"group_name,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

// CreateDeviceResponse returns the created device metadata and its one-time plaintext token.
type CreateDeviceResponse struct {
	DeviceID    string   `json:"device_id"`
	DeviceToken string   `json:"device_token"`
	Name        string   `json:"name"`
	GroupName   string   `json:"group_name,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// UpdateDeviceRequest updates editable device metadata or enabled state.
type UpdateDeviceRequest struct {
	Name      *string  `json:"name,omitempty"`
	GroupName *string  `json:"group_name,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Disabled  *bool    `json:"disabled,omitempty"`
}

// RotateDeviceTokenResponse returns the newly issued one-time Bearer token for an existing device.
type RotateDeviceTokenResponse struct {
	DeviceID    string `json:"device_id"`
	DeviceToken string `json:"device_token"`
}

// UserProfileDTO represents the authenticated user's profile and team sharing settings.
type UserProfileDTO struct {
	ID             string            `json:"id"`
	Email          string            `json:"email"`
	Name           string            `json:"name,omitempty"`
	Role           string            `json:"role"`
	TeamGroup      string            `json:"team_group,omitempty"`
	ShareTeamView  bool              `json:"share_team_view"`
	ProjectAliases map[string]string `json:"project_aliases,omitempty"`
}

// UpdateProfileRequest updates editable fields on the current authenticated user.
type UpdateProfileRequest struct {
	Name           *string           `json:"name,omitempty"`
	ShareTeamView  *bool             `json:"share_team_view,omitempty"`
	ProjectAliases map[string]string `json:"project_aliases,omitempty"`
}

type ProfileCardQuery struct {
	Kind          string `json:"kind"`
	TimeZone      string `json:"tz"`
	Locale        string `json:"locale"`
	Theme         string `json:"theme"`
	Skin          string `json:"skin,omitempty"`
	Accent        string `json:"accent,omitempty"`
	Compact       bool   `json:"compact,omitempty"`
	Metric        string `json:"metric,omitempty"`
	Range         string `json:"range,omitempty"`
	ShowCost      bool   `json:"show_cost,omitempty"`
	HideBorder    bool   `json:"hide_border,omitempty"`
	TransparentBg bool   `json:"transparent_bg,omitempty"`
}

type ProfilePageSettings struct {
	Enabled        bool     `json:"enabled"`
	Username       string   `json:"username"`
	Nickname       string   `json:"nickname"`
	Bio            string   `json:"bio"`
	Website        string   `json:"website"`
	TimeZone       string   `json:"tz"`
	Overview       bool     `json:"overview"`
	Stats          bool     `json:"stats"`
	Heatmap        bool     `json:"heatmap"`
	Tools          bool     `json:"tools"`
	Models         bool     `json:"models"`
	Trend          bool     `json:"trend"`
	Badge          bool     `json:"badge"`
	BadgeMetrics   []string `json:"badge_metrics,omitempty"`
	BreakdownRange string   `json:"breakdown_range"`
	ShowCost       bool     `json:"show_cost"`
	Theme          string   `json:"theme,omitempty"`
	Skin           string   `json:"skin,omitempty"`
	Accent         string   `json:"accent,omitempty"`
	Compact        bool     `json:"compact,omitempty"`
	HideBorder     bool     `json:"hide_border,omitempty"`
	TransparentBg  bool     `json:"transparent_bg,omitempty"`
}

// SyncPricingResponse reports the outcome of a manual LiteLLM pricing sync.
type SyncPricingResponse struct {
	OK         bool `json:"ok"`
	Synced     int  `json:"synced"`
	Backfilled int  `json:"backfilled"`
}

// ModelPriceDTO represents a model's per-token pricing configuration.
type ModelPriceDTO struct {
	Model                  string    `json:"model"`
	InputCostPerToken      float64   `json:"input_cost_per_token"`
	OutputCostPerToken     float64   `json:"output_cost_per_token"`
	CacheReadCostPerToken  float64   `json:"cache_read_cost_per_token"`
	CacheReadPriceSet      bool      `json:"cache_read_price_set"`
	CacheWriteCostPerToken float64   `json:"cache_write_cost_per_token"`
	Source                 string    `json:"source"`
	IsOverride             bool      `json:"is_override"`
	UpdatedAt              time.Time `json:"updated_at"`
}

// UpdateModelPriceRequest creates or overrides pricing for a specific model.
type UpdateModelPriceRequest struct {
	Model                  string  `json:"model"`
	InputCostPerToken      float64 `json:"input_cost_per_token"`
	OutputCostPerToken     float64 `json:"output_cost_per_token"`
	CacheReadCostPerToken  float64 `json:"cache_read_cost_per_token"`
	CacheReadPriceSet      bool    `json:"cache_read_price_set,omitempty"`
	CacheWriteCostPerToken float64 `json:"cache_write_cost_per_token"`
	IsOverride             *bool   `json:"is_override,omitempty"`
}

// ReleaseNoteDTO describes a GitHub release entry for the Update Center changelog.
type ReleaseNoteDTO struct {
	Version     string    `json:"version"`
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
}

// HubUpdateInfo describes the Hub's current version, update availability, and self-update capability.
type HubUpdateInfo struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	DeployMode      string `json:"deploy_mode"`
	CanSelfUpdate   bool   `json:"can_self_update"`
	WebhookEnabled  bool   `json:"webhook_enabled"`
	UpdateStatus    string `json:"update_status,omitempty"`
	UpdateError     string `json:"update_error,omitempty"`
}

// UpdatesResponse is the payload returned by GET /api/tokenpulse/updates.
type UpdatesResponse struct {
	Hub             HubUpdateInfo    `json:"hub"`
	LatestRelease   *ReleaseNoteDTO  `json:"latest_release,omitempty"`
	Changelog       []ReleaseNoteDTO `json:"changelog,omitempty"`
	CheckedAt       *time.Time       `json:"checked_at,omitempty"`
	CheckEnabled    bool             `json:"check_enabled"`
	CheckError      string           `json:"check_error,omitempty"`
	OutdatedDevices int              `json:"outdated_devices"`
}

// TriggerUpdateRequest requests an update for the Hub or one or more agents.
type TriggerUpdateRequest struct {
	TargetVersion string `json:"target_version,omitempty"`
}

// TriggerUpdateResponse reports the outcome of an update trigger request.
type TriggerUpdateResponse struct {
	OK            bool   `json:"ok"`
	TargetVersion string `json:"target_version,omitempty"`
	Status        string `json:"status,omitempty"`
	Message       string `json:"message,omitempty"`
	Triggered     int    `json:"triggered"`
	Skipped       int    `json:"skipped"`
}

// Notification channel, budget, and report schedule constants.
const (
	NotifyChannelWebhook  = "webhook"
	NotifyChannelTelegram = "telegram"
	NotifyChannelFeishu   = "feishu"
	NotifyChannelWeCom    = "wecom"
	NotifyChannelDingTalk = "dingtalk"
	NotifyChannelDiscord  = "discord"

	NotifyScopePersonal = "personal"
	NotifyScopeTeam     = "team"
	NotifyScopeGlobal   = "global"

	BudgetMetricTokens = "tokens"
	BudgetMetricCost   = "cost"

	BudgetPeriodDay   = "day"
	BudgetPeriodWeek  = "week"
	BudgetPeriodMonth = "month"

	ReportFrequencyDaily   = "daily"
	ReportFrequencyWeekly  = "weekly"
	ReportFrequencyMonthly = "monthly"
)

// NotificationChannelDTO represents a sanitized notification channel returned to the Web UI.
// Secrets and raw webhook URLs are never exposed.
type NotificationChannelDTO struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Type       string     `json:"type"`
	URLMasked  string     `json:"url_masked,omitempty"`
	ChatID     string     `json:"chat_id,omitempty"`
	SecretSet  bool       `json:"secret_set"`
	Enabled    bool       `json:"enabled"`
	LastStatus string     `json:"last_status,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
	LastSentAt *time.Time `json:"last_sent_at,omitempty"`
}

// UpsertNotificationChannelRequest creates or updates a user-owned notification channel.
type UpsertNotificationChannelRequest struct {
	Name    *string `json:"name,omitempty"`
	Type    *string `json:"type,omitempty"`
	URL     *string `json:"url,omitempty"`
	ChatID  *string `json:"chat_id,omitempty"`
	Secret  *string `json:"secret,omitempty"`
	Enabled *bool   `json:"enabled,omitempty"`
}

// NotificationActionResponse reports the result of a test or immediate send action.
type NotificationActionResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// BudgetDTO represents a budget and threshold alert configuration.
type BudgetDTO struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Scope      string   `json:"scope"`
	TeamGroup  string   `json:"team_group,omitempty"`
	Metric     string   `json:"metric"`
	Period     string   `json:"period"`
	Limit      float64  `json:"limit"`
	Thresholds []int    `json:"thresholds"`
	TZ         string   `json:"tz"`
	Locale     string   `json:"locale"`
	ChannelIDs []string `json:"channel_ids"`
	Enabled    bool     `json:"enabled"`
	LastError  string   `json:"last_error,omitempty"`
}

// UpsertBudgetRequest creates or updates a budget alert rule.
type UpsertBudgetRequest struct {
	Name       *string  `json:"name,omitempty"`
	Scope      *string  `json:"scope,omitempty"`
	TeamGroup  *string  `json:"team_group,omitempty"`
	Metric     *string  `json:"metric,omitempty"`
	Period     *string  `json:"period,omitempty"`
	Limit      *float64 `json:"limit,omitempty"`
	Thresholds []int    `json:"thresholds,omitempty"`
	TZ         *string  `json:"tz,omitempty"`
	Locale     *string  `json:"locale,omitempty"`
	ChannelIDs []string `json:"channel_ids,omitempty"`
	Enabled    *bool    `json:"enabled,omitempty"`
}

// BudgetStatus represents live progress of an enabled budget visible to the current user.
type BudgetStatus struct {
	BudgetID        string  `json:"budget_id"`
	Name            string  `json:"name"`
	Scope           string  `json:"scope"`
	TeamGroup       string  `json:"team_group,omitempty"`
	Metric          string  `json:"metric"`
	Period          string  `json:"period"`
	Limit           float64 `json:"limit"`
	Used            float64 `json:"used"`
	Ratio           float64 `json:"ratio"`
	PeriodStart     string  `json:"period_start"`
	PeriodEnd       string  `json:"period_end"`
	Approximate     bool    `json:"approximate"`
	CostUnavailable bool    `json:"cost_unavailable,omitempty"`
	PartialCost     bool    `json:"partial_cost,omitempty"`
}

// ReportScheduleDTO represents a scheduled daily, weekly, or monthly usage digest configuration.
type ReportScheduleDTO struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Scope       string     `json:"scope"`
	TeamGroup   string     `json:"team_group,omitempty"`
	Frequency   string     `json:"frequency"`
	Hour        int        `json:"hour"`
	Weekday     int        `json:"weekday"`
	MonthDay    int        `json:"month_day,omitempty"`
	TZ          string     `json:"tz"`
	IncludeCost bool       `json:"include_cost"`
	Locale      string     `json:"locale"`
	ChannelIDs  []string   `json:"channel_ids"`
	Enabled     bool       `json:"enabled"`
	LastSentAt  *time.Time `json:"last_sent_at,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}

// UpsertReportScheduleRequest creates or updates a scheduled usage report.
type UpsertReportScheduleRequest struct {
	Name        *string  `json:"name,omitempty"`
	Scope       *string  `json:"scope,omitempty"`
	TeamGroup   *string  `json:"team_group,omitempty"`
	Frequency   *string  `json:"frequency,omitempty"`
	Hour        *int     `json:"hour,omitempty"`
	Weekday     *int     `json:"weekday,omitempty"`
	MonthDay    *int     `json:"month_day,omitempty"`
	TZ          *string  `json:"tz,omitempty"`
	IncludeCost *bool    `json:"include_cost,omitempty"`
	Locale      *string  `json:"locale,omitempty"`
	ChannelIDs  []string `json:"channel_ids,omitempty"`
	Enabled     *bool    `json:"enabled,omitempty"`
}

// DeviceAlertDTO represents a device offline and persistent collection health alert rule.
type DeviceAlertDTO struct {
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	Scope               string     `json:"scope"`
	DeviceIDs           []string   `json:"device_ids"`
	OfflineMinutes      int        `json:"offline_minutes"`
	NotifyRecovery      bool       `json:"notify_recovery"`
	IncludeHealthErrors bool       `json:"include_health_errors"`
	TZ                  string     `json:"tz"`
	Locale              string     `json:"locale"`
	ChannelIDs          []string   `json:"channel_ids"`
	Enabled             bool       `json:"enabled"`
	LastTriggeredAt     *time.Time `json:"last_triggered_at,omitempty"`
	LastError           string     `json:"last_error,omitempty"`
}

// UpsertDeviceAlertRequest creates or updates a device health alert rule.
type UpsertDeviceAlertRequest struct {
	Name                *string  `json:"name,omitempty"`
	Scope               *string  `json:"scope,omitempty"`
	DeviceIDs           []string `json:"device_ids,omitempty"`
	OfflineMinutes      *int     `json:"offline_minutes,omitempty"`
	NotifyRecovery      *bool    `json:"notify_recovery,omitempty"`
	IncludeHealthErrors *bool    `json:"include_health_errors,omitempty"`
	TZ                  *string  `json:"tz,omitempty"`
	Locale              *string  `json:"locale,omitempty"`
	ChannelIDs          []string `json:"channel_ids,omitempty"`
	Enabled             *bool    `json:"enabled,omitempty"`
}
