package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Spec 2026-09-03-hls-transcode (Phase B1): transcoded output is written as
// HLS segments under .cache/hls/<session-key>/ so clients get native random
// seeking and completed transcodes double as a disk cache. The legacy
// single-pipe fMP4 path (serveTranscoded) stays untouched for the web
// client until Phase B2.

// DefaultHlsCacheDir hosts HLS transcode sessions (relative to server CWD).
const DefaultHlsCacheDir = ".cache/hls"

// DefaultHlsDiskCapBytes bounds the total on-disk HLS cache. Completed
// sessions beyond the cap are evicted oldest-first; same posture as the
// thumbnail disk cap (Phase 9 M-3) — a constant, not config (YAGNI).
const DefaultHlsDiskCapBytes int64 = 4 << 30 // 4 GiB

// hlsIdleTimeout kills a still-running session whose last playlist/segment
// fetch is older than this (client gone mid-transcode).
const hlsIdleTimeout = 3 * time.Minute

// hlsPlaylistWait bounds how long GetOrCreateHlsSession waits for ffmpeg
// to emit the first playlist + segment before declaring the session failed.
const hlsPlaylistWait = 8 * time.Second

const hlsPlaylistName = "index.m3u8"

const hlsSlotWaitTimeout = 30 * time.Second

var ErrTranscodeSlotUnavailable = errors.New("transcode capacity unavailable")

// hlsSegmentNameRe is the strict whitelist for segment file names. ffmpeg
// writes seg%05d.ts; anything else (traversal, extensions, case games) is
// rejected before it ever reaches a path join.
var hlsSegmentNameRe = regexp.MustCompile(`^seg[0-9]{5}\.ts$`)

func validHlsSegmentName(name string) bool {
	return hlsSegmentNameRe.MatchString(name)
}

// hlsSessionKey derives the on-disk session identity: same file + same
// modtime + same encoder + same seek anchor reuses the session; a changed
// file (or a different start offset) naturally rotates to a fresh key.
func hlsSessionKey(cleanPath string, modTime time.Time, encoder string, startSec int64) string {
	sum := sha256.Sum256([]byte(cleanPath + "|" + fmt.Sprintf("%d", modTime.UnixNano()) + "|" + encoder + "|" + strconv.FormatInt(startSec, 10)))
	return hex.EncodeToString(sum[:])[:16]
}

// hlsSession is one ffmpeg-backed HLS transcode (running) or its completed
// on-disk artifact set (cache hit).
type hlsSession struct {
	key      string
	dir      string
	playlist string
	done     chan struct{} // closed when ffmpeg exited
	ctx      context.Context
	cancel   context.CancelFunc

	// srcPath/startSec pin the session identity inputs that cancelSibling
	// sessions and playlist rewriting need beyond the key hash itself.
	srcPath  string
	startSec int64

	mu         sync.Mutex
	running    bool
	err        error
	lastAccess time.Time
	size       int64 // total segment bytes; computed once when ffmpeg exits
}

func (s *hlsSession) Touch() {
	s.mu.Lock()
	s.lastAccess = time.Now()
	s.mu.Unlock()
}

func (s *hlsSession) LastAccess() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastAccess
}

func (s *hlsSession) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *hlsSession) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// SegmentPath returns the absolute path for a validated segment name.
// Callers must still handle os.Stat misses (segment not yet written).
func (s *hlsSession) SegmentPath(name string) (string, bool) {
	if !validHlsSegmentName(name) {
		return "", false
	}
	return filepath.Join(s.dir, name), true
}

// PlaylistPath returns the absolute path of the session playlist.
func (s *hlsSession) PlaylistPath() string {
	return s.playlist
}

// hlsSegmentEndpoint renders the client-facing URI for one segment. The path
// and name are query params (the segment route reads both), so the URI is
// origin-relative and stays valid no matter which URL served the playlist.
// startSec (>0) carries the session's seek anchor so the segment endpoint
// dedups onto the same session the playlist came from.
func hlsSegmentEndpoint(sourcePath, name string, startSec int64) string {
	uri := "/api/v1/media/hls/segment?path=" + url.QueryEscape(sourcePath) + "&name=" + url.QueryEscape(name)
	if startSec > 0 {
		uri += "&start=" + strconv.FormatInt(startSec, 10)
	}
	return uri
}

