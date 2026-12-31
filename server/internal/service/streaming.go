package service

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Only used by the FFmpeg pipe, independent of direct HTTP ranges.
const largeStreamBuffer = 128 << 10

// Apply buffering *after* ServeContent bounds the response. Keep net/http's
// usual 32 KiB copy size on Unix. Desktop Windows benefits from fewer
// ReadFile calls on long transfers. Only the byte slice is pooled.
func newStreamBuffers(windows bool) *sync.Pool {
	size := 32 << 10
	if windows {
		size = 256 << 10
	}
	return &sync.Pool{New: func() any {
		buf := make([]byte, size)
		return &buf
	}}
}

var streamBuffers = newStreamBuffers(runtime.GOOS == "windows")

type directStreamWriter struct {
	http.ResponseWriter
	buffers *sync.Pool
}

func (w directStreamWriter) ReadFrom(src io.Reader) (int64, error) {
	limited, ok := src.(*io.LimitedReader)
	if !ok || limited.N <= 32<<10 {
		return io.Copy(w.ResponseWriter, src)
	}
	if _, ok := limited.R.(*os.File); !ok {
		// Multipart responses are already streamed through a pipe.
		return io.Copy(w.ResponseWriter, src)
	}
	buf := w.buffers.Get().(*[]byte)
	defer w.buffers.Put(buf)
	// Hide the underlying ReadFrom so CopyBuffer actually uses our buffer.
	return io.CopyBuffer(struct{ io.Writer }{w.ResponseWriter}, limited, *buf)
}

type StreamingService struct {
	ffmpegPath string
	// prober resolves the transcode video encoder (two-level hardware probe,
	// libx264 fallback). Empty preference → resolve() → libx264 directly,
	// no subprocess.
	prober *encoderProber
	// transcodeSem caps concurrent transcode sessions (spec 3.3); nil = no cap.
	transcodeSem chan struct{}
	// A reservation covers running and queued work. HLS joins do not
	// reserve again, and a saturated queue cannot grow the session map.
	transcodeReservations chan struct{}
	pipeLifetime          context.Context
	stopPipes             context.CancelFunc
	// activeSessions counts sessions between acquire and release, exposed
	// via TranscodeStatus for the admin endpoint.
	activeSessions atomic.Int64

	// ---- HLS transcode sessions (spec 2026-09-03-hls-transcode) ----
	hlsDir        string
	hlsMu         sync.Mutex
	hlsWorkers    sync.WaitGroup
	hlsSessions   map[string]*hlsSession
	hlsReaperOnce sync.Once
	hlsCompleted  chan struct{}
	hlsRestores   map[string]*hlsRestore // protected by hlsMu, only while checking disk
	hlsStop       chan struct{}
	hlsDiskCap    int64
}

// NewStreamingService wires the transcode path. encoderPreference comes
// from transcode.encoder_preference (config normalizes the default chain).
// maxSessions > 0 caps concurrent transcode sessions; anything else means
// unlimited (config layer normalizes absent/0 to the default cap, so the
// only way to reach unlimited here is an explicit negative value).
func NewStreamingService(ffmpegPath string, encoderPreference []string, maxSessions int) *StreamingService {
	// 自定义 ffmpeg 目录前插 PATH：exec 调用点统一使用字面量二进制名
	activateToolDir(ffmpegPath)
	var sem, reservations chan struct{}
	if maxSessions > 0 {
		sem = make(chan struct{}, maxSessions)
		reservations = make(chan struct{}, min(maxSessions, math.MaxInt-transcodeQueueLimit)+transcodeQueueLimit)
	}
	pipeLifetime, stopPipes := context.WithCancel(context.Background())
	return &StreamingService{
		pipeLifetime:          pipeLifetime,
		stopPipes:             stopPipes,
		ffmpegPath:            ffmpegPath,
		prober:                newEncoderProber(encoderPreference),
		transcodeSem:          sem,
		transcodeReservations: reservations,
		hlsDir:                DefaultHlsCacheDir,
		hlsSessions:           make(map[string]*hlsSession),
		hlsStop:               make(chan struct{}),
		hlsCompleted:          make(chan struct{}, 1),
		hlsDiskCap:            DefaultHlsDiskCapBytes,
	}
}

