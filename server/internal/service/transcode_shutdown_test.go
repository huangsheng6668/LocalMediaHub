package service

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCloseHLSDrainsQueueAndRejectsLateSessions(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	s.hlsDir = t.TempDir()
	release, ok := s.acquireTranscodeSlot(t.Context())
	require.True(t, ok)
	defer release()
	source := filepath.Join(t.TempDir(), "clip.mp4")
	result := make(chan error, 1)
	go func() {
		_, err := s.GetOrCreateHlsSession(source, time.Time{}, 0)
		result <- err
	}()
	require.Eventually(t, func() bool {
		running, _ := s.HlsStatus()
		return running == 1
	}, 2*time.Second, time.Millisecond)
	var clients sync.WaitGroup
	for range 8 {
		clients.Go(s.CloseHLS)
	}
	clients.Wait()
	running, total := s.HlsStatus()
	require.Zero(t, running)
	require.Zero(t, total)
	require.ErrorIs(t, <-result, ErrTranscodeSlotUnavailable)
	_, err := s.GetOrCreateHlsSession(source, time.Time{}, 0)
	require.ErrorIs(t, err, ErrTranscodeSlotUnavailable)
}