// ClientPlaylist returns the playlist body with bare segment filenames
// rewritten to absolute /api/v1/media/hls/segment URLs. ffmpeg lists segments
// as plain names; resolved against the playlist's own URL those would drop
// the required path/name query params and 404 on every segment. Absolute
// paths resolve against the origin for both hls.js and ExoPlayer. Only lines
// passing the segment-name whitelist are rewritten; everything else is
// passed through verbatim.
func (s *hlsSession) ClientPlaylist(sourcePath string, startSec int64) ([]byte, error) {
	data, err := os.ReadFile(s.playlist)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if name := strings.TrimSpace(line); validHlsSegmentName(name) {
			lines[i] = hlsSegmentEndpoint(sourcePath, name, startSec)
		}
	}
	return []byte(strings.Join(lines, "\n")), nil
}

// GetOrCreateHlsSession returns the HLS session for the given source file,
// starting ffmpeg on first request. modTime must come from the caller stat
// of the already-validated path and pins the session identity. startSec >
// 0 anchors the transcode at that seek offset (input-side -ss) so clients
// can jump anywhere in a not-yet-transcoded file; the playlist's media
// timeline then runs 0..(duration-startSec) with 0 ≡ absolute startSec.
func (s *StreamingService) GetOrCreateHlsSession(path string, modTime time.Time, startSec int64) (*hlsSession, error) {
	select {
	case <-s.hlsStop:
		return nil, ErrTranscodeSlotUnavailable
	default:
	}
	if startSec < 0 {
		startSec = 0
	}
	enc := s.prober.resolve()
	key := hlsSessionKey(filepath.Clean(path), modTime, enc.Name, startSec)

	s.hlsMu.Lock()
	// The encoder probe may have overlapped shutdown. Registration and the
	// final admission check must be atomic with respect to CloseHLS.
	select {
	case <-s.hlsStop:
		s.hlsMu.Unlock()
		return nil, ErrTranscodeSlotUnavailable
	default:
	}
	if sess, ok := s.hlsSessions[key]; ok {
		s.hlsMu.Unlock()
		sess.Touch()
		return sess, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	sess := &hlsSession{
		key:        key,
		dir:        filepath.Join(s.hlsDir, key),
		playlist:   filepath.Join(s.hlsDir, key, hlsPlaylistName),
		lastAccess: time.Now(),
		done:       make(chan struct{}),
		running:    true,
		srcPath:    filepath.Clean(path),
		startSec:   startSec,
		ctx:        ctx,
		cancel:     cancel,
	}
	s.hlsSessions[key] = sess
	s.hlsWorkers.Add(1)
	defer s.hlsWorkers.Done()
	s.hlsMu.Unlock()

	// Spec 2026-09-06-hls-seek-restart: a fresh anchor for this file
	// supersedes any still-running older one — without this, every re-anchor
	// would strand an ffmpeg burning a transcode slot until the idle reaper.
	s.cancelSiblingSessions(sess)

	if err := s.startHlsFFmpeg(sess, path, enc); err != nil {
		return nil, err
	}
	s.startHlsReaper()
	return sess, nil
}

// cancelSiblingSessions kills still-running sessions transcoding the same
// source file (completed cache sessions are left alone — they still serve
// open-from-beginning and survive under the disk cap).
func (s *StreamingService) cancelSiblingSessions(sess *hlsSession) {
	s.hlsMu.Lock()
	defer s.hlsMu.Unlock()
	for _, other := range s.hlsSessions {
		if other == sess || !other.Running() || other.srcPath != sess.srcPath {
			continue
		}
		if other.cancel != nil {
			slog.Info("hls transcode superseded by newer seek anchor, killing", "key", other.key, "newAnchor", sess.startSec)
			other.cancel() // waiter goroutine drops the session + dir
		}
	}
}

// buildHlsArgs assembles the ffmpeg argv for one HLS session. startSec > 0
// becomes an input-side -ss (fast seek; the demuxer jumps before any decode,
// so re-anchoring at an arbitrary position starts emitting segments within
// ~a second instead of after minutes of catch-up transcoding).
func buildHlsArgs(safePath string, startSec int64, enc resolvedEncoder, segDir, playlistPath string) []string {
	args := []string{"-y"}
	if startSec > 0 {
		args = append(args, "-ss", strconv.FormatInt(startSec, 10))
	}
	args = append(args, "-i", safePath)
	args = append(args, "-vcodec", enc.Name)
	args = append(args, knownEncoderArgs[enc.Name]...)
	args = append(args,
		// Downconvert to 8-bit 4:2:0. Hardware encoders reject 10-bit input
		// ("10 bit encode not supported"), failing the whole session with a
		// 503 on H.264 High 10 sources; already-8-bit inputs are unaffected.
		"-pix_fmt", "yuv420p",
		// The HLS muxer only splits on keyframes; without this the encoder
		// default GOP (~250 frames ≈ 8s) doubles hls_time and seek
		// granularity. -g works for NVENC/QSV/AMF/libx264 alike, whereas
		// -force_key_frames is silently ignored by NVENC (spec 2026-10-30).
		"-g", "120",
		"-acodec", "aac",
		"-sn", // discard subtitle streams (PGS/VobSub would fail HLS muxing)
		"-dn", // discard data streams
		"-f", "hls",
		"-hls_time", "4",
		"-hls_list_size", "0",
		"-hls_playlist_type", "event",
		"-hls_flags", "independent_segments",
		"-hls_segment_filename", filepath.Join(segDir, "seg%05d.ts"),
		playlistPath,
	)
	return args
}

// startHlsFFmpeg spawns the transcode and blocks until the playlist is
// visible or the session fails. All cleanup (dir removal on failure, map
// eviction) happens in the waiter goroutine so kill paths cannot race.
func (s *StreamingService) startHlsFFmpeg(sess *hlsSession, path string, enc resolvedEncoder) error {
	safePath, err := sanitizeMediaArg(path)
	if err != nil {
		sess.cancel()
		sess.mu.Lock()
		sess.running = false
		sess.err = err
		sess.mu.Unlock()
		close(sess.done)
		s.dropHlsSession(sess)
		return err
	}
	if err := os.MkdirAll(sess.dir, 0o755); err != nil {
		sess.cancel()
		sess.mu.Lock()
		sess.running = false
		sess.err = err
		sess.mu.Unlock()
		close(sess.done)
		s.dropHlsSession(sess)
		return err
	}

	args := buildHlsArgs(safePath, sess.startSec, enc, sess.dir, sess.playlist)

	waitCtx, waitCancel := context.WithTimeout(sess.ctx, hlsSlotWaitTimeout)
	release, acquired := s.acquireTranscodeSlot(waitCtx)
	waitCancel()
	if !acquired {
		sess.cancel()
		sess.mu.Lock()
		sess.running = false
		sess.err = ErrTranscodeSlotUnavailable
		sess.mu.Unlock()
		close(sess.done)
		os.RemoveAll(sess.dir)
		s.dropHlsSession(sess)
		return ErrTranscodeSlotUnavailable
	}

	cmd := exec.CommandContext(sess.ctx, ffmpegBin, args...)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return os.ErrProcessDone
	}
	if err := cmd.Start(); err != nil {
		sess.cancel()
		release()
		sess.mu.Lock()
		sess.running = false
		sess.err = err
		sess.mu.Unlock()
		close(sess.done)
		os.RemoveAll(sess.dir)
		s.dropHlsSession(sess)
		return err
	}
	slog.Info("hls transcode session started", "key", sess.key, "encoder", enc.Name, "file", filepath.Base(path))

	s.hlsWorkers.Go(func() {
		defer close(sess.done)
		waitErr := cmd.Wait()
		sess.cancel()
		release()
		sess.mu.Lock()
		sess.running = false
		sess.err = waitErr
		sess.mu.Unlock()
		if waitErr != nil {
			// Any failed transcode is dropped entirely: a truncated playlist
			// that ends mid-episode is a worse trap than a clean restart.
			os.RemoveAll(sess.dir)
			s.dropHlsSession(sess)
			slog.Warn("hls transcode session failed, dropped", "key", sess.key, "error", waitErr)
			return
		}
		sess.mu.Lock()
		sess.size = hlsDirSize(sess.dir)
		sess.mu.Unlock()
		slog.Info("hls transcode session complete", "key", sess.key, "bytes", sess.size)
	})

	// Wait (bounded) for the first playlist + segment so the initial client
	// request can be served synchronously.
	deadline := time.Now().Add(hlsPlaylistWait)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for time.Now().Before(deadline) {
		if hlsSessionUsable(sess.dir) {
			return nil
		}
		select {
		case <-sess.done:
			// Short sources can finish before the poll notices the playlist:
			// a clean exit with a usable artifact is SUCCESS, not failure.
			if sess.Err() == nil && hlsSessionUsable(sess.dir) {
				return nil
			}
			return fmt.Errorf("transcode failed: %v", sess.Err())
		case <-ticker.C:
		}
	}
	// Still no playlist after the deadline: kill and drop. The waiter
	// goroutine performs the actual cleanup once cmd.Wait returns.
	sess.cancel()
	<-sess.done
	return fmt.Errorf("transcode session timed out waiting for playlist")
}

