package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/models"
)

func TestDiskSweepCountsSystemOnce(t *testing.T) {
	s := newTestThumbnailService(t, "")
	defer s.Shutdown()
	s.diskCacheCapBytes = 4096
	require.NoError(t, os.Mkdir(filepath.Join(s.cacheDir, "system"), 0755))
	main := filepath.Join(s.cacheDir, s.thumbnailCacheKey("first.jpg", time.Time{})+".jpg")
	system := filepath.Join(s.cacheDir, "system", s.thumbnailCacheKey("second.jpg", time.Time{})+".jpg")
	require.NoError(t, os.WriteFile(main, make([]byte, 2048), 0600))
	require.NoError(t, os.WriteFile(system, make([]byte, 2048), 0600))
	past := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(main, past, past))
	s.scheduleDiskSweep(0)
	s.workWG.Wait()
	require.FileExists(t, main, "the two cache roots together are exactly at the limit")
	require.FileExists(t, system)
}

func TestDiskSweepLeavesTemporaryAndUnrelatedFiles(t *testing.T) {
	s := newTestThumbnailService(t, "")
	defer s.Shutdown()
	s.diskCacheCapBytes = 1024
	paths := []string{s.thumbnailCacheKey("cache.jpg", time.Time{}) + ".jpg", "thumb-tmp-123.jpg", "durations.json", "other/cover.jpg"}
	for _, path := range paths {
		path = filepath.Join(s.cacheDir, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
		require.NoError(t, os.WriteFile(path, make([]byte, 1024), 0600))
	}
	s.scheduleDiskSweep(0)
	s.workWG.Wait()
	for _, path := range paths {
		require.FileExists(t, filepath.Join(s.cacheDir, path))
	}
}

// All entries are outside the warmup tiers. The pass should inspect in-memory
// paths only, regardless of whether a cold volume is currently mounted.
func BenchmarkPreGenerateColdLibrary(b *testing.B) {
	s, err := NewThumbnailService(b.TempDir(), 150, "jpg", "")
	require.NoError(b, err)
	defer s.Shutdown()
	root := b.TempDir()
	files := make([]models.MediaFile, 10_000)
	for i := range files {
		files[i] = models.MediaFile{MediaType: "image", Path: filepath.Join(root, "cold", fmt.Sprintf("%05d.jpg", i))}
	}
	b.ReportAllocs()
	for b.Loop() {
		s.PreGenerateThumbnails(files, context.Background(), nil, []string{root})
	}
}

func TestDiskSweepConcurrentWritesShareOneScan(t *testing.T) {
	s := newTestThumbnailService(t, "")
	defer s.Shutdown()
	var scheduled atomic.Int32
	var requests sync.WaitGroup
	for range 32 {
		requests.Go(func() {
			if s.scheduleDiskSweep(0) {
				scheduled.Add(1)
			}
		})
	}
	requests.Wait()
	s.workWG.Wait()
	require.EqualValues(t, 1, scheduled.Load())
}

func TestWarmupPathsOrderAndCancellation(t *testing.T) {
	root := t.TempDir()
	hotDir := filepath.Join(root, "hot")
	files := []models.MediaFile{
		{Path: writeTestJPEG(t, root, "root.jpg"), MediaType: "image"},
		{Path: writeTestJPEG(t, filepath.Join(root, "cold"), "cold.jpg"), MediaType: "image"},
		{Path: writeTestJPEG(t, hotDir, "hot.jpg"), MediaType: "image"},
	}
	s := newTestThumbnailService(t, "")
	defer s.Shutdown()
	hot := map[string]struct{}{hotDir: {}}
	roots := []string{root}
	require.Equal(t, []string{files[2].Path, files[0].Path}, s.warmupPaths(t.Context(), files, hot, roots))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.Empty(t, s.warmupPaths(ctx, files, hot, roots))
}

func TestWarmupCancellationWhileWaitingForRenderSlot(t *testing.T) {
	root := t.TempDir()
	path := writeTestJPEG(t, root, "hit.jpg")
	files := []models.MediaFile{{Path: path, MediaType: "image"}}
	synctest.Test(t, func(t *testing.T) {
		s := newTestThumbnailService(t, "")
		defer s.Shutdown()
		s.sem = make(chan struct{}, 1)
		s.sem <- struct{}{}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			s.PreGenerateThumbnails(files, ctx, nil, []string{root})
			close(done)
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			<-s.sem
			t.Fatal("canceled warmup remained blocked by interactive renders")
		}
		require.NoFileExists(t, s.GetThumbnailPath(path, mustModTime(t, path)))
	})
}
