package service

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Use a TCP connection so net/http exercises its actual ReaderFrom path.
// The same file, requests and status/length checks run against both revisions.
func BenchmarkDirectStreamHTTP(b *testing.B) {
	const size = 8 << 20
	path := filepath.Join(b.TempDir(), "range-fixture.mp4")
	if err := os.WriteFile(path, bytes.Repeat([]byte("12345678"), size/8), 0600); err != nil {
		b.Fatal(err)
	}
	s := NewStreamingService("", nil, 1)
	defer s.CloseHLS()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := s.ServeFile(w, r, path); err != nil {
			b.Error(err)
		}
	}))
	defer server.Close()
	client := server.Client()
	for _, tc := range []struct {
		name, span string
		size       int64
	}{
		{"Probe", "bytes=0-0", 1},
		{"Seek4K", "bytes=3145728-3149823", 4 << 10},
		{"Seek64K", "bytes=3145728-3211263", 64 << 10},
		{"Prefix144K", "bytes=0-147455", 144 << 10},
		{"Long8M", "bytes=0-", size},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(tc.size)
			b.ReportAllocs()
			for b.Loop() {
				req, err := http.NewRequest(http.MethodGet, server.URL, nil)
				if err != nil {
					b.Fatal(err)
				}
				req.Header.Set("Range", tc.span)
				resp, err := client.Do(req)
				if err != nil {
					b.Fatal(err)
				}
				n, err := io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if err != nil || resp.StatusCode != http.StatusPartialContent || n != tc.size {
					b.Fatalf("status %d, copied %d, err=%v", resp.StatusCode, n, err)
				}
			}
		})
	}
}
