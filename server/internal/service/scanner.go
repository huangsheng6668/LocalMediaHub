package service

import (
	"context"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sync/singleflight"

	"github.com/localmediahub/server/internal/models"
)

type Scanner struct {
	mu sync.RWMutex
	scanIndex
	cacheTime time.Time
	cacheTTL  time.Duration
	scanExtensions
	walk           func(context.Context, []string) (scanIndex, error)
	sf             singleflight.Group
	OnScanComplete func(files []models.MediaFile)
	// bgCtx/bgCancel bound the lifetime of admin-triggered background scans.
	// Unlike the per-request context used by GetCached, this one is owned by the
	// scanner so a TriggerScan keeps running after the HTTP response is sent and
	// can be cancelled by shutting down (Stop cancels it via Shutdown).
	bgCtx      context.Context
	bgCancel   context.CancelFunc
	watcher    *fsnotify.Watcher
	watchRoots []string

	// bgRefreshing marks that a background refresh scan (stale-while-revalidate
	// or explicit TriggerScan) is in flight. Guarded by mu. Prevents every
	// stale-cache request from cancelling and re-triggering its own full-tree
	// scan; exactly one refresh runs at a time and completes by overwriting the
	// cache + cacheTime inside Scan.
	bgRefreshing bool

	// watchedCount tracks how many directories are currently registered with
	// the fsnotify watcher, so runtime adds (new directories created during a
	// scan) respect maxWatchedDirs too. Guarded by mu.
	watchedCount int

	// snapshotPath enables scan-result persistence (spec
	// 2026-09-03-scan-snapshot-persistence). Empty = disabled (tests).
	// Scan writes the result here (throttled); StartWatching hydrates the
	// cache from it so the first request after a restart walks nothing.
	snapshotPath string
	// lastSnapWrite throttles snapshot rewrites (guarded by mu): media copies
	// trigger fsnotify-debounced rescans every ~2s, and unthrottled writes
	// would pound the disk with full-snapshot rewrites.
	lastSnapWrite time.Time
	// snapshotWG tracks in-flight asynchronous snapshot writes. maybeWriteSnapshot
	// runs the marshal + fsync off the caller's goroutine (see its comment), so
	// Shutdown waits here to guarantee the final snapshot reaches disk before the
	// process exits.
	snapshotWG sync.WaitGroup
}

func NewScanner(videoExts, imageExts, textExts []string) *Scanner {
	return newScanner(videoExts, imageExts, textExts, "")
}

// NewScannerWithSnapshot is the production constructor: scan results are
// persisted to snapshotPath after each successful Scan and hydrated back at
// StartWatching (spec 2026-09-03-scan-snapshot-persistence). An empty path
// disables persistence (identical to NewScanner).
func NewScannerWithSnapshot(videoExts, imageExts, textExts []string, snapshotPath string) *Scanner {
	return newScanner(videoExts, imageExts, textExts, snapshotPath)
}

