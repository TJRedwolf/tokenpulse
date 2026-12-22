package api

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	analyticsFilterCacheTTL    = 60 * time.Second
	analyticsFilterCacheMax    = 256
	analyticsFilterLoadTimeout = 15 * time.Second
)

type analyticsFilterCacheKey struct {
	appScope            string
	visibilityOwnersKey string
	hasArchive          bool
}

type analyticsFilterOptions struct {
	tools     []string
	rawModels []string
}

type analyticsFilterCacheEntry struct {
	value     analyticsFilterOptions
	expiresAt time.Time
}

type analyticsFilterCacheCall struct {
	done        chan struct{}
	invalidated bool
	value       analyticsFilterOptions
	err         error
}

type analyticsFilterCache struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	entries    map[analyticsFilterCacheKey]analyticsFilterCacheEntry
	inflight   map[analyticsFilterCacheKey]*analyticsFilterCacheCall
}

var defaultAnalyticsFilterCache = newAnalyticsFilterCache(analyticsFilterCacheTTL, analyticsFilterCacheMax)

func newAnalyticsFilterCache(ttl time.Duration, maxEntries int) *analyticsFilterCache {
	return &analyticsFilterCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[analyticsFilterCacheKey]analyticsFilterCacheEntry),
		inflight:   make(map[analyticsFilterCacheKey]*analyticsFilterCacheCall),
	}
}

func visibilityOwnersCacheKey(isAll bool, visibleOwners []string) string {
	if isAll {
		return "*"
	}
	if len(visibleOwners) == 0 {
		return ""
	}
	if len(visibleOwners) == 1 {
		return visibleOwners[0]
	}
	sorted := slices.Clone(visibleOwners)
	sort.Strings(sorted)
	return strings.Join(sorted, ",")
}

func (c *analyticsFilterCache) getOrLoad(
	ctx context.Context,
	key analyticsFilterCacheKey,
	loader func(context.Context) (analyticsFilterOptions, error),
) (analyticsFilterOptions, error) {
	if c == nil || c.ttl <= 0 || c.maxEntries <= 0 {
		return loader(ctx)
	}
	nowWall := time.Now()

	c.mu.Lock()
	if entry, ok := c.entries[key]; ok {
		if nowWall.Before(entry.expiresAt) {
			c.mu.Unlock()
			return entry.value, nil
		}
		delete(c.entries, key)
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.value, call.err
		case <-ctx.Done():
			return analyticsFilterOptions{}, ctx.Err()
		}
	}
	call := &analyticsFilterCacheCall{
		done: make(chan struct{}),
	}
	c.inflight[key] = call
	c.mu.Unlock()

	go func() {
		defer close(call.done)
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), analyticsFilterLoadTimeout)
		defer cancel()

		var (
			value analyticsFilterOptions
			err   error
		)
		completed := false
		defer func() {
			if r := recover(); r != nil {
				call.err = fmt.Errorf("analytics filter options load panic: %v", r)
			} else if !completed {
				call.err = fmt.Errorf("analytics filter options load aborted")
			}
			c.mu.Lock()
			if c.inflight[key] == call {
				delete(c.inflight, key)
			}
			if completed && err == nil && !call.invalidated {
				c.storeLocked(key, value, time.Now())
			}
			c.mu.Unlock()
		}()

		value, err = loader(loadCtx)
		call.value = value
		call.err = err
		completed = true
	}()

	select {
	case <-call.done:
		return call.value, call.err
	case <-ctx.Done():
		return analyticsFilterOptions{}, ctx.Err()
	}
}

func (c *analyticsFilterCache) storeLocked(key analyticsFilterCacheKey, value analyticsFilterOptions, now time.Time) {
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		for k, entry := range c.entries {
			if !now.Before(entry.expiresAt) {
				delete(c.entries, k)
			}
		}
		for len(c.entries) >= c.maxEntries {
			var (
				oldestKey analyticsFilterCacheKey
				oldestAt  time.Time
				found     bool
			)
			for k, entry := range c.entries {
				if !found || entry.expiresAt.Before(oldestAt) {
					oldestKey = k
					oldestAt = entry.expiresAt
					found = true
				}
			}
			if !found {
				break
			}
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = analyticsFilterCacheEntry{
		value:     value,
		expiresAt: now.Add(c.ttl),
	}
}

func (c *analyticsFilterCache) invalidateApp(app core.App) {
	if c == nil {
		return
	}
	scope := profileCacheAppScope(app)
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if k.appScope == scope {
			delete(c.entries, k)
		}
	}
	for k, call := range c.inflight {
		if k.appScope == scope {
			call.invalidated = true
			delete(c.inflight, k)
		}
	}
}

