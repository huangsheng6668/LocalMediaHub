package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHlsRestoreWaiters(t *testing.T) {
	for _, outcome := range []string{"published", "evicted", "shutdown", "missing", "publishedAfterMiss"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := NewStreamingService("", nil, 1)
				s.hlsDir = t.TempDir()
				defer s.CloseHLS()
				src := filepath.Join(t.TempDir(), "movie.mp4")
				mt := time.Now()
				key := hlsSessionKey(src, mt, fallbackEncoderName, 0)
				cached := completedHlsFixture(t, s.hlsDir, key)

				// Hold the same reservation as a verifier outside hlsMu.
				// There is valid data on disk, but nobody may readmit it yet.
				check := &hlsRestore{done: make(chan struct{})}
				s.hlsRestores = map[string]*hlsRestore{key: check}
				s.indexHlsCache()
				require.Empty(t, s.hlsSessions)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				leaving := make(chan error, 1)
				go func() {
					_, err := s.GetOrCreateHlsSessionContext(ctx, src, mt, 0)
					leaving <- err
				}()
				segments := make(chan error, 8)
				for range cap(segments) {
					go func() {
						_, err := s.HlsSegmentPath(t.Context(), src, mt, 0, "seg00000.ts")
						segments <- err
					}()
				}
				synctest.Wait()
				require.True(t, check.requested)
				require.Empty(t, leaving)
				require.Empty(t, segments)
				_, err := s.HlsSegmentPath(t.Context(), src, mt, 9, "seg00000.ts")
				require.ErrorIs(t, err, os.ErrNotExist, "unrelated key must not block")
				cancel()
				synctest.Wait()
				require.ErrorIs(t, <-leaving, context.Canceled)
				require.Empty(t, segments)

				var want error
				if outcome == "shutdown" {
					s.CloseHLS()
					want = ErrTranscodeSlotUnavailable
				} else {
					// A late waiter can observe that the entry has already
					// been evicted by the time it reacquires hlsMu.
					if outcome == "evicted" {
						require.NoError(t, cached.removeArtifacts(true, nil))
						want = os.ErrNotExist
					}
					s.hlsMu.Lock()
					delete(s.hlsRestores, key)
					if outcome == "missing" || outcome == "publishedAfterMiss" {
						// Simulate a miss followed by a now-valid directory.
						// Only a published session may override the shared miss.
						check.err = os.ErrNotExist
					}
					if outcome == "missing" {
						want = os.ErrNotExist
					}
					if outcome == "published" || outcome == "publishedAfterMiss" {
						s.hlsSessions[key] = cached
					}
					close(check.done)
					s.hlsMu.Unlock()
				}
				for range cap(segments) {
					require.ErrorIs(t, <-segments, want)
				}
				if outcome == "missing" {
					// A later request must not see the previous generation's miss.
					_, err := s.HlsSegmentPath(t.Context(), src, mt, 0, "seg00000.ts")
					require.NoError(t, err)
				}
				require.Empty(t, s.transcodeReservations)
			})
		})
	}
}

func TestHlsRestoreRetriesRepairedDirectory(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	s.hlsDir = t.TempDir()
	defer s.CloseHLS()
	src := filepath.Join(t.TempDir(), "movie.mp4")
	mt := time.Now()
	key := hlsSessionKey(src, mt, fallbackEncoderName, 0)
	cached := completedHlsFixture(t, s.hlsDir, key)
	segment := filepath.Join(cached.dir, "seg00000.ts")
	require.NoError(t, os.Truncate(segment, 3))
	_, err := s.HlsSegmentPath(t.Context(), src, mt, 0, "seg00000.ts")
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Empty(t, s.hlsRestores)
	require.Empty(t, s.hlsSessions)
	require.NoError(t, os.WriteFile(segment, make([]byte, 4096), 0600))
	got, err := s.HlsSegmentPath(t.Context(), src, mt, 0, "seg00000.ts")
	require.NoError(t, err)
	require.Equal(t, segment, got)
}

func TestHlsEntryCountBatchBoundary(t *testing.T) {
	dir := t.TempDir()
	for i := range 256 {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("seg%05d.ts", i)), []byte{1}, 0600))
	}
	require.True(t, hasHlsEntryCount(dir, 256, nil))
	require.False(t, hasHlsEntryCount(dir, 257, nil))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "other"), 0700))
	require.False(t, hasHlsEntryCount(dir, 256, nil))
	require.True(t, hasHlsEntryCount(dir, 257, nil))
	stop := make(chan struct{})
	close(stop)
	require.False(t, hasHlsEntryCount(dir, 257, stop))
}
