package adapters

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

func xdgDataDir(app string) string {
	if strings.TrimSpace(os.Getenv("AGENT_HOST_HOME")) == "" {
		if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
			return filepath.Join(xdg, app)
		}
	}
	return filepath.Join("~/.local/share", app)
}

func ideAppGlobalStorageFile(appNames []string, relPath ...string) []string {
	hostHomeOverride := strings.TrimSpace(os.Getenv("AGENT_HOST_HOME")) != ""
	xdgConfig := ""
	if !hostHomeOverride {
		xdgConfig = strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	}
	var roots []string
	for _, app := range appNames {
		configBase := "~/.config"
		if xdgConfig != "" {
			configBase = xdgConfig
		}
		linuxElems := append([]string{configBase, app}, relPath...)
		macElems := append([]string{"~/Library/Application Support", app}, relPath...)
		roots = append(roots, filepath.Join(linuxElems...), filepath.Join(macElems...))
		if !hostHomeOverride {
			if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
				winElems := append([]string{appData, app}, relPath...)
				roots = append(roots, filepath.Join(winElems...))
			}
		}
	}
	return roots
}

func ideGlobalStorageRoots(extID string) []string {
	return ideAppGlobalStorageFile([]string{"Code", "Cursor", "Windsurf", "VSCodium", "CodeBuddy"}, "User", "globalStorage", extID)
}

func scanHomeDir() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_HOST_HOME")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func expandHome(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home := scanHomeDir()
		if home == "" {
			return p
		}
		if p == "~" {
			return home
		}
		return filepath.Join(home, p[2:])
	}
	return p
}

func resolveRoots(roots []string, defaults []string) []string {
	candidates := roots
	if len(candidates) == 0 {
		candidates = defaults
	}
	seen := make(map[string]struct{}, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, r := range candidates {
		exp := filepath.Clean(expandHome(strings.TrimSpace(r)))
		if exp == "" || exp == "." {
			continue
		}
		if _, ok := seen[exp]; !ok {
			seen[exp] = struct{}{}
			out = append(out, exp)
		}
	}
	return out
}

const racyDirectory = 2 * time.Second

const (
	maxDirListCacheEntries = 4096
	dirListCacheTTL        = 15 * time.Minute
)

type cachedDirEntry struct {
	modTime    time.Time
	size       int64
	listedAt   time.Time
	lastAccess time.Time
	entries    []fs.DirEntry
}

var dirListCache = struct {
	mu      sync.Mutex
	entries map[string]cachedDirEntry
}{
	entries: make(map[string]cachedDirEntry),
}

var skipWalkDirs = map[string]struct{}{
	".git":           {},
	"node_modules":   {},
	"__pycache__":    {},
	"Cache":          {},
	"GPUCache":       {},
	"Code Cache":     {},
	"CachedData":     {},
	"DawnCache":      {},
	"Crashpad":       {},
	"Service Worker": {},
}

func pruneDirListCacheLocked(now time.Time) {
	for k, v := range dirListCache.entries {
		if now.Sub(v.lastAccess) > dirListCacheTTL {
			delete(dirListCache.entries, k)
		}
	}
	if len(dirListCache.entries) <= maxDirListCacheEntries {
		return
	}
	type dirCacheAge struct {
		key        string
		lastAccess time.Time
	}
	items := make([]dirCacheAge, 0, len(dirListCache.entries))
	for k, v := range dirListCache.entries {
		items = append(items, dirCacheAge{key: k, lastAccess: v.lastAccess})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].lastAccess.Before(items[j].lastAccess)
	})
	excess := len(dirListCache.entries) - maxDirListCacheEntries + maxDirListCacheEntries/8
	if excess > len(items) {
		excess = len(items)
	}
	for i := 0; i < excess; i++ {
		delete(dirListCache.entries, items[i].key)
	}
}

