package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

var ErrTranscodeSlotUnavailable = errors.New("transcode capacity unavailable")

// hlsSegmentNameRe is the strict whitelist for segment file names. ffmpeg
// writes seg%05d.ts; anything else (traversal, extensions, case games) is
// rejected before it ever reaches a path join.
var hlsSegmentNameRe = regexp.MustCompile(`^seg[0-9]{5}\.ts$`)

func validHlsSegmentName(name string) bool {
	return hlsSegmentNameRe.MatchString(name)
}

// Precompute a profile for each allowlisted encoder. Segment lookups need
// the same identity as playlist requests without rebuilding ffmpeg argv.
// The variable input, seek anchor and mtime are included below.
var hlsProfiles = func() map[string][sha256.Size]byte {
	profiles := make(map[string][sha256.Size]byte, len(knownEncoderArgs))
	for name := range knownEncoderArgs {
		args := buildHlsArgs("input", 1, resolvedEncoder{Name: name}, "", hlsPlaylistName)
		profiles[name] = sha256.Sum256([]byte(hlsCacheMagic + strings.Join(args, "\x00")))
	}
	return profiles
}()

func hlsSessionKey(cleanPath string, modTime time.Time, encoder string, startSec int64) string {
	profile := hlsProfiles[encoder]
	input := append(profile[:], cleanPath...)
	input = append(input, 0)
	input = strconv.AppendInt(input, modTime.UnixNano(), 10)
	input = append(input, 0)
	input = strconv.AppendInt(input, startSec, 10)
	sum := sha256.Sum256(input)
	return hex.EncodeToString(sum[:8])
}

