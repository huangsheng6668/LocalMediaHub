package service

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	maxWatchedDirs = 4096
	watchDebounce  = 2 * time.Second
)

// Each subscription owns one backend and one event loop. A replacement
// cancels both pending debounce work and ongoing directory registration.
type scanWatch struct {
	backend *fsnotify.Watcher
	cancel  context.CancelFunc
	roots   []string
	watched int
}

func (s *Scanner) StartWatching(roots []string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return context.Canceled
	}
	if s.watcher != nil {
		s.watcher.cancel()
		s.watcher = nil
	}
	s.selectRootsLocked(roots)
	backend, err := fsnotify.NewWatcher()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &scanWatch{backend: backend, cancel: cancel, roots: s.roots}
	s.watcher = w
	s.workers.Add(1)
	s.mu.Unlock()

	// Register before hydration so changes arriving during restore are seen.
	// The recursive walk must not hold the lock used by every API reader.
	for _, root := range w.roots {
		if w.watched >= maxWatchedDirs || ctx.Err() != nil {
			break
		}
		w.addTree(ctx, root)
	}
	s.mu.Lock()
	if s.watcher == w && s.cache == nil && s.active == nil && slices.Equal(w.roots, s.roots) {
		s.hydrateFromSnapshotLocked(w.roots)
	}
	s.mu.Unlock()

	go func() {
		defer s.workers.Done()
		defer backend.Close()
		defer cancel()
		w.listen(ctx, func(refresh bool) { s.watchChanged(w, refresh) })
	}()
	return ctx.Err()
}

func (s *Scanner) watchChanged(w *scanWatch, refresh bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.watcher != w || !slices.Equal(w.roots, s.roots) {
		return
	}
	s.cacheTime = time.Time{}
	if refresh {
		// A walk that began before the final event may have already visited
		// its directory. Queue at most one follow-up without canceling readers.
		if s.active != nil {
			s.active.rescan = true
		}
		s.startLocked().background = true
	}
}

func (w *scanWatch) addTree(ctx context.Context, root string) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil || w.watched >= maxWatchedDirs {
			return filepath.SkipAll
		}
		if err != nil || !d.IsDir() {
			return nil
		}
		if IsLinkEntry(d.Type()) {
			return filepath.SkipDir
		}
		if w.backend.Add(path) == nil {
			w.watched++
			if w.watched >= maxWatchedDirs {
				return filepath.SkipAll
			}
		}
		return nil
	})
}

func (w *scanWatch) addCreated(ctx context.Context, path string) {
	// fsnotify reports a path from an earlier filesystem state. Check its
	// parents too in case the original directory was replaced with a link.
	dir, err := ResolveBrowsePath(path, w.roots)
	if err != nil {
		return
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || IsLinkEntry(info.Mode()) {
		return
	}
	if w.watched >= maxWatchedDirs {
		// inotify can remove deleted directory watches automatically.
		w.watched = len(w.backend.WatchList())
	}
	if w.watched < maxWatchedDirs {
		w.addTree(ctx, dir)
	}
}

// Keep one deadline per root but use one timer, serviced entirely inside
// the loop. No AfterFunc callback can outlive a closed or replaced watcher.
func (w *scanWatch) listen(ctx context.Context, notify func(refresh bool)) {
	timer := time.NewTimer(watchDebounce)
	timer.Stop()
	defer timer.Stop()
	pending := make(map[string]time.Time)
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-w.backend.Events:
			if !ok {
				return
			}
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
				continue
			}
			notify(false)
			if len(pending) == 0 {
				timer.Reset(watchDebounce)
			}
			pending[findOwnerRoot(event.Name, w.roots)] = time.Now().Add(watchDebounce)
			if event.Has(fsnotify.Create) {
				w.addCreated(ctx, event.Name)
			}
		case <-timer.C:
			now := time.Now()
			var next time.Time
			due := false
			for root, deadline := range pending {
				if !deadline.After(now) {
					delete(pending, root)
					due = true
				} else if next.IsZero() || deadline.Before(next) {
					next = deadline
				}
			}
			if !next.IsZero() {
				timer.Reset(time.Until(next))
			}
			if due {
				notify(true)
			}
		case err, ok := <-w.backend.Errors:
			if !ok {
				return
			}
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				notify(true)
			}
		}
	}
}

// Debounce roots independently so one continuously changing directory
// cannot delay indexing a different library.
func findOwnerRoot(path string, roots []string) string {
	cleanPath := PathKey(path)
	for _, root := range roots {
		cleanRoot := PathKey(root)
		if cleanPath == cleanRoot || strings.HasPrefix(cleanPath, cleanRoot) &&
			(os.IsPathSeparator(cleanRoot[len(cleanRoot)-1]) || os.IsPathSeparator(cleanPath[len(cleanRoot)])) {
			return root
		}
	}
	if len(roots) > 0 {
		return roots[0]
	}
	return ""
}
