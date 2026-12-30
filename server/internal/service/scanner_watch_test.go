package service

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/require"
)

// Virtual time and synthetic events remove the previous test's dependency
// on OS event delivery timing. The real watch registration is tested below.
func TestWatchEvents_PerRootIndependentDebounce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		events := make(chan fsnotify.Event)
		errs := make(chan error)
		w := &scanWatch{backend: &fsnotify.Watcher{Events: events, Errors: errs}, roots: []string{"a", "b"}}
		var changes, refreshes atomic.Int32
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.listen(ctx, func(refresh bool) {
				if refresh {
					refreshes.Add(1)
				} else {
					changes.Add(1)
				}
			})
		}()
		write := func(root string) {
			events <- fsnotify.Event{Name: filepath.Join(root, "clip.mp4"), Op: fsnotify.Write}
			synctest.Wait()
		}
		write("a")
		write("b")
		time.Sleep(time.Second)
		write("a")
		time.Sleep(time.Second)
		synctest.Wait()
		require.EqualValues(t, 1, refreshes.Load(), "b should refresh while a is still busy")
		time.Sleep(time.Second)
		synctest.Wait()
		require.EqualValues(t, 2, refreshes.Load())
		errs <- fsnotify.ErrEventOverflow
		synctest.Wait()
		require.EqualValues(t, 3, refreshes.Load(), "lost events must schedule a rescan")
		write("b")
		cancel()
		<-done
		time.Sleep(watchDebounce)
		require.EqualValues(t, 4, changes.Load())
		require.EqualValues(t, 3, refreshes.Load(), "pending refresh must not outlive subscription")
	})
}

func TestWatchEventsRejectsLinksAndOutsideRoots(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	inside := filepath.Join(root, "inside")
	require.NoError(t, os.Mkdir(inside, 0755))
	require.NoError(t, os.Mkdir(filepath.Join(outside, "child"), 0755))
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	backend, err := fsnotify.NewWatcher()
	require.NoError(t, err)
	defer backend.Close()
	w := &scanWatch{backend: backend, roots: []string{root}}
	for _, path := range []string{link, filepath.Join(link, "child"), outside} {
		w.addCreated(t.Context(), path)
	}
	require.Empty(t, backend.WatchList())
	w.addCreated(t.Context(), inside)
	require.Equal(t, []string{inside}, backend.WatchList())
	w.addTree(t.Context(), root)
	require.ElementsMatch(t, []string{root, inside}, backend.WatchList())
}

func TestWatchRegistrationStopsAtLimit(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "child"), 0755))
	backend, err := fsnotify.NewWatcher()
	require.NoError(t, err)
	defer backend.Close()
	w := &scanWatch{backend: backend, roots: []string{root}, watched: maxWatchedDirs - 1}
	w.addTree(t.Context(), root)
	require.Equal(t, maxWatchedDirs, w.watched)
	require.Equal(t, []string{root}, backend.WatchList())
}

func TestScannerReplacedWatcherCannotChangeCurrentIndex(t *testing.T) {
	s := NewScanner(nil, nil, nil)
	defer s.Shutdown()
	roots := []string{t.TempDir()}
	require.NoError(t, s.StartWatching(roots))
	old := s.watcher
	roots[0] = t.TempDir()
	require.NoError(t, s.StartWatching(roots))
	_, err := s.GetCached(t.Context(), roots)
	require.NoError(t, err)
	s.watchChanged(old, false)
	s.watchChanged(old, true)
	_, fresh := s.cachedIndex(roots)
	require.True(t, fresh)
	s.Shutdown()
	require.ErrorIs(t, s.StartWatching(roots), context.Canceled)
}
