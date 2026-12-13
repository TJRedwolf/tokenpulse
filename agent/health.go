package main

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type toolMonitor struct {
	protocol.ToolHealth
	detectionFailed bool
	parseStreak     int
}

type collectionMonitor struct {
	mu              sync.Mutex
	startedAt       time.Time
	interval        time.Duration
	tools           map[string]*toolMonitor
	sharedRootError bool
	lastUploadAt    *time.Time
	uploadFailures  int
}

func newCollectionMonitor(list []adapters.AgentAdapter, interval time.Duration) *collectionMonitor {
	monitor := &collectionMonitor{startedAt: time.Now().UTC(), interval: interval, tools: make(map[string]*toolMonitor, len(list))}
	for _, adapter := range list {
		name := adapter.Name()
		monitor.tools[name] = &toolMonitor{ToolHealth: protocol.ToolHealth{Tool: name, Status: protocol.HealthUnknown}}
	}
	return monitor
}

func (monitor *collectionMonitor) detected(results []adapters.DetectResult, roots config.ScanRootsConfig) {
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	monitor.sharedRootError = false
	for _, result := range results {
		tool := monitor.tools[result.Tool]
		if tool == nil {
			continue
		}
		tool.Detected, tool.Readable = result.Detected, result.Readable
		tool.detectionFailed = result.Error != "" || (result.Detected && !result.Readable)
		if tool.detectionFailed && scanScope(roots, result.Tool) == store.SharedRoots {
			monitor.sharedRootError = true
			tool.detectionFailed = false
		}
		if tool.detectionFailed {
			tool.ReadErrors++
		} else if !result.Detected {
			tool.parseStreak = 0
			tool.Status = protocol.HealthNotFound
		} else if tool.Status == protocol.HealthNotFound {
			tool.Status = protocol.HealthUnknown
		}
	}
}

func (monitor *collectionMonitor) scanned(name string, diagnostics adapters.ScanDiagnostics, collected bool) {
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	tool := monitor.tools[name]
	if tool == nil {
		return
	}
	now := time.Now().UTC()
	tool.LastScanAt = &now
	tool.ReadErrors += diagnostics.ReadErrors
	if diagnostics.ParseErrors != nil {
		count := *diagnostics.ParseErrors
		tool.parseStreak += count
		if tool.ParseErrors != nil {
			count += *tool.ParseErrors
		}
		tool.ParseErrors = &count
	}
	if collected || (diagnostics.ParseErrors != nil && *diagnostics.ParseErrors > 0) {
		tool.Detected, tool.Readable, tool.detectionFailed = true, true, false
	}
	if collected {
		tool.LastCollectedAt = &now
		tool.parseStreak = 0
	}
	switch {
	case diagnostics.ReadErrors > 0:
		tool.Status = protocol.HealthReadError
	case !tool.Detected:
		tool.Status = protocol.HealthNotFound
	case tool.parseStreak >= 2:
		tool.Status = protocol.HealthParseError
	case collected:
		tool.Status = protocol.HealthOK
	case diagnostics.ParseErrors != nil && *diagnostics.ParseErrors > 0:
		tool.Status = protocol.HealthUnknown
	default:
		tool.Status = protocol.HealthIdle
	}
}

func (monitor *collectionMonitor) uploaded(confirmed bool) {
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	if !confirmed {
		monitor.uploadFailures++
		return
	}
	now := time.Now().UTC()
	monitor.lastUploadAt = &now
	monitor.uploadFailures = 0
}

func (monitor *collectionMonitor) snapshot(pending int) *protocol.CollectionHealth {
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	health := &protocol.CollectionHealth{
		StartedAt:           monitor.startedAt,
		HeartbeatIntervalMS: max(1, monitor.interval.Milliseconds()),
		LastUploadAt:        monitor.lastUploadAt,
		PendingRecords:      pending,
		UploadFailures:      monitor.uploadFailures,
		SharedRootError:     monitor.sharedRootError,
		Tools:               make([]protocol.ToolHealth, 0, len(monitor.tools)),
	}
	for _, tool := range monitor.tools {
		state := tool.ToolHealth
		if tool.detectionFailed {
			state.Status = protocol.HealthReadError
		}
		health.Tools = append(health.Tools, state)
	}
	slices.SortFunc(health.Tools, func(left, right protocol.ToolHealth) int { return strings.Compare(left.Tool, right.Tool) })
	if protocol.ValidateCollectionHealth(health) != nil {
		return nil
	}
	return health
}
