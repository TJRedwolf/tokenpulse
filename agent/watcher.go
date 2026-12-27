package main

import (
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/fsnotify/fsnotify"
)

const maxWatchedDirs = 2048

var skipWatchDirs = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"__pycache__":  {},
	".cache":       {},
}

type dirWatcher struct {
	mu           sync.Mutex
	watcher      *fsnotify.Watcher
	watched      map[string]struct{}
	toolRoots    map[string][]string
	cap          int
	capWarned    bool
	addErrWarned bool
}

func newDirWatcher(cap int) (*dirWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return &dirWatcher{
		watcher:   w,
		watched:   make(map[string]struct{}),
		toolRoots: make(map[string][]string),
		cap:       cap,
	}, nil
}

func (dw *dirWatcher) close() error {
	dw.mu.Lock()
	defer dw.mu.Unlock()
	if dw.watcher == nil {
		return nil
	}
	err := dw.watcher.Close()
	dw.watcher = nil
	return err
}

func (dw *dirWatcher) removePath(path string) {
	cleanPath := filepath.Clean(path)
	dw.mu.Lock()
	defer dw.mu.Unlock()
	if dw.watcher == nil {
		return
	}
	for p := range dw.watched {
		if isCleanPathUnder(p, cleanPath) {
			_ = dw.watcher.Remove(p)
			delete(dw.watched, p)
		}
	}
}

func (dw *dirWatcher) pruneMissing(paths []string) {
	var missing []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return
	}
	dw.mu.Lock()
	defer dw.mu.Unlock()
	if dw.watcher == nil {
		return
	}
	for _, p := range missing {
		if _, ok := dw.watched[p]; ok {
			_ = dw.watcher.Remove(p)
			delete(dw.watched, p)
		}
	}
}

func (dw *dirWatcher) refresh(results []adapters.DetectResult) {
	dw.mu.Lock()
	if dw.watcher == nil {
		dw.mu.Unlock()
		return
	}
	nextRoots := make(map[string][]string, len(results))
	var rootsToWatch []string
	for _, res := range results {
		if len(res.Paths) == 0 {
			continue
		}
		cleaned := make([]string, 0, len(res.Paths))
		for _, r := range res.Paths {
			c := filepath.Clean(r)
			cleaned = append(cleaned, c)
			rootsToWatch = append(rootsToWatch, c)
		}
		nextRoots[res.Tool] = cleaned
	}
	dw.toolRoots = nextRoots
	watchedSnapshot := make([]string, 0, len(dw.watched))
	for p := range dw.watched {
		watchedSnapshot = append(watchedSnapshot, p)
	}
	dw.mu.Unlock()

	dw.pruneMissing(watchedSnapshot)

	for _, root := range rootsToWatch {
		dw.watchTree(root)
	}
}

func (dw *dirWatcher) addDir(dir string) bool {
	cleanPath := filepath.Clean(dir)
	dw.mu.Lock()
	defer dw.mu.Unlock()
	if dw.watcher == nil {
		return false
	}
	if _, ok := dw.watched[cleanPath]; ok {
		return true
	}
	if len(dw.watched) >= dw.cap {
		if !dw.capWarned {
			dw.capWarned = true
			log.Printf("fsnotify watch cap reached (%d dirs); remaining directories will rely on periodic polling", dw.cap)
		}
		return false
	}
	if addErr := dw.watcher.Add(cleanPath); addErr != nil {
		if !dw.addErrWarned {
			dw.addErrWarned = true
			log.Printf("fsnotify watch add failed for %s (further add errors suppressed; polling remains active): %v", cleanPath, addErr)
		}
		return true
	}
	dw.watched[cleanPath] = struct{}{}
	return true
}

func (dw *dirWatcher) watchTree(root string) {
	cleanRoot := filepath.Clean(root)
	if info, err := os.Stat(cleanRoot); err == nil && !info.IsDir() {
		// File-level roots (e.g. Cursor state.vscdb, Alma chat_threads.db): watch the parent directory only.
		parent := filepath.Dir(cleanRoot)
		if parent != "" && parent != cleanRoot {
			dw.addDir(parent)
		}
		return
	}
	_ = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if _, skip := skipWatchDirs[d.Name()]; skip {
			return filepath.SkipDir
		}
		if !dw.addDir(path) {
			return filepath.SkipAll
		}
		return nil
	})
}

func (dw *dirWatcher) matchingAdapters(paths []string, all []adapters.AgentAdapter) []adapters.AgentAdapter {
	if len(paths) == 0 {
		return all
	}
	cleanedPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		if p != "" {
			cleanedPaths = append(cleanedPaths, filepath.Clean(p))
		}
	}
	if len(cleanedPaths) == 0 {
		return all
	}

	dw.mu.Lock()
	defer dw.mu.Unlock()

	var matched []adapters.AgentAdapter
	for _, a := range all {
		roots := dw.toolRoots[a.Name()]
		if len(roots) == 0 {
			continue
		}
		found := false
		for _, p := range cleanedPaths {
			for _, root := range roots {
				if isCleanPathUnder(p, root) || isCleanSQLiteSidecarOf(p, root) {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if found {
			matched = append(matched, a)
		}
	}
	return matched
}

func isCleanPathUnder(cleanPath, cleanRoot string) bool {
	return cleanPathUnder(cleanPath, cleanRoot, filepath.Separator, runtime.GOOS == "windows")
}

// cleanPathUnder reports whether cleanPath equals or lies below cleanRoot. When fold is true
// (Windows) the comparison is case-insensitive. A root that already ends with sep
// (filesystem or drive root such as "/" or `C:\`) matches by prefix alone.
func cleanPathUnder(cleanPath, cleanRoot string, sep byte, fold bool) bool {
	if cleanRoot == "" {
		return false
	}
	eq := func(a, b string) bool {
		if fold {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	if eq(cleanPath, cleanRoot) {
		return true
	}
	if len(cleanPath) <= len(cleanRoot) {
		return false
	}
	if !eq(cleanPath[:len(cleanRoot)], cleanRoot) {
		return false
	}
	return cleanRoot[len(cleanRoot)-1] == sep || cleanPath[len(cleanRoot)] == sep
}

func isCleanSQLiteSidecarOf(cleanPath, cleanRoot string) bool {
	return cleanPathIsSidecar(cleanPath, cleanRoot, runtime.GOOS == "windows")
}

func cleanPathIsSidecar(cleanPath, cleanRoot string, fold bool) bool {
	for _, suffix := range []string{"-wal", "-journal", "-shm"} {
		want := cleanRoot + suffix
		if cleanPath == want || (fold && strings.EqualFold(cleanPath, want)) {
			return true
		}
	}
	return false
}

func isSQLiteSidecarOf(path, root string) bool {
	cleanPath := filepath.Clean(path)
	cleanRoot := filepath.Clean(root)
	return cleanPath == cleanRoot+"-wal" ||
		cleanPath == cleanRoot+"-journal" ||
		cleanPath == cleanRoot+"-shm"
}

func isPathUnder(path, root string) bool {
	cleanPath := filepath.Clean(path)
	cleanRoot := filepath.Clean(root)
	if cleanPath == cleanRoot {
		return true
	}
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
