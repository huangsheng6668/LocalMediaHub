package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHlsReopenCompletedSegmentsWithoutEncoder(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	s.hlsDir = t.TempDir()
	defer s.CloseHLS()
	path := filepath.Join(t.TempDir(), "movie.mp4")
	mt := time.Now()
	const start = 13
	key := hlsSessionKey(path, mt, fallbackEncoderName, start)
	dir := filepath.Join(s.hlsDir, key)
	previous := &hlsSession{
		key: key, dir: dir, playlist: filepath.Join(dir, hlsPlaylistName),
		srcPath: path, startSec: start, encoder: resolvedEncoder{Name: fallbackEncoderName},
	}
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(previous.playlist, []byte("#EXTM3U\n#EXTINF:4,\nseg00000.ts\n#EXT-X-ENDLIST\n"), 0600))
	segment := filepath.Join(dir, "seg00000.ts")
	require.NoError(t, os.WriteFile(segment, []byte("data"), 0600))
	digest, size, _, err := previous.fingerprint(nil)
	require.NoError(t, err)
	require.False(t, previous.restore(nil), "no completion record, never reuse partial output")
	require.NoError(t, os.WriteFile(filepath.Join(dir, hlsCompleteFile), digest, 0600))
	previous.key = hlsSessionKey(path, mt, "h264_nvenc", start)
	require.False(t, previous.restore(nil), "encoder settings changed")
	previous.key = key
	// A native client may still have the playlist after a server restart.
	got, err := s.HlsSegmentPath(t.Context(), path, mt, start, "seg00000.ts")
	require.NoError(t, err)
	require.Equal(t, segment, got)
	session, err := s.GetOrCreateHlsSession(path, mt, start)
	require.NoError(t, err)
	require.False(t, session.Running())
	require.Equal(t, size+int64(len(digest)), session.size)
	require.Zero(t, s.TranscodeStatus().Active)
	_, err = s.HlsSegmentPath(t.Context(), path, mt.Add(time.Second), start, "seg00000.ts")
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = s.HlsSegmentPath(t.Context(), path, mt, start, "../seg00000.ts")
	require.ErrorIs(t, err, ErrInvalidHlsSegment)
	_, err = s.HlsSegmentPath(t.Context(), path, mt, start, "seg00001.ts")
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, os.WriteFile(segment, []byte("d"), 0600))
	require.False(t, previous.restore(nil), "non-empty truncated segment")
	require.NoError(t, os.Remove(segment))
	require.False(t, previous.restore(nil), "missing segment")
	require.NoError(t, os.WriteFile(segment, []byte("data"), 0600))
	require.NoError(t, os.WriteFile(previous.playlist, []byte("#EXTM3U\n#EXTINF:3,\nseg00000.ts\n#EXT-X-ENDLIST\n"), 0600))
	require.False(t, previous.restore(nil), "changed manifest")
	s.CloseHLS()
	require.DirExists(t, dir)
}

func TestHlsWaitForSharedStartupAndIgnoreStaleSegment(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	s.hlsDir = t.TempDir()
	release, ok := s.acquireTranscodeSlot(t.Context())
	require.True(t, ok)
	defer release()
	defer s.CloseHLS()
	path := filepath.Join(t.TempDir(), "movie.mp4")
	mt := time.Now()
	result := make(chan error, 1)
	go func() {
		_, err := s.GetOrCreateHlsSession(path, mt, 8)
		result <- err
	}()
	require.Eventually(t, func() bool {
		running, _ := s.HlsStatus()
		return running == 1
	}, 2*time.Second, time.Millisecond)

	// A request for an old segment must not reserve a slot or kill the seek.
	_, err := s.HlsSegmentPath(t.Context(), path, mt, 0, "seg00000.ts")
	require.ErrorIs(t, err, os.ErrNotExist)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = s.GetOrCreateHlsSessionContext(ctx, path, mt, 8)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	s.CloseHLS()
	require.ErrorIs(t, <-result, ErrTranscodeSlotUnavailable)
}

