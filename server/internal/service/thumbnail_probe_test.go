package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func durationFixture(t *testing.T, dir string, i int) string {
	t.Helper()
	path := filepath.Join(dir, fmt.Sprintf("clip-%d.mp4", i))
	require.NoError(t, os.WriteFile(path, nil, 0600))
	return path
}

func TestDurationSharedProbeSurvivesOneCanceledWaiter(t *testing.T) {
	path := durationFixture(t, t.TempDir(), 0)
	synctest.Test(t, func(t *testing.T) {
		s := newTestThumbnailService(t, "")
		defer s.Shutdown()
		var probes atomic.Int32
		release := make(chan struct{})
		s.probeDuration = func(ctx context.Context, path string) (float64, error) {
			probes.Add(1)
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-release:
				return 42.5, nil
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		canceled := make(chan error, 1)
		go func() {
			_, err := s.VideoDurationContext(ctx, path)
			canceled <- err
		}()
		synctest.Wait()

		// A thumbnail and a player share the same file and in-flight probe.
		thumbnail := make(chan float64, 1)
		go func() {
			d, _ := s.VideoDuration(path)
			thumbnail <- d
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		require.Len(t, canceled, 1)
		require.ErrorIs(t, <-canceled, context.Canceled)
		require.Empty(t, thumbnail)
		close(release)
		require.Equal(t, 42.5, <-thumbnail)
		require.EqualValues(t, 1, probes.Load())
	})
}

func TestDurationProbeSlotsAndShutdown(t *testing.T) {
	var paths []string
	root := t.TempDir()
	for i := range 12 {
		paths = append(paths, durationFixture(t, root, i))
	}
	synctest.Test(t, func(t *testing.T) {
		s := newTestThumbnailService(t, "")
		defer s.Shutdown()
		var started atomic.Int32
		s.probeDuration = func(ctx context.Context, path string) (float64, error) {
			started.Add(1)
			<-ctx.Done()
			return 0, ctx.Err()
		}
		done := make(chan error, len(paths))
		for _, path := range paths {
			go func() {
				_, err := s.VideoDurationContext(t.Context(), path)
				done <- err
			}()
		}
		synctest.Wait()
		require.EqualValues(t, 4, started.Load())
		s.Shutdown()
		synctest.Wait()
		require.EqualValues(t, 4, started.Load(), "queued work must not launch after shutdown")
		require.Len(t, done, len(paths))
		for range paths {
			require.ErrorIs(t, <-done, context.Canceled)
		}
	})
}

func TestDurationProbeTimeout(t *testing.T) {
	path := durationFixture(t, t.TempDir(), 0)
	synctest.Test(t, func(t *testing.T) {
		s := newTestThumbnailService(t, "")
		defer s.Shutdown()
		s.probeDuration = func(ctx context.Context, path string) (float64, error) {
			<-ctx.Done()
			return 0, ctx.Err()
		}
		start := time.Now()
		_, err := s.VideoDurationContext(t.Context(), path)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, 10*time.Second, time.Since(start))
	})
}

func TestDurationFailureExpiresAndFileChangeBypassesIt(t *testing.T) {
	path := durationFixture(t, t.TempDir(), 0)
	synctest.Test(t, func(t *testing.T) {
		s := newTestThumbnailService(t, "")
		defer s.Shutdown()
		var probes int
		s.probeDuration = func(ctx context.Context, path string) (float64, error) {
			probes++
			if probes <= 2 {
				return 0, errors.New("incomplete video")
			}
			return 12, nil
		}
		for range 2 {
			_, err := s.VideoDurationContext(t.Context(), path)
			require.Error(t, err)
		}
		require.Equal(t, 1, probes, "avoid repeating failed probes")
		time.Sleep(durationFailureTTL)
		_, err := s.VideoDurationContext(t.Context(), path)
		require.Error(t, err)
		require.Equal(t, 2, probes)
		require.Zero(t, s.durCache.Len(), "failures must never enter persisted cache")
		require.NoError(t, os.Chtimes(path, time.Now(), time.Now()))
		duration, err := s.VideoDurationContext(t.Context(), path)
		require.NoError(t, err)
		require.Equal(t, 12.0, duration)
		require.Equal(t, 3, probes)
	})
}

func TestFFprobeDurationRejectsNonFinite(t *testing.T) {
	for _, output := range []string{"NaN", "Inf", "+Inf", "-Inf"} {
		_, ok := parseFFprobeDuration(output)
		require.False(t, ok, output)
	}
}

func TestDurationCachePreservesRecencyAcrossRestart(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	a, b, c := durationFixture(t, root, 1), durationFixture(t, root, 2), durationFixture(t, root, 3)
	open := func() *ThumbnailService {
		s, err := NewThumbnailService(cache, 150, "jpg", "")
		require.NoError(t, err)
		s.durCache.Resize(2)
		s.probeDuration = func(ctx context.Context, path string) (float64, error) {
			return 42.5, nil
		}
		return s
	}
	read := func(s *ThumbnailService, path string) {
		d, err := s.VideoDurationContext(t.Context(), path)
		require.NoError(t, err)
		require.Equal(t, 42.5, d)
	}

	first := open()
	read(first, a)
	read(first, b)
	first.Shutdown()

	// This session only changes recency. JSON map key ordering must not
	// cause the more recently used file a to be evicted on restart.
	second := open()
	read(second, a)
	second.Shutdown()

	third := open()
	defer third.Shutdown()
	read(third, c)
	key := func(path string) string {
		return path + "|" + mustModTime(t, path).Format(time.RFC3339Nano)
	}
	require.Equal(t, []string{key(a), key(c)}, third.durCache.Keys())
}