func readDirCached(dir string) ([]fs.DirEntry, error) {
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			dirListCache.mu.Lock()
			delete(dirListCache.entries, dir)
			dirListCache.mu.Unlock()
			return nil, err
		}
		dirListCache.mu.Lock()
		cached, ok := dirListCache.entries[dir]
		if ok {
			cached.lastAccess = time.Now()
			dirListCache.entries[dir] = cached
		}
		dirListCache.mu.Unlock()
		if ok {
			return cached.entries, nil
		}
		return nil, err
	}

	now := time.Now()
	mod := info.ModTime()
	sz := info.Size()

	dirListCache.mu.Lock()
	cached, ok := dirListCache.entries[dir]
	if ok && cached.modTime.Equal(mod) && cached.size == sz &&
		cached.listedAt.Sub(mod) >= racyDirectory && now.Sub(mod) >= racyDirectory {
		cached.lastAccess = now
		dirListCache.entries[dir] = cached
		dirListCache.mu.Unlock()
		return cached.entries, nil
	}
	dirListCache.mu.Unlock()

	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) || errors.Is(readErr, os.ErrPermission) {
			dirListCache.mu.Lock()
			delete(dirListCache.entries, dir)
			dirListCache.mu.Unlock()
			return nil, readErr
		}
		if ok {
			return cached.entries, nil
		}
		return nil, readErr
	}

	dirListCache.mu.Lock()
	dirListCache.entries[dir] = cachedDirEntry{
		modTime:    mod,
		size:       sz,
		listedAt:   now,
		lastAccess: now,
		entries:    entries,
	}
	if len(dirListCache.entries) > maxDirListCacheEntries {
		pruneDirListCacheLocked(now)
	}
	dirListCache.mu.Unlock()
	return entries, nil
}

var errNotRegularFile = errors.New("not a regular file")

func statRegularFile(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegularFile
	}
	return info, nil
}

func walkDirCached(root string, fn func(path string, d fs.DirEntry)) {
	entries, err := readDirCached(root)
	if err != nil {
		return
	}
	for _, d := range entries {
		name := d.Name()
		if d.IsDir() {
			if _, skip := skipWalkDirs[name]; skip {
				continue
			}
			walkDirCached(filepath.Join(root, name), fn)
			continue
		}
		if !d.Type().IsRegular() {
			continue
		}
		fn(filepath.Join(root, name), d)
	}
}

func collectMatchingFiles(roots []string, match func(path string, d fs.DirEntry) bool) ([]string, bool, error) {
	seen := make(map[string]struct{})
	var files []string
	readableAny := false

	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			if f, _, err := openRegularReadOnly(root); err == nil {
				_ = f.Close()
				readableAny = true
				if _, ok := seen[root]; !ok {
					seen[root] = struct{}{}
					files = append(files, root)
				}
			}
			continue
		}

		walkDirCached(root, func(path string, d fs.DirEntry) {
			if !match(path, d) {
				return
			}
			if !readableAny {
				if f, _, err := openRegularReadOnly(path); err == nil {
					_ = f.Close()
					readableAny = true
				}
			}
			if _, ok := seen[path]; !ok {
				seen[path] = struct{}{}
				files = append(files, path)
			}
		})
	}

	sort.Strings(files)
	return files, readableAny, nil
}

func detectWithRoots(tool string, roots []string, defaults []string, match func(path string, d fs.DirEntry) bool) DetectResult {
	resolved := resolveRoots(roots, defaults)
	files, readable, err := collectMatchingFiles(resolved, match)
	res := DetectResult{
		Tool:      tool,
		Detected:  len(files) > 0,
		FileCount: len(files),
		Readable:  readable,
	}
	if err != nil {
		res.Error = err.Error()
	}
	for _, r := range resolved {
		info, statErr := os.Stat(r)
		if statErr != nil {
			if !errors.Is(statErr, os.ErrNotExist) && res.Error == "" {
				res.Error = statErr.Error()
			}
			continue
		}
		if info.IsDir() {
			res.Paths = append(res.Paths, r)
			if _, readErr := readDirCached(r); readErr != nil && res.Error == "" {
				res.Error = readErr.Error()
			}
		} else if linfo, lerr := os.Lstat(r); lerr == nil && linfo.Mode().IsRegular() {
			res.Paths = append(res.Paths, r)
			if !slices.Contains(files, r) {
				res.Detected = true
				res.Error = "cannot open log file"
			}
		}
	}
	return res
}