// Leave room for a small burst of independent players without retaining
// unbounded requests during a Wi-Fi outage. Explicit unlimited mode bypasses
// both limits. Both HLS and the legacy pipe use the same waiting budget.
const transcodeQueueLimit = 8
const transcodeSlotWait = 30 * time.Second

func (s *StreamingService) reserveTranscode() bool {
	if s.transcodeReservations == nil {
		return true
	}
	select {
	case s.transcodeReservations <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *StreamingService) acquireTranscodeSlot(ctx context.Context) (func(), bool) {
	if ctx.Err() != nil || !s.reserveTranscode() {
		return nil, false
	}
	return s.acquireReservedSlot(ctx)
}

// acquireReservedSlot consumes one reservation. Release it either on failed
// admission or together with the encoder slot when the process exits.
func (s *StreamingService) acquireReservedSlot(ctx context.Context) (func(), bool) {
	if s.transcodeSem != nil {
		select {
		case s.transcodeSem <- struct{}{}:
		case <-ctx.Done():
			<-s.transcodeReservations
			return nil, false
		}
	}
	release := func() {
		if s.transcodeSem != nil {
			<-s.transcodeSem
			<-s.transcodeReservations
		}
	}
	if ctx.Err() != nil {
		release()
		return nil, false
	}
	s.activeSessions.Add(1)
	return func() {
		s.activeSessions.Add(-1)
		release()
	}, true
}

// TranscodeStatus is the admin-facing snapshot of the transcode path.
type TranscodeStatus struct {
	Active      int                  `json:"active"`
	MaxSessions int                  `json:"max_sessions"` // -1 = unlimited
	Probe       transcodeProbeStatus `json:"probe"`
	Hls         HlsStatusInfo        `json:"hls"`
}

// HlsStatusInfo reports HLS session counts (spec 2026-09-03-hls-transcode).
type HlsStatusInfo struct {
	Running int `json:"running"`
	Total   int `json:"total"`
}

func (s *StreamingService) TranscodeStatus() TranscodeStatus {
	maxSessions := -1
	if s.transcodeSem != nil {
		maxSessions = cap(s.transcodeSem)
	}
	running, total := s.HlsStatus()
	return TranscodeStatus{
		Active:      int(s.activeSessions.Load()),
		MaxSessions: maxSessions,
		Probe:       s.prober.status(),
		Hls:         HlsStatusInfo{Running: running, Total: total},
	}
}

// contentTypeFromExt returns a MIME type based on file extension.
func contentTypeFromExt(filePath string) string {
	ext := strings.ToLower(filepath.Ext(filePath))
	switch ext {
	case ".mp4":
		return "video/mp4"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	case ".mov":
		return "video/quicktime"
	case ".wmv":
		return "video/x-ms-wmv"
	case ".flv":
		return "video/x-flv"
	case ".webm":
		return "video/webm"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	default:
		return "application/octet-stream"
	}
}

// ServeFile delegates direct playback to net/http for Range, HEAD and
// conditional requests.
// A multipart producer may still be unwinding after a client disconnects,
// so never pool a mutable reader that could be rebound to another request.
func (s *StreamingService) ServeFile(w http.ResponseWriter, r *http.Request, filePath string) error {
	if r.URL.Query().Get("transcode") == "true" {
		return s.serveTranscoded(w, r, filePath)
	}

	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return os.ErrNotExist
	}

	contentType := contentTypeFromExt(filePath)
	w.Header().Set("Content-Type", contentType)

	http.ServeContent(directStreamWriter{w, streamBuffers}, r, fi.Name(), fi.ModTime(), f)
	return nil
}

// Register before starting a legacy encoder or waiting for capacity. Closing
// the service cancels both phases and waits for cmd.Wait, even if HTTP drain
// timed out. Serialize Add with CloseHLS just like HLS worker registration.
func (s *StreamingService) trackPipe(parent context.Context) (context.Context, func(), bool) {
	s.hlsMu.Lock()
	defer s.hlsMu.Unlock()
	if s.pipeLifetime.Err() != nil || parent.Err() != nil {
		return nil, nil, false
	}
	s.hlsWorkers.Add(1)
	ctx, cancel := context.WithCancel(parent)
	unregister := context.AfterFunc(s.pipeLifetime, cancel)
	return ctx, func() {
		unregister()
		cancel()
		s.hlsWorkers.Done()
	}, true
}

