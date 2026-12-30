package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestThumbnailByteBudget(t *testing.T) {
	s := newTestThumbnailService(t, "")
	defer s.Shutdown()
	s.memLimit = 16
	s.cacheJPEG("a", make([]byte, 3, 8))
	s.cacheJPEG("b", make([]byte, 3, 8))
	_, ok := s.memCache.Get("a")
	require.True(t, ok)
	s.cacheJPEG("c", make([]byte, 3, 8))
	require.Equal(t, []string{"a", "c"}, s.memCache.Keys())
	s.cacheJPEG("c", make([]byte, 1, 2))
	s.cacheJPEG("d", make([]byte, 1, 6))
	s.cacheJPEG("huge", make([]byte, 1, 32))
	require.Equal(t, []string{"a", "c", "d"}, s.memCache.Keys())
	require.Equal(t, 16, s.memBytes)
	var wg sync.WaitGroup
	for i := range 500 {
		wg.Go(func() { s.cacheJPEG(fmt.Sprint(i), []byte{1}) })
	}
	wg.Wait()
	require.Equal(t, 16, s.memCache.Len())
	require.Equal(t, 16, s.memBytes)
}

func TestDurationReplacedVideoDropsOlderVersions(t *testing.T) {
	cache := t.TempDir()
	path := durationFixture(t, t.TempDir(), 0)
	s, err := NewThumbnailService(cache, 150, "jpg", "")
	require.NoError(t, err)
	s.probeDuration = func(context.Context, string) (float64, error) { return 90, nil }
	for i := range 12 {
		stamp := time.Unix(int64(10-i), 0).Add(time.Hour)
		require.NoError(t, os.Chtimes(path, stamp, stamp))
		_, err := s.VideoDurationContext(t.Context(), path)
		require.NoError(t, err)
	}
	s.Shutdown()
	require.Equal(t, 1, s.durCache.Len())
	data, err := os.ReadFile(filepath.Join(cache, "durations.json"))
	require.NoError(t, err)
	var persisted map[string]durationEntry
	require.NoError(t, json.Unmarshal(data, &persisted))
	require.Len(t, persisted, 1)
	require.Contains(t, persisted, path+"|"+mustModTime(t, path).Format(time.RFC3339Nano))
}

func TestDurationSlowOldProbeCannotDisplaceReplacement(t *testing.T) {
	path := durationFixture(t, t.TempDir(), 1)
	s := newTestThumbnailService(t, "")
	defer s.Shutdown()
	var calls atomic.Int32
	first, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s.probeDuration = func(ctx context.Context, _ string) (float64, error) {
		if calls.Add(1) == 1 {
			close(first)
			select {
			case <-release:
				return 60, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}
		return 90, nil
	}
	go func() { defer close(done); s.VideoDuration(path) }()
	<-first
	stamp := time.Unix(500, 0)
	require.NoError(t, os.Chtimes(path, stamp, stamp))
	_, err := s.VideoDurationContext(t.Context(), path)
	require.NoError(t, err)
	close(release)
	<-done
	d, err := s.VideoDurationContext(t.Context(), path)
	require.NoError(t, err)
	require.Equal(t, 90.0, d)
	require.EqualValues(t, 2, calls.Load())
	require.Equal(t, 1, s.durCache.Len())
}

func TestDurationCompactsLegacyVersionsWithoutDroppingRecency(t *testing.T) {
	dir := t.TempDir()
	old := time.Unix(500, 0)
	latest := time.Unix(100, 0)
	first := "same|file|" + old.Format(time.RFC3339Nano)
	last := "same|file|" + latest.Format(time.RFC3339Nano)
	other := "same|other|" + old.Format(time.RFC3339Nano)
	raw, err := json.Marshal(map[string]durationEntry{
		first: {Duration: 10, ModTime: old, Order: 1},
		other: {Duration: 15, ModTime: old, Order: 2},
		last:  {Duration: 20, ModTime: latest, Order: 3},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "durations.json"), raw, 0600))
	s, err := NewThumbnailService(dir, 150, "jpg", "")
	require.NoError(t, err)
	defer s.Shutdown()
	require.Equal(t, []string{other, last}, s.durCache.Keys())
	require.True(t, s.durDirty)
	s.durCache.Resize(1)
	require.Equal(t, map[string]string{"same|file": last}, s.durVersions)
}
