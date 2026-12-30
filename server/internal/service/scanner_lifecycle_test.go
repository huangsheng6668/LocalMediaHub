package service

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/models"
)

func TestScannerReadNeverReusesAnotherRoot(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(a, "old.mp4"), nil, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(b, "new.jpg"), nil, 0600))
	s := NewScanner([]string{".mp4"}, []string{".jpg"}, nil)
	defer s.Shutdown()
	roots := []string{a}
	_, err := s.GetCached(t.Context(), roots)
	require.NoError(t, err)
	roots[0] = b
	summary, err := s.GetDashboard(t.Context(), roots)
	require.NoError(t, err)
	require.Equal(t, 0, summary.Videos)
	require.Equal(t, 1, summary.Images)
	files, err := s.GetCachedByDir(t.Context(), roots, a)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestScannerSharedWalkDetachesCanceledReaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewScanner(nil, nil, nil)
		defer s.Shutdown()
		var walks atomic.Int32
		finish := make(chan struct{})
		s.walk = func(ctx context.Context, roots []string) (scanIndex, error) {
			walks.Add(1)
			select {
			case <-finish:
				return buildScanIndex([]models.MediaFile{{Name: "ok", MediaType: "video"}}, nil), nil
			case <-ctx.Done():
				return scanIndex{}, ctx.Err()
			}
		}
		read := func(ctx context.Context) <-chan error {
			done := make(chan error, 1)
			go func() {
				_, err := s.GetCached(ctx, nil)
				done <- err
			}()
			return done
		}
		leader, cancelLeader := context.WithCancel(t.Context())
		first := read(leader)
		synctest.Wait()
		second := read(t.Context())
		follower, cancelFollower := context.WithCancel(t.Context())
		third := read(follower)
		synctest.Wait()
		cancelFollower()
		synctest.Wait()
		detached := len(third) == 1
		cancelLeader()
		synctest.Wait()
		close(finish)
		require.ErrorIs(t, <-first, context.Canceled)
		require.NoError(t, <-second)
		require.True(t, detached, "a follower must not wait for the shared walk")
		require.ErrorIs(t, <-third, context.Canceled)
		require.EqualValues(t, 1, walks.Load())
	})
}

func TestScannerHardInvalidateDiscardsLateWalk(t *testing.T) {
	root := t.TempDir()
	roots := []string{root}
	s := NewScannerWithSnapshot([]string{".mp4"}, nil, nil, filepath.Join(t.TempDir(), "snapshot.json"))
	defer s.Shutdown()
	started, finish := make(chan struct{}), make(chan struct{})
	var walks atomic.Int32
	s.walk = func(ctx context.Context, roots []string) (scanIndex, error) {
		name := "new.mp4"
		if walks.Add(1) == 1 {
			close(started)
			<-finish // a filesystem call may complete after cancellation
			name = "old.mp4"
		}
		return buildScanIndex([]models.MediaFile{{Name: name, Path: filepath.Join(root, name), MediaType: "video"}}, nil), nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.GetCached(t.Context(), roots)
		done <- err
	}()
	<-started
	s.InvalidateCache()
	_, err := s.Scan(t.Context(), roots)
	close(finish)
	oldErr := <-done
	require.NoError(t, err)
	require.ErrorIs(t, oldErr, context.Canceled)
	s.Shutdown()
	require.Equal(t, "new.mp4", s.cache["all"][0].Name)
	snapshot, ok, err := loadScanSnapshot(s.snapshotPath, buildScanIdentity(roots, []string{".mp4"}, nil, nil))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "new.mp4", snapshot.Files[0].Name)
}

func TestScannerShutdownRejectsNewWork(t *testing.T) {
	s := NewScanner(nil, nil, nil)
	s.Shutdown()
	_, err := s.GetCached(t.Context(), nil)
	require.ErrorIs(t, err, context.Canceled)
}

func TestScannerInvalidationDiscardsStagedSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "snapshot.json")
	s := NewScannerWithSnapshot(nil, nil, nil, path)
	defer s.Shutdown()
	_, err := s.Scan(t.Context(), nil)
	require.NoError(t, err)
	s.snapshotWG.Wait()
	require.FileExists(t, path)
	epoch := s.snapshotEpoch
	err = stageSnapshot(path, testSnapshot(), func(temp, target string) error {
		s.InvalidateCache()
		return s.commitSnapshot(epoch, temp, target)
	})
	require.ErrorIs(t, err, context.Canceled)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries, "stale snapshots and staging files must be gone")
}

func TestScannerLastReaderCancelsWalkButNotAdminRefresh(t *testing.T) {
	for _, background := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			s := NewScanner(nil, nil, nil)
			defer s.Shutdown()
			stopped := make(chan struct{})
			s.walk = func(ctx context.Context, _ []string) (scanIndex, error) {
				<-ctx.Done()
				close(stopped)
				return scanIndex{}, ctx.Err()
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				_, err := s.GetCached(ctx, nil)
				done <- err
			}()
			synctest.Wait()
			if background {
				s.TriggerScan(nil)
			}
			cancel()
			synctest.Wait()
			require.ErrorIs(t, <-done, context.Canceled)
			select {
			case <-stopped:
				require.False(t, background, "admin refresh outlives its caller")
			default:
				require.True(t, background, "unobserved interactive walk should be canceled")
			}
			s.Shutdown()
			<-stopped
		})
	}
}
