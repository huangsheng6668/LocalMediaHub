package service

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/localmediahub/server/internal/models"
)

// Scanner owns one configured library. Changing its roots or hard-invalidating
// it retires the current walk before a new one can publish an index.
type Scanner struct {
	scanExtensions
	walk func(context.Context, []string) (scanIndex, error)
	// Install before starting the watcher. A callback belongs to the published
	// index, independent of the reader that requested it.
	OnScanComplete func(ctx context.Context, files []models.MediaFile, roots []string)

	mu sync.RWMutex
	scanIndex
	roots            []string
	cacheTime        time.Time
	cacheTTL         time.Duration
	active           *scanRun
	cancelCompletion context.CancelFunc
	closed           bool
	workers          sync.WaitGroup

	watcher *scanWatch

	snapshotPath  string
	snapshotEpoch uint64
	lastSnapWrite time.Time
	snapshotWG    sync.WaitGroup
}

// A shared walk has its own lifetime. Each caller waits independently.
// Interactive work stops when the final reader leaves. An admin trigger
// or a stale-while-revalidate refresh keeps the walk running without readers.
type scanRun struct {
	cancel     context.CancelFunc
	done       chan struct{}
	readers    int
	background bool
	rescan     bool
	index      scanIndex
	err        error
}

func NewScanner(videoExts, imageExts, textExts []string) *Scanner {
	return NewScannerWithSnapshot(videoExts, imageExts, textExts, "")
}

func NewScannerWithSnapshot(videoExts, imageExts, textExts []string, snapshotPath string) *Scanner {
	exts := scanExtensions{
		videoExts: extensionSet(videoExts),
		imageExts: extensionSet(imageExts),
		textExts:  extensionSet(textExts),
	}
	return &Scanner{
		scanExtensions: exts,
		walk:           exts.walk,
		cacheTTL:       5 * time.Minute,
		snapshotPath:   snapshotPath,
	}
}

func (s *Scanner) VideoExts() map[string]bool { return s.videoExts }
func (s *Scanner) ImageExts() map[string]bool { return s.imageExts }
func (s *Scanner) TextExts() map[string]bool  { return s.textExts }

// Scan always requests a fresh walk, sharing one already in flight.
func (s *Scanner) Scan(ctx context.Context, roots []string) ([]models.MediaFile, error) {
	index, err := s.requestIndex(ctx, roots, true)
	if err != nil {
		return nil, err
	}
	return index.cache["all"], nil
}

func (s *Scanner) requestIndex(ctx context.Context, roots []string, force bool) (scanIndex, error) {
	if err := ctx.Err(); err != nil {
		return scanIndex{}, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return scanIndex{}, context.Canceled
	}
	s.selectRootsLocked(roots)
	if !force && s.cache != nil {
		index := s.scanIndex
		if time.Since(s.cacheTime) >= s.cacheTTL {
			s.startLocked().background = true
		}
		s.mu.Unlock()
		return index, nil
	}
	run := s.startLocked()
	run.readers++
	s.mu.Unlock()

	select {
	case <-run.done:
		return run.index, run.err
	case <-ctx.Done():
		s.mu.Lock()
		run.readers--
		if run.readers == 0 && !run.background && s.active == run {
			s.cancelActiveLocked()
		}
		s.mu.Unlock()
		return scanIndex{}, ctx.Err()
	}
}

func (s *Scanner) TriggerScan(roots []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.selectRootsLocked(roots)
	s.startLocked().background = true
}

func (s *Scanner) selectRootsLocked(roots []string) {
	if !slices.Equal(s.roots, roots) {
		s.invalidateLocked()
		s.roots = slices.Clone(roots)
	}
}

// Register workers under the same lock that marks Shutdown. No new walk
// or snapshot writer can race a Wait after that point.
func (s *Scanner) startLocked() *scanRun {
	if s.active != nil {
		return s.active
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &scanRun{cancel: cancel, done: make(chan struct{})}
	s.active = run
	roots := s.roots
	s.workers.Go(func() {
		defer cancel()
		index, err := s.walk(ctx, roots)
		s.finish(run, index, err)
	})
	return run
}

func (s *Scanner) finish(run *scanRun, index scanIndex, err error) {
	s.mu.Lock()
	if run != s.active {
		// A canceled filesystem syscall may have returned after a newer walk.
		s.mu.Unlock()
		return
	}
	s.active = nil
	run.index, run.err = index, err
	callback, roots := s.OnScanComplete, s.roots
	var completion context.Context
	if err == nil {
		// Replace the previous callback's context in publication order,
		// before either worker can race to start pre-generation.
		s.cancelCompletionLocked()
		if callback != nil {
			var cancel context.CancelFunc
			completion, cancel = context.WithCancel(context.Background())
			s.cancelCompletion = cancel
			defer cancel()
		}
		s.scanIndex = index
		s.cacheTime = time.Now()
		s.writeSnapshotLocked()
	}
	if run.rescan {
		s.startLocked().background = true
	}
	close(run.done)
	s.mu.Unlock()

	// Readers have already been released. Keep the callback in this worker
	// so Shutdown waits until it has actually stopped.
	if completion != nil && completion.Err() == nil {
		files := make([]models.MediaFile, 0, len(index.cache["image"])+len(index.cache["video"]))
		for _, f := range index.cache["all"] {
			if completion.Err() != nil {
				return
			}
			if f.MediaType != "text" {
				files = append(files, f)
			}
		}
		if completion.Err() == nil {
			callback(completion, files, slices.Clone(roots))
		}
	}
}

func (s *Scanner) cancelCompletionLocked() {
	if s.cancelCompletion != nil {
		s.cancelCompletion()
		s.cancelCompletion = nil
	}
}

func (s *Scanner) cancelActiveLocked() {
	if run := s.active; run != nil {
		s.active = nil
		run.cancel()
		run.err = context.Canceled
		close(run.done)
	}
}

func (s *Scanner) InvalidateCache() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
	s.discardSnapshotLocked()
}

func (s *Scanner) invalidateLocked() {
	s.cancelActiveLocked()
	s.cancelCompletionLocked()
	s.scanIndex = scanIndex{}
	s.cacheTime = time.Time{}
	s.snapshotEpoch++
	s.lastSnapWrite = time.Time{}
}

func (s *Scanner) Shutdown() {
	s.mu.Lock()
	s.closed = true
	s.cancelActiveLocked()
	s.cancelCompletionLocked()
	watcher := s.watcher
	s.watcher = nil
	s.mu.Unlock()
	if watcher != nil {
		watcher.cancel()
	}
	s.workers.Wait()
	s.snapshotWG.Wait()
}