func visibilityKeyIncludesOwner(visKey, ownerID string) bool {
	if visKey == "*" || ownerID == "" {
		return true
	}
	if visKey == ownerID {
		return true
	}
	for _, part := range strings.Split(visKey, ",") {
		if part == ownerID {
			return true
		}
	}
	return false
}

func filterOptionsContainAll(opts analyticsFilterOptions, tools, rawModels []string) bool {
	for _, t := range tools {
		if t == "" {
			continue
		}
		if _, found := slices.BinarySearch(opts.tools, t); !found {
			return false
		}
	}
	for _, m := range rawModels {
		if m == "" {
			continue
		}
		if _, found := slices.BinarySearch(opts.rawModels, m); !found {
			return false
		}
	}
	return true
}

func (c *analyticsFilterCache) invalidateForIngest(app core.App, ownerID string, tools, rawModels []string) {
	if c == nil {
		return
	}
	scope := profileCacheAppScope(app)
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, entry := range c.entries {
		if k.appScope != scope || !visibilityKeyIncludesOwner(k.visibilityOwnersKey, ownerID) {
			continue
		}
		if !filterOptionsContainAll(entry.value, tools, rawModels) {
			delete(c.entries, k)
		}
	}
	for k, call := range c.inflight {
		if k.appScope == scope && visibilityKeyIncludesOwner(k.visibilityOwnersKey, ownerID) {
			call.invalidated = true
			delete(c.inflight, k)
		}
	}
}

// InvalidateAnalyticsFilterCache clears cached analytics filter options for the given app instance.
func InvalidateAnalyticsFilterCache(app core.App) {
	defaultAnalyticsFilterCache.invalidateApp(app)
}

func invalidateAnalyticsFilterCache(app core.App) {
	defaultAnalyticsFilterCache.invalidateApp(app)
}

func invalidateAnalyticsFilterCacheForIngest(app core.App, ownerID string, tools, rawModels []string) {
	defaultAnalyticsFilterCache.invalidateForIngest(app, ownerID, tools, rawModels)
}

func invalidateAnalyticsFilterCacheAfterDeviceDelete(e *core.RequestEvent) error {
	err := e.Next()
	if err == nil {
		invalidateAnalyticsFilterCache(e.App)
	}
	return err
}

func loadAnalyticsFilterOptionsCached(
	ctx context.Context,
	app core.App,
	isAll bool,
	visibleOwners []string,
	visWhere string,
	visParams dbx.Params,
	hasArchive bool,
) ([]string, []string, error) {
	key := analyticsFilterCacheKey{
		appScope:            profileCacheAppScope(app),
		visibilityOwnersKey: visibilityOwnersCacheKey(isAll, visibleOwners),
		hasArchive:          hasArchive,
	}
	paramsCopy := cloneParams(visParams)
	opts, err := defaultAnalyticsFilterCache.getOrLoad(ctx, key, func(loadCtx context.Context) (analyticsFilterOptions, error) {
		tools, err := queryDistinctField(loadCtx, app, "tool", visWhere, paramsCopy, hasArchive)
		if err != nil {
			return analyticsFilterOptions{}, fmt.Errorf("query distinct tools: %w", err)
		}
		rawModels, err := queryDistinctField(loadCtx, app, "model", visWhere, paramsCopy, hasArchive)
		if err != nil {
			return analyticsFilterOptions{}, fmt.Errorf("query distinct models: %w", err)
		}
		return analyticsFilterOptions{
			tools:     tools,
			rawModels: rawModels,
		}, nil
	})
	if err != nil {
		return nil, nil, err
	}
	tools := slices.Clone(opts.tools)
	if tools == nil {
		tools = []string{}
	}
	rawModels := slices.Clone(opts.rawModels)
	if rawModels == nil {
		rawModels = []string{}
	}
	return tools, rawModels, nil
}
