package protocol

import (
	"errors"
	"math"
	"time"
)

const (
	HealthUnknown    = "unknown"
	HealthNotFound   = "not_found"
	HealthIdle       = "idle"
	HealthOK         = "ok"
	HealthReadError  = "read_error"
	HealthParseError = "parse_error"
)

type ToolHealth struct {
	Tool            string     `json:"tool"`
	Detected        bool       `json:"detected"`
	Readable        bool       `json:"readable"`
	Status          string     `json:"status"`
	LastScanAt      *time.Time `json:"last_scan_at,omitempty"`
	LastCollectedAt *time.Time `json:"last_collected_at,omitempty"`
	ReadErrors      int        `json:"read_errors"`
	ParseErrors     *int       `json:"parse_errors,omitempty"`
}

type CollectionHealth struct {
	StartedAt           time.Time    `json:"started_at"`
	HeartbeatIntervalMS int64        `json:"heartbeat_interval_ms,omitempty"`
	LastUploadAt        *time.Time   `json:"last_upload_at,omitempty"`
	PendingRecords      int          `json:"pending_records"`
	UploadFailures      int          `json:"upload_failures"`
	SharedRootError     bool         `json:"shared_root_error,omitempty"`
	Tools               []ToolHealth `json:"tools"`
}

type DeviceHealthResponse struct {
	Online           bool              `json:"online"`
	Disabled         bool              `json:"disabled"`
	Historical       bool              `json:"historical"`
	LastSeenAt       *time.Time        `json:"last_seen_at,omitempty"`
	ReceivedAt       *time.Time        `json:"received_at,omitempty"`
	CollectionHealth *CollectionHealth `json:"collection_health,omitempty"`
}

func knownHealthTool(tool string) bool {
	switch tool {
	case ToolClaudeCode, ToolCodex, ToolGeminiCLI, ToolOpenCode, ToolCline, ToolRooCode,
		ToolAntigravity, ToolPi, ToolHermes, ToolCursor, ToolKiloCode, ToolOpenClaw,
		ToolCopilot, ToolKimi, ToolCodeBuddy, ToolWorkBuddy, ToolDeepSeekHarness,
		ToolCodeFuse, ToolQoder, ToolGrok, ToolZed, ToolGoose, ToolZCode, ToolKiro,
		ToolOMP, ToolCraft, ToolDroid, ToolDevin, ToolMiniMaxCode, ToolRaft, ToolCindy,
		ToolStepCode, ToolAlma, ToolCatPaw, ToolDim, ToolLiveAgent, ToolOpenMausBot, ToolCustom:
		return true
	}
	return false
}

func ValidateCollectionHealth(health *CollectionHealth) error {
	validCount := func(count int) bool { return count >= 0 && count <= math.MaxInt32 }
	validTime := func(stamp *time.Time) bool {
		if stamp == nil {
			return true
		}
		if stamp.IsZero() {
			return false
		}
		year := stamp.UTC().Year()
		return year >= 1970 && year <= 2200
	}
	if health == nil || !validTime(&health.StartedAt) || !validTime(health.LastUploadAt) ||
		health.HeartbeatIntervalMS < 0 || health.HeartbeatIntervalMS > math.MaxInt64/int64(3*time.Millisecond) ||
		!validCount(health.PendingRecords) || !validCount(health.UploadFailures) ||
		health.Tools == nil || len(health.Tools) > 64 {
		return errors.New("invalid collection health snapshot")
	}
	seen := make(map[string]bool, len(health.Tools))
	for _, tool := range health.Tools {
		if !knownHealthTool(tool.Tool) || seen[tool.Tool] {
			return errors.New("invalid or duplicate health tool")
		}
		seen[tool.Tool] = true
		switch tool.Status {
		case HealthUnknown, HealthNotFound, HealthIdle, HealthOK, HealthReadError, HealthParseError:
		default:
			return errors.New("invalid collection status")
		}
		if !validTime(tool.LastScanAt) || !validTime(tool.LastCollectedAt) ||
			!validCount(tool.ReadErrors) || (tool.ParseErrors != nil && !validCount(*tool.ParseErrors)) {
			return errors.New("invalid collection metrics")
		}
	}
	return nil
}
