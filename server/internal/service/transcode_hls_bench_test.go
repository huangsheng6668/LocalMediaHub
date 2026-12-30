package service

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Include reading the live EVENT file and rewriting URLs. At four seconds per
// segment the larger fixture is a two-hour video. Do not time just a cache hit.
func BenchmarkHlsClientPlaylist(b *testing.B) {
	for _, segments := range []int{12, 1800} {
		b.Run(fmt.Sprintf("segments=%d", segments), func(b *testing.B) {
			var event strings.Builder
			event.WriteString("#EXTM3U\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-TARGETDURATION:4\n")
			for i := range segments {
				fmt.Fprintf(&event, "#EXTINF:4.000000,\nseg%05d.ts\n", i)
			}
			sess := &hlsSession{playlist: filepath.Join(b.TempDir(), hlsPlaylistName), running: true}
			require.NoError(b, os.WriteFile(sess.playlist, []byte(event.String()), 0600))
			const path = "/media/电影与视频/Season 1/Clouds & Rain (2026) [1080p].mkv"
			b.ReportAllocs()
			for b.Loop() {
				if _, err := sess.ClientPlaylist(path, 600); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Use -benchtime=1x -count=5. Includes the real software encoder, without
// hardware probing or network latency. Eight simultaneous clients immediately
// read the advertised playlist. Count usable replies, not just session hits.
func BenchmarkHlsStartup(b *testing.B) {
	if _, err := exec.LookPath(ffmpegBin); err != nil {
		b.Skip("requires ffmpeg with libx264")
	}
	src := filepath.Join(b.TempDir(), "video.mp4")
	gen := exec.Command(ffmpegBin, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=duration=16:size=640x360:rate=30",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=16",
		"-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-shortest", src)
	out, err := gen.CombinedOutput()
	require.NoError(b, err, "%s", out)
	fi, err := os.Stat(src)
	require.NoError(b, err)
	var cold, seek, restart time.Duration
	var coldOK, seekOK, restarted int
	for b.Loop() {
		s := NewStreamingService("", nil, 1)
		s.hlsDir = b.TempDir()
		coldStart := time.Now()
		_, n := hlsBurst(b, s, src, fi.ModTime(), 0)
		cold += time.Since(coldStart)
		coldOK += n
		seekStart := time.Now()
		sess, n := hlsBurst(b, s, src, fi.ModTime(), 8)
		seek += time.Since(seekStart)
		seekOK += n
		<-sess.done
		require.NoError(b, sess.Err())
		s.CloseHLS()
		checkHlsOutput(b, sess)

		// Simulate restarting the server with the same cache directory.
		next := NewStreamingService("", nil, 1)
		next.hlsDir = s.hlsDir
		start := time.Now()
		reopened, err := next.GetOrCreateHlsSession(src, fi.ModTime(), 8)
		require.NoError(b, err)
		if reopened.Running() {
			restarted++
		}
		<-reopened.done
		restart += time.Since(start)
		require.NoError(b, reopened.Err())
		next.CloseHLS()
		checkHlsOutput(b, reopened)
	}
	b.ReportMetric(float64(cold)/float64(b.N)/1e6, "cold-ms")
	b.ReportMetric(float64(coldOK)/float64(b.N), "cold-ok/8")
	b.ReportMetric(float64(seek)/float64(b.N)/1e6, "seek-ms")
	b.ReportMetric(float64(seekOK)/float64(b.N), "seek-ok/8")
	b.ReportMetric(float64(restart)/float64(b.N)/1e6, "reopen-complete-ms")
	b.ReportMetric(float64(restarted)/float64(b.N), "reopen-running/op")
}

func hlsBurst(b *testing.B, s *StreamingService, src string, mt time.Time, anchor int64) (*hlsSession, int) {
	type result struct {
		session *hlsSession
		err     error
	}
	start := make(chan struct{})
	results := make(chan result, 8)
	for range cap(results) {
		go func() {
			<-start
			session, err := s.GetOrCreateHlsSession(src, mt, anchor)
			if err == nil {
				var body []byte
				body, err = session.ClientPlaylist(src, anchor)
				if err == nil && !bytes.Contains(body, []byte("&name=seg00000.ts")) {
					err = fmt.Errorf("incomplete playlist")
				}
			}
			results <- result{session, err}
		}()
	}
	close(start)
	var session *hlsSession
	valid := 0
	for range cap(results) {
		r := <-results
		if r.err == nil {
			if session != nil {
				require.Same(b, session, r.session)
			}
			session = r.session
			valid++
		} else if !os.IsNotExist(r.err) {
			b.Fatal(r.err)
		}
	}
	require.NotNil(b, session)
	return session, valid
}

func checkHlsOutput(b *testing.B, sess *hlsSession) {
	body, err := os.ReadFile(sess.playlist)
	require.NoError(b, err)
	require.Contains(b, string(body), "#EXT-X-ENDLIST")
	require.Equal(b, 2, bytes.Count(body, []byte("#EXTINF:")))
	for _, name := range []string{"seg00000.ts", "seg00001.ts"} {
		fi, err := os.Stat(filepath.Join(sess.dir, name))
		require.NoError(b, err)
		require.Positive(b, fi.Size())
	}
}
