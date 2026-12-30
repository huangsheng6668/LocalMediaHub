package service

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// maxWatchedDirs caps the number of fsnotify directory watches. See the
// StartWatching comment for the rationale.
const maxWatchedDirs = 4096

// findOwnerRoot 返回 path 所属的 watch root；找不到时返回第一个 root（降级）。
// 路径分隔符由 filepath.Clean 统一处理。
// 用途：watchEvents 根据 event.Name 找到所属 root，做 per-root 独立防抖。
func findOwnerRoot(path string, roots []string) string {
	cleanPath := filepath.Clean(path)
	for _, root := range roots {
		cleanRoot := filepath.Clean(root)
		if cleanPath == cleanRoot || strings.HasPrefix(cleanPath, cleanRoot+string(filepath.Separator)) {
			return root
		}
	}
	if len(roots) > 0 {
		return roots[0]
	}
	return ""
}

// StartWatching initializes the fsnotify watcher, registers all roots recursively,
// and spawns a background event-listening loop.
func (s *Scanner) StartWatching(roots []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return context.Canceled
	}
	if s.watcher != nil {
		s.watcher.Close()
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	s.watcher = watcher
	s.selectRootsLocked(roots)
	s.watchRoots = s.roots

	// Watch all directories recursively, capped at maxWatchedDirs in total.
	// A very deep tree otherwise registers one OS watch per directory
	// (Windows: one ReadDirectoryChangesW each, Linux: inotify watches), and
	// the watcher only ever reacts with a full-cache invalidation + full
	// rescan — so per-directory precision beyond the cap has no upside.
	watched := 0
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() && watched < maxWatchedDirs {
				if watcher.Add(path) == nil {
					watched++
				}
			}
			return nil
		})
	}
	// Caller already holds s.mu (deferred unlock above) — assign directly.
	s.watchedCount = watched

	// Hydrate the in-memory cache from the persisted snapshot (spec 3.3).
	// Runs after the watcher is live so post-hydrate file changes are seen.
	// The caller still holds s.mu (deferred unlock) — use the Locked variant.
	s.hydrateFromSnapshotLocked(roots)

	// Start listening to events
	go s.watchEvents(watcher)

	return nil
}

func (s *Scanner) watchEvents(watcher *fsnotify.Watcher) {
	if watcher == nil {
		return
	}
	// A3: per-root 独立防抖。
	// 当前实现是全局单 scanTimer，任何事件都重置同一个 2s timer——
	// 一个 root 持续产生事件会不断重置 timer，导致其他 root 的扫描被延迟。
	// A3 改为每 root 一个独立 timer：root1 持续事件不影响 root2 的 timer fire。
	// 防抖 timer fire 后仍扫所有 roots（保证 cache 完整性），TriggerScan 内的
	// bgCancel + singleflight 自动合并同一时刻 fire 的多次扫描。
	type pendingRoot struct {
		timer *time.Timer
	}
	var (
		pending   = make(map[string]*pendingRoot)
		pendingMu sync.Mutex
	)

	const debounceDuration = 2 * time.Second

	for {
		select {
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}

			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
				continue
			}

			// 软失效：只标记 stale，保留缓存内容。读请求走 stale-while-revalidate
			// 立即返回（最多旧 2 秒），由下面的防抖 timer 合并成一次后台重扫。
			// 硬清空会让事件风暴期间（如拷贝大文件）的每个请求都退化为同步全盘扫描。
			s.softInvalidate()

			if event.Op&fsnotify.Create == fsnotify.Create {
				if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
					s.mu.Lock()
					if s.watcher == watcher && s.watchedCount < maxWatchedDirs {
						if watcher.Add(event.Name) == nil {
							s.watchedCount++
						}
					}
					s.mu.Unlock()
				}
			}

			s.mu.RLock()
			roots := s.watchRoots
			s.mu.RUnlock()

			ownerRoot := findOwnerRoot(event.Name, roots)

			pendingMu.Lock()
			if p, ok := pending[ownerRoot]; ok {
				p.timer.Stop()
			}
			pending[ownerRoot] = &pendingRoot{}
			pending[ownerRoot].timer = time.AfterFunc(debounceDuration, func() {
				pendingMu.Lock()
				delete(pending, ownerRoot)
				pendingMu.Unlock()

				// A3：始终扫所有 roots 保证缓存完整性。
				// 独立防抖的核心收益：root1 高频事件不会重置 root2 的
				// 2s 窗口，减少总重扫次数。singleflight 会自动合并
				// 同一时刻 fire 的多个 root 的扫描为一次。
				s.mu.RLock()
				allRoots := s.watchRoots
				s.mu.RUnlock()
				s.TriggerScan(allRoots)
			})
			pendingMu.Unlock()

		case _, ok := <-watcher.Errors:
			if !ok {
				return
			}
		}
	}
}