func newScanner(videoExts, imageExts, textExts []string, snapshotPath string) *Scanner {
	exts := scanExtensions{
		videoExts: extensionSet(videoExts),
		imageExts: extensionSet(imageExts),
		textExts:  extensionSet(textExts),
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Scanner{
		cacheTTL: 5 * time.Minute, scanExtensions: exts, walk: exts.walk,
		bgCtx: ctx, bgCancel: cancel, snapshotPath: snapshotPath,
	}
}

// VideoExts returns the video extension map for handler use.
func (s *Scanner) VideoExts() map[string]bool {
	return s.videoExts
}

// ImageExts returns the image extension map for handler use.
func (s *Scanner) ImageExts() map[string]bool {
	return s.imageExts
}

// TextExts returns the text extension map for handler use.
func (s *Scanner) TextExts() map[string]bool {
	return s.textExts
}

// TriggerScan kicks off a background scan bound to the scanner's own lifecycle
// context (not a request context), so it continues after the triggering HTTP
// response is sent. Any previously triggered scan is cancelled first so two
// background scans never run concurrently. Sets bgRefreshing so
// refreshInBackground won't start a competing scan while this one runs.
func (s *Scanner) TriggerScan(roots []string) {
	// Cancel any in-flight background scan before starting a new one.
	// s.mu guards bgCtx/bgCancel against concurrent Shutdown/TriggerScan.
	s.mu.Lock()
	if s.bgCancel != nil {
		s.bgCancel()
	}
	s.bgCtx, s.bgCancel = context.WithCancel(context.Background())
	s.bgRefreshing = true
	ctx := s.bgCtx
	s.mu.Unlock()
	go s.Scan(ctx, roots)
}

// refreshInBackground starts ONE background rescan for the stale-while-
// revalidate path: when the cache exists but its TTL elapsed, callers serve
// the snapshot immediately and ask for a refresh here. Exactly one refresh
// runs at a time — concurrent stale hits reuse the in-flight scan instead of
// cancelling/restarting it (which would starve completion under load).
func (s *Scanner) refreshInBackground(roots []string) {
	s.mu.Lock()
	if s.bgRefreshing {
		s.mu.Unlock()
		return
	}
	s.bgRefreshing = true
	if s.bgCancel != nil {
		s.bgCancel()
	}
	s.bgCtx, s.bgCancel = context.WithCancel(context.Background())
	ctx := s.bgCtx
	s.mu.Unlock()
	go s.Scan(ctx, roots)
}

// Shutdown cancels any in-flight background scan, closes the file watcher, and
// waits for a pending asynchronous snapshot write to land.
func (s *Scanner) Shutdown() {
	s.mu.Lock()
	if s.bgCancel != nil {
		s.bgCancel()
	}
	if s.watcher != nil {
		s.watcher.Close()
		s.watcher = nil
	}
	s.mu.Unlock()
	// Outside the lock: the writer goroutine never takes s.mu.
	s.snapshotWG.Wait()
}

// Scan walks the given roots concurrently, collecting media files. The provided
// ctx allows an in-flight scan to be cancelled (e.g. when the server shuts down
// or a new scan supersedes it). Passing context.Background() is fine for an
// un-cancellable scan; passing the request context from a handler makes a slow
// scan abortable when the client disconnects.
func (s *Scanner) Scan(ctx context.Context, roots []string) ([]models.MediaFile, error) {
	index, err := s.walk(ctx, roots)
	if err != nil {
		// Clear the background-refresh marker only if this scan's context is
		// still the current one (a newer TriggerScan may have replaced it —
		// in that case the newer scan owns the flag and will clear it).
		s.mu.Lock()
		if s.bgCtx == ctx {
			s.bgRefreshing = false
		}
		s.mu.Unlock()
		return nil, err
	}

	allFiles := index.cache["all"]
	s.mu.Lock()
	s.scanIndex = index
	s.cacheTime = time.Now()
	s.bgRefreshing = false
	callback := s.OnScanComplete
	s.mu.Unlock()

	// Persist the scan result so the next process start hydrates instantly
	// (spec 3.2). Throttled — see maybeWriteSnapshot.
	s.maybeWriteSnapshot(roots, allFiles, index.cacheDirMap)

	if callback != nil {
		// Text files (books) have no thumbnails; filter them out of the
		// thumbnail-generation callback so the thumbnailer doesn't try to
		// process them. Video and image files are forwarded as before.
		thumbOnly := make([]models.MediaFile, 0, len(allFiles))
		for _, f := range allFiles {
			if f.MediaType == "text" {
				continue
			}
			thumbOnly = append(thumbOnly, f)
		}
		go callback(thumbOnly)
	}

	return allFiles, nil
}

// InvalidateCache hard-wipes every cached structure, forcing the next reader to
// run a full synchronous scan. Reserved for destructive changes where serving
// stale data would be wrong (file/dir delete, admin config update that changes
// the roots). For filesystem-event-driven staleness use softInvalidate instead —
// see its comment for why a hard wipe there is a latency bug.
func (s *Scanner) InvalidateCache() {
	s.mu.Lock()
	s.scanIndex = scanIndex{}
	s.cacheTime = time.Time{}
	s.mu.Unlock()
}

// softInvalidate marks the cache stale WITHOUT discarding it: cacheTime is
// zeroed while cache / cacheByDir / cacheDirs stay populated. cachedSnapshot
// then returns ok=true, fresh=false, so every reader takes the existing
// stale-while-revalidate path — the snapshot is served immediately and exactly
// one background refresh is scheduled.
//
// This is what the fsnotify loop must use. InvalidateCache makes
// cachedSnapshot return ok=false, which sends GetCached into its *synchronous*
// scan branch. While a large file is being copied into the library the event
// stream fires continuously, so every browse/search request would block on a
// full-tree walk inside the request goroutine. The 2s debounce only delays the
// event-triggered rescan — it does not protect requests.
func (s *Scanner) softInvalidate() {
	s.mu.Lock()
	s.cacheTime = time.Time{}
	s.mu.Unlock()
}