func completedHlsFixture(t *testing.T, root, key string) *hlsSession {
	t.Helper()
	sess := newHlsSession(root, key)
	require.NoError(t, os.MkdirAll(sess.dir, 0700))
	require.NoError(t, os.WriteFile(sess.playlist, []byte("#EXTM3U\n#EXTINF:4,\nseg00000.ts\n#EXT-X-ENDLIST\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(sess.dir, "seg00000.ts"), make([]byte, 4096), 0600))
	record, _, _, err := sess.fingerprint(nil)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(sess.dir, hlsCompleteFile), record, 0600))
	require.True(t, sess.restore(nil))
	close(sess.done)
	close(sess.ready)
	return sess
}

func TestHlsRestartBudgetIncludesUnrequestedEntriesAndProtectsOtherFiles(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	s.hlsDir = t.TempDir()
	defer s.CloseHLS()
	old := completedHlsFixture(t, s.hlsDir, "0000000000000000")
	ago := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(old.dir, hlsCompleteFile), ago, ago))
	src := filepath.Join(t.TempDir(), "movie.mp4")
	mt := time.Now()
	current := completedHlsFixture(t, s.hlsDir, hlsSessionKey(src, mt, fallbackEncoderName, 0))
	s.hlsDiskCap = current.size

	legacy := completedHlsFixture(t, s.hlsDir, "aaaaaaaaaaaaaaaa")
	require.NoError(t, os.Remove(filepath.Join(legacy.dir, hlsCompleteFile)))
	mixed := completedHlsFixture(t, s.hlsDir, "bbbbbbbbbbbbbbbb")
	extra := filepath.Join(mixed.dir, "my notes.txt")
	require.NoError(t, os.WriteFile(extra, []byte("not a segment"), 0600))
	damaged := completedHlsFixture(t, s.hlsDir, "cccccccccccccccc")
	require.NoError(t, os.Truncate(filepath.Join(damaged.dir, "seg00000.ts"), 42))

	// The first access opens the current title. The reaper must also account
	// for the other title without requiring anyone to request it.
	session, err := s.GetOrCreateHlsSession(src, mt, 0)
	require.NoError(t, err)
	require.Equal(t, current.dir, session.dir)
	require.Eventually(t, func() bool {
		_, err := os.Stat(old.dir)
		return os.IsNotExist(err)
	}, 3*time.Second, time.Millisecond)
	s.CloseHLS()
	for _, other := range []*hlsSession{legacy, mixed, damaged, current} {
		require.FileExists(t, other.playlist)
	}
	require.FileExists(t, extra)
	_, total := s.HlsStatus()
	require.Equal(t, 1, total)
}

func TestHlsEvictionRejectsLinksOrNewForeignFiles(t *testing.T) {
	root := t.TempDir()
	sess := completedHlsFixture(t, root, "aaaaaaaaaaaaaaaa")
	require.NoError(t, os.Mkdir(filepath.Join(sess.dir, "child"), 0700))
	require.Error(t, sess.removeArtifacts(true, nil))
	require.FileExists(t, sess.playlist)
	link := newHlsSession(root, "bbbbbbbbbbbbbbbb")
	if err := os.Symlink(sess.dir, link.dir); err == nil {
		require.False(t, link.restore(nil))
		require.Error(t, link.removeArtifacts(true, nil))
		require.FileExists(t, sess.playlist)
	}
}

func TestHlsConcurrentDiskAdmissionAndShutdown(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	s.hlsDir = t.TempDir()
	mt := time.Now()
	src := filepath.Join(t.TempDir(), "video.mp4")
	for i := range int64(12) {
		completedHlsFixture(t, s.hlsDir, hlsSessionKey(src, mt, fallbackEncoderName, i))
	}
	_, err := s.GetOrCreateHlsSession(src, mt, 0)
	require.NoError(t, err)
	results := make(chan error, 24)
	for i := range cap(results) {
		go func() {
			_, err := s.HlsSegmentPath(t.Context(), src, mt, int64(i%12), "seg00000.ts")
			results <- err
		}()
	}
	s.CloseHLS()
	for range cap(results) {
		err := <-results
		if err != nil {
			require.ErrorIs(t, err, ErrTranscodeSlotUnavailable)
		}
	}
	require.Zero(t, s.TranscodeStatus().Active)
	_, err = s.GetOrCreateHlsSession(src, mt, 0)
	require.ErrorIs(t, err, ErrTranscodeSlotUnavailable)
}

func TestHlsOverBudgetProtectsActiveClientsThenEvicts(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	s.hlsDir = t.TempDir()
	defer s.CloseHLS()
	sess := completedHlsFixture(t, s.hlsDir, "0123456789abcdef")
	s.hlsDiskCap = sess.size - 1
	s.hlsSessions[sess.key] = sess

	// Rechecking the grace period cannot delete a recently served playlist.
	// A segment touch extends protection without creating another timer.
	sess.lastAccess = time.Now().Add(-hlsPlaybackGrace / 2)
	first := s.reapHlsSessions()
	require.Equal(t, sess.LastAccess().Add(hlsPlaybackGrace), first)
	sess.Touch()
	second := s.reapHlsSessions()
	require.True(t, second.After(first))
	require.FileExists(t, sess.playlist)
	sess.lastAccess = time.Now().Add(-hlsPlaybackGrace - time.Second)
	require.True(t, s.reapHlsSessions().IsZero())
	require.NoDirExists(t, sess.dir)
}

func TestHlsReaperWakesAfterGraceWithoutAnotherCompletion(t *testing.T) {
	s := NewStreamingService("", nil, 1)
	s.hlsDir = t.TempDir()
	defer s.CloseHLS()
	sess := completedHlsFixture(t, s.hlsDir, "0123456789abcdef")
	s.hlsDiskCap = sess.size - 1
	sess.lastAccess = time.Now().Add(-hlsPlaybackGrace + 150*time.Millisecond)
	s.hlsSessions[sess.key] = sess
	s.startHlsReaper()
	require.Eventually(t, func() bool {
		_, total := s.HlsStatus()
		return total == 0
	}, 3*time.Second, 10*time.Millisecond)
	require.NoDirExists(t, sess.dir)
}
