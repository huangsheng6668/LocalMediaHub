package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/localmediahub/server/internal/config"
	"github.com/localmediahub/server/internal/service"
	"github.com/stretchr/testify/require"
)

func TestHlsSegmentMissDoesNotLaunchTranscode(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	path := filepath.Join(root, "movie.mp4")
	require.NoError(t, os.WriteFile(path, []byte("fixture"), 0600))
	cfg := &config.Config{Scan: config.ScanConfig{Roots: []string{root}, VideoExtensions: []string{".mp4"}}}
	streaming := service.NewStreamingService("", nil, 1)
	defer streaming.CloseHLS()
	h := New(cfg, nil, nil, streaming, nil, nil, nil, nil)
	e := echo.New()
	for _, tc := range []struct {
		name string
		code int
	}{
		{"../seg00000.ts", http.StatusBadRequest},
		{"seg00000.ts", http.StatusNotFound},
	} {
		u := "/api/v1/media/hls/segment?start=8&path=" + url.QueryEscape(path) + "&name=" + url.QueryEscape(tc.name)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, u, nil)
		require.NoError(t, h.MediaHlsSegment(e.NewContext(req, rec)))
		require.Equal(t, tc.code, rec.Code, rec.Body.String())
		require.NoDirExists(t, service.DefaultHlsCacheDir)
		require.Zero(t, streaming.TranscodeStatus().Hls.Total)
	}
}

// A native player can keep a playlist across a server restart. Follow the
// actual generated URL without requesting a new playlist, including a Range.
func TestHlsNativeSegmentRangeAfterRestart(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	t.Chdir(t.TempDir())
	root := t.TempDir()
	path := filepath.Join(root, "movie & cloud.mp4")
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=duration=3:size=160x90:rate=10",
		"-c:v", "libx264", "-preset", "ultrafast", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot generate test video: %v %s", err, out)
	}

	e := echo.New()
	cfg := &config.Config{Scan: config.ScanConfig{Roots: []string{root}, VideoExtensions: []string{".mp4"}}}
	streaming := service.NewStreamingService("", nil, 1)
	defer streaming.CloseHLS()
	h := New(cfg, nil, nil, streaming, nil, nil, nil, nil)
	u := "/api/v1/media/hls/playlist?start=1&path=" + url.QueryEscape(path)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, u, nil)
	require.NoError(t, h.MediaHlsPlaylist(e.NewContext(req, rec)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Header().Get("Content-Type"), "application/vnd.apple.mpegurl")
	var segment string
	for line := range strings.SplitSeq(rec.Body.String(), "\n") {
		if strings.HasPrefix(line, "/api/v1/media/hls/segment?") {
			segment = line
			break
		}
	}
	require.Contains(t, segment, "&name=seg00000.ts&start=1")
	require.Eventually(t, func() bool {
		running, total := streaming.HlsStatus()
		return running == 0 && total == 1
	}, 5*time.Second, time.Millisecond)
	streaming.CloseHLS()

	next := service.NewStreamingService("", nil, 1)
	defer next.CloseHLS()
	h = New(cfg, nil, nil, next, nil, nil, nil, nil)
	req = httptest.NewRequest(http.MethodGet, segment, nil)
	req.Header.Set("Range", "bytes=0-187")
	rec = httptest.NewRecorder()
	require.NoError(t, h.MediaHlsSegment(e.NewContext(req, rec)))
	require.Equal(t, http.StatusPartialContent, rec.Code)
	require.Len(t, rec.Body.Bytes(), 188)
	require.Equal(t, byte(0x47), rec.Body.Bytes()[0], "MPEG-TS sync byte")
	require.Zero(t, next.TranscodeStatus().Active)
}