// serveTranscoded pipes ffmpeg stdout to the response writer.
func (s *StreamingService) serveTranscoded(w http.ResponseWriter, r *http.Request, filePath string) error {
	// 进入子进程 argv 前净化工具路径与媒体路径（CWE-78 边界）
	filePath, ferr := sanitizeMediaArg(filePath)
	if ferr != nil {
		return ferr
	}

	if _, err := exec.LookPath(ffmpegBin); err != nil {
		return fmt.Errorf("ffmpeg not found, cannot transcode")
	}

	startSecStr := r.URL.Query().Get("start")
	var startSec float64 = 0
	if startSecStr != "" {
		parsed, parseErr := strconv.ParseFloat(startSecStr, 64)
		if parseErr != nil || math.IsNaN(parsed) || parsed < 0 || parsed > 86400 {
			return fmt.Errorf("invalid start parameter")
		}
		startSec = parsed
	}

	ctx, finish, open := s.trackPipe(r.Context())
	if !open {
		return ErrTranscodeSlotUnavailable
	}
	defer finish()

	// Frozen wire contract (spec 3.2): the client vcodec value is an
	// allowlist lookup key only — never interpolated into argv.
	enc := resolveVCodecParam(r.URL.Query().Get("vcodec"), s.prober.isUsable, s.prober.resolve())
	args := buildTranscodeArgs(filePath, startSec, enc)

	wait, cancelWait := context.WithTimeout(ctx, transcodeSlotWait)
	release, acquired := s.acquireTranscodeSlot(wait)
	cancelWait()
	if !acquired {
		if ctx.Err() != nil {
			return nil
		}
		return ErrTranscodeSlotUnavailable
	}
	defer release()

	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Transfer-Encoding", "chunked")
	w.Header().Set("Accept-Ranges", "none")

	slog.Info("transcode session started", "encoder", enc.Name, "file", filepath.Base(filePath), "startSec", startSec)
	started := time.Now()
	var written int64

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	// Windows ffmpeg subprocess may not respond to CTRL_BREAK_EVENT that
	// Go's default CommandContext sends. Force kill on context cancellation.
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return os.ErrProcessDone
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	// killOnce guarantees cmd.Process.Kill() is called at most once and only
	// when cmd.Process is non-nil, eliminating the double-kill risk between
	// cmd.Cancel (fired by CommandContext) and the write-fail branch in the
	// main loop below.
	var killOnce sync.Once
	killCmd := func() {
		killOnce.Do(func() {
			if cmd.Process != nil {
				cmd.Process.Kill()
			}
		})
	}

	// Use a large buffer + explicit flush for transcoded streams too.
	bufReader := bufio.NewReaderSize(stdout, largeStreamBuffer)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, largeStreamBuffer)

	for {
		n, readErr := bufReader.Read(buf)
		if n > 0 {
			written += int64(n)
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				killCmd()
				_ = cmd.Wait()
				slog.Info("transcode session ended", "encoder", enc.Name, "bytes", written, "elapsed", time.Since(started).Round(time.Millisecond).String(), "reason", "client disconnect")
				return nil
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			break
		}
	}

	waitErr := cmd.Wait()
	elapsed := time.Since(started).Round(time.Millisecond).String()
	if ctx.Err() != nil {
		slog.Info("transcode session ended", "encoder", enc.Name, "bytes", written, "elapsed", elapsed, "reason", "client disconnect")
		return nil
	}
	if waitErr != nil {
		slog.Warn("transcode session failed", "encoder", enc.Name, "bytes", written, "elapsed", elapsed, "error", waitErr)
		return waitErr
	}
	slog.Info("transcode session ended", "encoder", enc.Name, "bytes", written, "elapsed", elapsed, "reason", "eof")
	return nil
}