// dropHlsSession removes a session from the registry (idempotent).
func (s *StreamingService) dropHlsSession(sess *hlsSession) {
	s.hlsMu.Lock()
	delete(s.hlsSessions, sess.key)
	s.hlsMu.Unlock()
}

func hlsSessionUsable(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, hlsPlaylistName)); err != nil {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if validHlsSegmentName(e.Name()) {
			return true
		}
	}
	return false
}

func hlsDirSize(dir string) int64 {
	var total int64
	filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, statErr := d.Info(); statErr == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

// startHlsReaper lazily starts the single background reaper loop.
func (s *StreamingService) startHlsReaper() {
	s.hlsReaperOnce.Do(func() {
		s.hlsWorkers.Go(func() {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-s.hlsStop:
					return
				case <-ticker.C:
					s.reapHlsSessions()
				}
			}
		})
	})
}

// reapHlsSessions kills idle running sessions (client gone mid-transcode:
// delete entirely per spec — incomplete sessions never become cache) and
// evicts oldest completed sessions past the disk cap.
func (s *StreamingService) reapHlsSessions() {
	now := time.Now()
	s.hlsMu.Lock()
	defer s.hlsMu.Unlock()

	var completed []*hlsSession
	var total int64
	for _, sess := range s.hlsSessions {
		if sess.Running() {
			if now.Sub(sess.LastAccess()) > hlsIdleTimeout && sess.cancel != nil {
				slog.Warn("hls transcode session idle, killing", "key", sess.key)
				sess.cancel() // waiter goroutine drops the session + dir
			}
			continue
		}
		completed = append(completed, sess)
		total += sess.size
	}
	if total <= s.hlsDiskCap {
		return
	}
	sort.Slice(completed, func(i, j int) bool {
		return completed[i].LastAccess().Before(completed[j].LastAccess())
	})
	for _, sess := range completed {
		if total <= s.hlsDiskCap {
			break
		}
		total -= sess.size
		os.RemoveAll(sess.dir)
		delete(s.hlsSessions, sess.key)
		slog.Info("hls cache session evicted", "key", sess.key, "bytes", sess.size)
	}
}

// CloseHLS stops the reaper and kills every running session; completed
// sessions stay on disk as cache for the next process. Wired into
// Server.Stop.
func (s *StreamingService) CloseHLS() {
	s.hlsMu.Lock()
	select {
	case <-s.hlsStop:
	default:
		close(s.hlsStop)
		for _, sess := range s.hlsSessions {
			if sess.Running() && sess.cancel != nil {
				sess.cancel()
			}
		}
	}
	s.hlsMu.Unlock()
	// Cleanup of a failed process uses hlsMu to drop its session.
	s.hlsWorkers.Wait()
}

// HlsStatus reports session counts for the admin status endpoint.
func (s *StreamingService) HlsStatus() (running, total int) {
	s.hlsMu.Lock()
	defer s.hlsMu.Unlock()
	total = len(s.hlsSessions)
	for _, sess := range s.hlsSessions {
		if sess.Running() {
			running++
		}
	}
	return running, total
}
