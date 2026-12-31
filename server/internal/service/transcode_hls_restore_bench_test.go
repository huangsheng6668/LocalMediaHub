package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// From server/: go test ./internal/service -run '^$' -bench '^BenchmarkHlsColdRestore$' -benchmem -benchtime=10x -count=5
// Each operation starts with an empty service registry and the same on-disk
// two-hour playlist. The OS page cache is warm. Only segment sizes matter.
func BenchmarkHlsColdRestore(b *testing.B) {
	const segments = 1800
	root := b.TempDir()
	source := filepath.Join(b.TempDir(), "movie.mp4")
	mt := time.Unix(1700000000, 0)
	key := hlsSessionKey(source, mt, fallbackEncoderName, 0)
	cached := newHlsSession(root, key)
	require.NoError(b, os.Mkdir(cached.dir, 0700))
	var event strings.Builder
	event.WriteString("#EXTM3U\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-TARGETDURATION:4\n")
	for i := range segments {
		name := fmt.Sprintf("seg%05d.ts", i)
		fmt.Fprintf(&event, "#EXTINF:4.000000,\n%s\n", name)
		require.NoError(b, os.WriteFile(filepath.Join(cached.dir, name), []byte{1}, 0600))
	}
	event.WriteString("#EXT-X-ENDLIST\n")
	require.NoError(b, os.WriteFile(cached.playlist, []byte(event.String()), 0600))
	digest, _, count, err := cached.fingerprint(nil)
	require.NoError(b, err)
	require.Equal(b, segments, count)
	require.NoError(b, os.WriteFile(filepath.Join(cached.dir, hlsCompleteFile), digest, 0600))

	for _, clients := range []int{1, 8} {
		b.Run(fmt.Sprintf("clients=%d", clients), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				s := NewStreamingService("", nil, 1)
				s.hlsDir = root
				start := make(chan struct{})
				errs := make([]error, clients)
				var wg sync.WaitGroup
				for i := range clients {
					wg.Go(func() {
						<-start
						if i%2 == 0 {
							var session *hlsSession
							session, errs[i] = s.GetOrCreateHlsSession(source, mt, 0)
							if errs[i] == nil && (session.playlist != cached.playlist || session.Running()) {
								errs[i] = fmt.Errorf("unexpected transcode or playlist")
							}
						} else {
							_, errs[i] = s.HlsSegmentPath(b.Context(), source, mt, 0, "seg01799.ts")
						}
					})
				}
				close(start)
				wg.Wait()
				s.CloseHLS()
				for _, err := range errs {
					if err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