// hlsSession is one ffmpeg-backed HLS transcode (running) or its completed
// on-disk artifact set (cache hit).
type hlsSession struct {
	key      string
	dir      string
	playlist string
	done     chan struct{} // closed when ffmpeg exited
	ready    chan struct{} // closed once the first segment or startup error is available
	startErr error         // published by closing ready
	waiters  int           // pending clients until ready, protected by hlsMu
	evicting chan struct{} // protected by hlsMu, closed after disk cleanup
	ctx      context.Context
	cancel   context.CancelFunc

	// srcPath/startSec pin the session identity inputs that cancelSibling
	// sessions and playlist rewriting need beyond the key hash itself.
	srcPath  string
	startSec int64
	encoder  resolvedEncoder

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

// GetOrCreateHlsSession returns the HLS session for the given source file,
// starting ffmpeg on first request. modTime must come from the caller stat
// of the already-validated path and pins the session identity. startSec >
// 0 anchors the transcode at that seek offset (input-side -ss) so clients
// can jump anywhere in a not-yet-transcoded file; the playlist's media
// timeline then runs 0..(duration-startSec) with 0 ≡ absolute startSec.
func (s *StreamingService) GetOrCreateHlsSession(path string, modTime time.Time, startSec int64) (*hlsSession, error) {
	return s.GetOrCreateHlsSessionContext(context.Background(), path, modTime, startSec)
}

// GetOrCreateHlsSessionContext detaches cancelled callers and abandons
// work only when the last client waiting for the first playlist leaves.
func (s *StreamingService) GetOrCreateHlsSessionContext(ctx context.Context, path string, modTime time.Time, startSec int64) (*hlsSession, error) {
	return s.hlsSession(ctx, path, modTime, startSec, true)
}

var ErrInvalidHlsSegment = errors.New("invalid HLS segment name")

// HlsSegmentPath may join an existing session or reopen a completed cache.
// Only a playlist can start an encoder: a late segment from an older seek
// must not kill the new anchor. A missing session is a recoverable 404.
func (s *StreamingService) HlsSegmentPath(ctx context.Context, path string, modTime time.Time, startSec int64, name string) (string, error) {
	if !validHlsSegmentName(name) {
		return "", ErrInvalidHlsSegment
	}
	sess, err := s.hlsSession(ctx, path, modTime, startSec, false)
	if err != nil {
		return "", err
	}
	segment := filepath.Join(sess.dir, name)
	if _, ok := regularHlsFile(segment); !ok {
		return "", os.ErrNotExist
	}
	return segment, nil
}

func (s *StreamingService) hlsSession(ctx context.Context, path string, modTime time.Time, startSec int64, allowStart bool) (*hlsSession, error) {
	select {
	case <-s.hlsStop:
		return nil, ErrTranscodeSlotUnavailable
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	src, err := sanitizeMediaArg(path)
	if err != nil {
		return nil, err
	}
	startSec = max(startSec, 0)
	enc := s.prober.resolve()
	key := hlsSessionKey(src, modTime, enc.Name, startSec)

	// Never overwrite another application's directory or a partial cache.
	// If a key is occupied by unverified data, try a deterministic alternate.
	for attempt := 0; attempt < 4; attempt++ {
		sess, err := s.admitHlsSession(ctx, key, src, startSec, enc, allowStart)
		if err != errIncompleteHls {
			return sess, err
		}
		sum := sha256.Sum256([]byte(hlsCacheMagic + key))
		key = hex.EncodeToString(sum[:8])
	}
	return nil, os.ErrNotExist
}

func (s *StreamingService) admitHlsSession(ctx context.Context, key, src string, startSec int64, enc resolvedEncoder, allowStart bool) (*hlsSession, error) {
	var sess *hlsSession
	var restoreErr error
	for {
		s.hlsMu.Lock()
		select {
		case <-s.hlsStop:
			s.hlsMu.Unlock()
			return nil, ErrTranscodeSlotUnavailable
		case <-ctx.Done():
			s.hlsMu.Unlock()
			return nil, ctx.Err()
		default:
		}
		current := s.hlsSessions[key]
		if current == nil {
			// A playlist may already have registered a new encoder after
			// a disk miss. Only reuse the miss if the key is still empty.
			if restoreErr != nil && !(allowStart && restoreErr == os.ErrNotExist) {
				s.hlsMu.Unlock()
				return nil, restoreErr
			}
			if check := s.hlsRestores[key]; check != nil {
				check.requested = true
				s.hlsMu.Unlock()
				select {
				case <-check.done:
					restoreErr = check.err
					continue
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-s.hlsStop:
					return nil, ErrTranscodeSlotUnavailable
				}
			}
			sess = newHlsSession(s.hlsDir, key)
			sess.srcPath, sess.startSec, sess.encoder = src, startSec, enc
			err := s.restoreHlsLocked(sess, true)
			if err == nil {
				s.startHlsReaper()
			}
			if ctx.Err() != nil {
				s.hlsMu.Unlock()
				return nil, ctx.Err()
			}
			if err == nil {
				s.hlsMu.Unlock()
				return sess, nil
			}
			if err != os.ErrNotExist || !allowStart {
				s.hlsMu.Unlock()
				return nil, err
			}
			break // only a playlist may start an encoder in a missing directory
		}
		restoreErr = nil
		if evicting := current.evicting; evicting != nil {
			s.hlsMu.Unlock()
			select {
			case <-evicting:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		// An interrupted start still owns the directory until its waiter
		// cleans up. Reconnects must not attach to the dying process.
		if current.ctx != nil && current.ctx.Err() != nil && current.Running() {
			s.hlsMu.Unlock()
			select {
			case <-current.done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		current.Touch()
		return s.waitHlsReady(ctx, current)
	}
	if !s.reserveTranscode() {
		s.hlsMu.Unlock()
		return nil, ErrTranscodeSlotUnavailable
	}
	sess.lastAccess = time.Now()
	s.hlsSessions[key] = sess
	sess.ctx, sess.cancel = context.WithCancel(context.Background())
	sess.running = true
	// Register and supersede in one critical section. Otherwise two
	// concurrent seeks can each cancel the other's new encoder.
	s.cancelSiblingSessions(sess)
	s.hlsWorkers.Go(func() {
		err := s.startHlsFFmpeg(sess)
		s.hlsMu.Lock()
		sess.startErr = err
		close(sess.ready)
		sess.waiters = 0
		s.hlsMu.Unlock()
		if err == nil {
			s.startHlsReaper()
		}
	})
	return s.waitHlsReady(ctx, sess)
}

// waitHlsReady takes ownership of hlsMu. Before publication every client,
// including the creator, has an equal vote. Once the playlist is usable,
// the session must outlive the request so segment fetches can follow.
func (s *StreamingService) waitHlsReady(ctx context.Context, sess *hlsSession) (*hlsSession, error) {
	select {
	case <-sess.ready:
	default:
		sess.waiters++
	}
	s.hlsMu.Unlock()
	select {
	case <-sess.ready:
		if sess.startErr != nil {
			return nil, sess.startErr
		}
		return sess, nil
	case <-ctx.Done():
		s.hlsMu.Lock()
		if sess.waiters > 0 {
			sess.waiters--
			if sess.waiters == 0 {
				sess.cancel()
			}
		}
		s.hlsMu.Unlock()
		return nil, ctx.Err()
	}
}

// cancelSiblingSessions kills still-running sessions transcoding the same
// source file (completed cache sessions are left alone — they still serve
// open-from-beginning and survive under the disk cap). Caller holds hlsMu.
func (s *StreamingService) cancelSiblingSessions(sess *hlsSession) {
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
func (s *StreamingService) startHlsFFmpeg(sess *hlsSession) error {
	fail := func(err error) error {
		sess.cancel()
		sess.mu.Lock()
		sess.running = false
		sess.err = err
		sess.mu.Unlock()
		close(sess.done)
		s.dropHlsSession(sess)
		return err
	}
	waitCtx, waitCancel := context.WithTimeout(sess.ctx, transcodeSlotWait)
	release, acquired := s.acquireReservedSlot(waitCtx)
	waitCancel()
	if !acquired {
		return fail(ErrTranscodeSlotUnavailable)
	}
	// An unverified playlist or old partial segment must never satisfy the
	// startup check. The registered session exclusively owns this key.
	if err := os.MkdirAll(s.hlsDir, 0o755); err != nil {
		release()
		return fail(err)
	}
	if err := os.Mkdir(sess.dir, 0o755); err != nil {
		release()
		return fail(err)
	}
	args := buildHlsArgs(sess.srcPath, sess.startSec, sess.encoder, sess.dir, sess.playlist)
	cmd := exec.CommandContext(sess.ctx, ffmpegBin, args...)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return os.ErrProcessDone
	}
	if err := cmd.Start(); err != nil {
		release()
		sess.removeArtifacts(false, nil)
		return fail(err)
	}
	slog.Info("hls transcode session started", "key", sess.key, "encoder", sess.encoder.Name, "file", filepath.Base(sess.srcPath))

	s.hlsWorkers.Go(func() {
		defer close(sess.done)
		waitErr := cmd.Wait()
		sess.cancel()
		release()
		var size int64
		if waitErr == nil {
			var digest []byte
			digest, size, _, waitErr = sess.fingerprint(nil)
			if waitErr == nil {
				// Persistence is optional. Keep a usable in-process session
				// even if the cache volume fills while publishing the marker.
				if err := os.WriteFile(filepath.Join(sess.dir, hlsCompleteFile), digest, 0600); err == nil {
					size += int64(len(digest))
				} else {
					slog.Warn("hls completion record unavailable", "key", sess.key, "error", err)
				}
			}
		}
		sess.mu.Lock()
		sess.size = size
		sess.lastAccess = time.Now()
		sess.running = false
		sess.err = waitErr
		sess.mu.Unlock()
		if waitErr != nil {
			sess.removeArtifacts(false, nil)
			s.dropHlsSession(sess)
			slog.Warn("hls transcode session failed, dropped", "key", sess.key, "error", waitErr)
			return
		}
		// The reaper owns deletion. A burst of completions needs just
		// one sweep and never blocks the encoder or an HTTP response.
		select {
		case s.hlsCompleted <- struct{}{}:
		default:
		}
		slog.Info("hls transcode session complete", "key", sess.key, "bytes", size)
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
	if _, ok := regularHlsFile(filepath.Join(dir, hlsPlaylistName)); !ok {
		return false
	}
	_, ok := regularHlsFile(filepath.Join(dir, "seg00000.ts"))
	return ok
}

// startHlsReaper lazily starts the single background reaper loop.
func (s *StreamingService) startHlsReaper() {
	s.hlsReaperOnce.Do(func() {
		s.hlsWorkers.Go(func() {
			s.indexHlsCache()
			timer := time.NewTimer(0)
			defer timer.Stop()
			for {
				select {
				case <-s.hlsStop:
					return
				case <-s.hlsCompleted:
				case <-timer.C:
				}
				// Keep idle detection on a minute cadence at most. If all
				// remaining victims are recent, wake when the oldest ages out.
				next := s.reapHlsSessions()
				delay := time.Minute
				if !next.IsZero() {
					delay = min(delay, time.Until(next))
				}
				timer.Reset(delay)
			}
		})
	})
}

// CloseHLS stops the reaper, legacy pipes and running sessions. Completed
// sessions stay on disk as cache for the next process. Wired into
// Server.Stop.
func (s *StreamingService) CloseHLS() {
	s.hlsMu.Lock()
	select {
	case <-s.hlsStop:
	default:
		close(s.hlsStop)
		s.stopPipes()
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
