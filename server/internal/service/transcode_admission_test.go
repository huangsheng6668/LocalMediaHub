package service

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHlsStartupOwnerLeavesBeforeFollower(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	s.hlsDir = t.TempDir()
	release, ok := s.acquireTranscodeSlot(t.Context())
	require.True(t, ok)
	defer release()
	defer s.CloseHLS()
	mt := time.Now()
	src := filepath.Join(t.TempDir(), "shared.mp4")
	key := hlsSessionKey(src, mt, fallbackEncoderName, 0)
	start := func() (context.CancelFunc, <-chan error) {
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() {
			_, err := s.GetOrCreateHlsSessionContext(ctx, src, mt, 0)
			result <- err
		}()
		return cancel, result
	}
	waitForClients := func(n int) {
		require.Eventually(t, func() bool {
			s.hlsMu.Lock()
			defer s.hlsMu.Unlock()
			sess := s.hlsSessions[key]
			return sess != nil && sess.waiters == n && sess.ctx.Err() == nil
		}, 2*time.Second, time.Millisecond)
	}

	cancelFirst, first := start()
	waitForClients(1)
	cancelOther, other := start()
	waitForClients(2)
	cancelFirst()
	require.ErrorIs(t, <-first, context.Canceled)
	waitForClients(1)
	require.Len(t, s.transcodeReservations, 2, "one running pipe and one shared HLS request")
	cancelOther()
	require.ErrorIs(t, <-other, context.Canceled)
	require.Eventually(t, func() bool {
		_, total := s.HlsStatus()
		return total == 0 && len(s.transcodeReservations) == 1
	}, 2*time.Second, time.Millisecond)
	entries, err := os.ReadDir(s.hlsDir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestTranscodeQueueBoundedAndShared(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	s.hlsDir = t.TempDir()
	release, ok := s.acquireTranscodeSlot(t.Context())
	require.True(t, ok)
	defer release()
	defer s.CloseHLS()
	mt := time.Now()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiting := make(chan error, transcodeQueueLimit)
	for i := range cap(waiting) {
		go func() {
			_, err := s.GetOrCreateHlsSessionContext(ctx, filepath.Join(dir, fmt.Sprintf("%d.mp4", i)), mt, 0)
			waiting <- err
		}()
	}
	require.Eventually(t, func() bool {
		running, _ := s.HlsStatus()
		return running == transcodeQueueLimit
	}, 2*time.Second, time.Millisecond)

	reject, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	_, err := s.GetOrCreateHlsSessionContext(reject, filepath.Join(dir, "overflow.mp4"), mt, 0)
	require.ErrorIs(t, err, ErrTranscodeSlotUnavailable)
	if _, err := exec.LookPath(ffmpegBin); err == nil {
		req := httptest.NewRequestWithContext(reject, "GET", "/stream?transcode=true", nil)
		rec := httptest.NewRecorder()
		require.ErrorIs(t, s.ServeFile(rec, req, filepath.Join(dir, "pipe.mp4")), ErrTranscodeSlotUnavailable)
		require.Empty(t, rec.Header().Get("Content-Type"), "reject before writing video headers")
	}
	// Followers join without occupying new queue entries.
	short, leave := context.WithTimeout(ctx, 30*time.Millisecond)
	defer leave()
	_, err = s.GetOrCreateHlsSessionContext(short, filepath.Join(dir, "0.mp4"), mt, 0)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	cancel()
	for range cap(waiting) {
		require.ErrorIs(t, <-waiting, context.Canceled)
	}
	s.CloseHLS()
	require.Len(t, s.transcodeReservations, 1)
}

func TestCloseWaitsForLegacyPipesAndReleasesPendingSlot(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	release, ok := s.acquireTranscodeSlot(t.Context())
	require.True(t, ok)
	defer release()
	ctx, finish, ok := s.trackPipe(t.Context())
	require.True(t, ok)
	done := make(chan struct{})
	go func() {
		s.CloseHLS()
		close(done)
	}()
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("pipe not cancelled")
	}
	select {
	case <-done:
		t.Fatal("returned before pipe cleanup")
	default:
	}
	_, ok = s.acquireTranscodeSlot(ctx)
	require.False(t, ok)
	finish()
	<-done
	_, _, ok = s.trackPipe(t.Context())
	require.False(t, ok)
	require.Len(t, s.transcodeReservations, 1)
}
