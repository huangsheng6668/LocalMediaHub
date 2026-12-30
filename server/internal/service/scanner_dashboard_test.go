package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/models"
)

func TestDashboardTracksScanAndInvalidation(t *testing.T) {
	root := t.TempDir()
	roots := []string{root}
	scanner := NewScanner([]string{".mp4"}, []string{".jpg"}, []string{".txt"})
	defer scanner.Shutdown()

	for _, name := range []string{"z.mp4", "d.mp4", "c.mp4", "b.mp4", "a.mp4", "novel.txt", "image.jpg", "ignored.exe"} {
		path := filepath.Join(root, name)
		require.NoError(t, os.WriteFile(path, nil, 0600))
		modified := time.Unix(1600000000, 0)
		switch name {
		case "a.mp4":
			modified = modified.Add(-time.Hour)
		case "z.mp4":
			modified = modified.Add(time.Hour)
		}
		require.NoError(t, os.Chtimes(path, modified, modified))
	}

	ctx := context.Background()
	summary, err := scanner.GetDashboard(ctx, roots)
	require.NoError(t, err)
	require.Equal(t, 1, summary.Texts)
	require.Equal(t, 1, summary.Images)
	require.Equal(t, 5, summary.Videos)
	require.Len(t, summary.RecentVideos, 3)
	for i, name := range []string{"z.mp4", "b.mp4", "c.mp4"} {
		require.Equal(t, name, summary.RecentVideos[i].Name)
	}

	// Existing paginated endpoints must still see path order.
	videos, err := scanner.GetCachedByType(ctx, roots, "video")
	require.NoError(t, err)
	require.Equal(t, "a.mp4", videos[0].Name)

	// Only a new scan can change totals and recent videos.
	require.NoError(t, os.Remove(filepath.Join(root, "z.mp4")))
	cached, err := scanner.GetDashboard(ctx, roots)
	require.NoError(t, err)
	require.Equal(t, summary, cached)
	scanner.InvalidateCache()
	updated, err := scanner.GetDashboard(ctx, roots)
	require.NoError(t, err)
	require.Equal(t, 4, updated.Videos)
	require.Len(t, updated.RecentVideos, 3)
	require.Equal(t, "b.mp4", updated.RecentVideos[0].Name)
	require.Equal(t, "d.mp4", updated.RecentVideos[2].Name)
}

func TestDashboardHydratesFromSnapshot(t *testing.T) {
	root := t.TempDir()
	roots := []string{root}
	snapshot := filepath.Join(t.TempDir(), "snapshot.json")
	path := filepath.Join(root, "recent.mp4")
	require.NoError(t, os.WriteFile(path, nil, 0600))
	scanner := NewScannerWithSnapshot([]string{".mp4"}, nil, nil, snapshot)
	_, err := scanner.Scan(context.Background(), roots)
	scanner.Shutdown() // flush the asynchronous snapshot write
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))

	restored := NewScannerWithSnapshot([]string{".mp4"}, nil, nil, snapshot)
	defer restored.Shutdown()
	require.NoError(t, restored.StartWatching(roots))
	summary, err := restored.GetDashboard(context.Background(), roots)
	require.NoError(t, err)
	require.Equal(t, 1, summary.Videos)
	require.Len(t, summary.RecentVideos, 1)
	require.Equal(t, path, summary.RecentVideos[0].Path)
}

func TestDashboardColdScanHonorsCancellation(t *testing.T) {
	scanner := NewScanner(nil, nil, nil)
	defer scanner.Shutdown()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := scanner.GetDashboard(ctx, []string{t.TempDir()})
	require.ErrorIs(t, err, context.Canceled)
}

func BenchmarkDashboardCached(b *testing.B) {
	for _, count := range []int{100, 100_000} {
		b.Run(fmt.Sprintf("%d-videos", count), func(b *testing.B) {
			files := make([]models.MediaFile, count)
			for i := range files {
				files[i] = models.MediaFile{MediaType: "video", Path: fmt.Sprintf("%06d.mp4", i)}
			}
			scanner := NewScanner(nil, nil, nil)
			defer scanner.Shutdown()
			scanner.scanIndex = buildScanIndex(files, nil)
			scanner.cacheTime = time.Now()
			b.ReportAllocs()
			for b.Loop() {
				if _, err := scanner.GetDashboard(b.Context(), nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
