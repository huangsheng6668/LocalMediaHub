package service

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type rangeSink struct {
	*httptest.ResponseRecorder
	writes []int
	fail   bool
}

func (s *rangeSink) Write(p []byte) (int, error) {
	s.writes = append(s.writes, len(p))
	if s.fail {
		return 0, io.ErrClosedPipe
	}
	return s.ResponseRecorder.Write(p)
}

// Exercise desktop Windows batch sizes even on other platforms.
// Check the file cursor, not just the body, for unrequested read-ahead.
func TestWindowsStreamWriterBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.mp4")
	require.NoError(t, os.WriteFile(path, make([]byte, 2<<20), 0600))
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	for _, tc := range []struct {
		span   string
		writes []int
		fail   bool
	}{
		{"bytes=100-100", []int{1}, false},
		{"bytes=100-147555", []int{144 << 10}, false},
		{"bytes=100-524388", []int{256 << 10, 256 << 10, 1}, false},
		{"bytes=100-", []int{256 << 10}, true},
	} {
		t.Run(tc.span, func(t *testing.T) {
			sink := &rangeSink{ResponseRecorder: httptest.NewRecorder(), fail: tc.fail}
			req := httptest.NewRequest(http.MethodGet, "/stream", nil)
			req.Header.Set("Range", tc.span)
			http.ServeContent(directStreamWriter{sink, newStreamBuffers(true)}, req, "large.mp4", time.Time{}, f)
			require.Equal(t, http.StatusPartialContent, sink.Code)
			require.Equal(t, tc.writes, sink.writes)
			offset, err := f.Seek(0, io.SeekCurrent)
			require.NoError(t, err)
			want := 100
			for _, n := range tc.writes {
				want += n
			}
			require.EqualValues(t, want, offset)
		})
	}
}

func TestServeFileConditionalRanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp4")
	require.NoError(t, os.WriteFile(path, []byte("0123456789"), 0600))
	info, err := os.Stat(path)
	require.NoError(t, err)
	s := NewStreamingService("", nil, 1)
	defer s.CloseHLS()
	for _, tc := range []struct {
		method, condition string
		age               time.Duration
		status            int
		body              string
	}{
		{http.MethodHead, "", 0, 206, ""},
		{http.MethodGet, "If-Range", 0, 206, "345"},
		{http.MethodGet, "If-Range", time.Hour, 200, "0123456789"},
		{http.MethodGet, "If-Unmodified-Since", 0, 206, "345"},
		{http.MethodGet, "If-Unmodified-Since", time.Hour, 412, ""},
	} {
		req := httptest.NewRequest(tc.method, "/stream", nil)
		req.Header.Set("Range", "bytes=3-5")
		if tc.condition != "" {
			req.Header.Set(tc.condition, info.ModTime().UTC().Add(-tc.age).Format(http.TimeFormat))
		}
		rec := httptest.NewRecorder()
		require.NoError(t, s.ServeFile(rec, req, path))
		require.Equal(t, tc.status, rec.Code)
		require.Equal(t, tc.body, rec.Body.String())
		if rec.Code == 206 {
			require.Equal(t, "bytes 3-5/10", rec.Header().Get("Content-Range"))
			require.Equal(t, "3", rec.Header().Get("Content-Length"))
		}
	}
}

func TestServeFileMultipartDisconnect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp4")
	data := bytes.Repeat([]byte("0123456789"), 100000)
	require.NoError(t, os.WriteFile(path, data, 0600))
	s := NewStreamingService("", nil, 1)
	defer s.CloseHLS()
	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	req.Header.Set("Range", "bytes=123-76543,999995-")
	for range 10 {
		sink := &rangeSink{ResponseRecorder: httptest.NewRecorder(), fail: true}
		require.NoError(t, s.ServeFile(sink, req, path))
		require.Equal(t, http.StatusPartialContent, sink.Code)
		require.Len(t, sink.writes, 1)
	}
	rec := httptest.NewRecorder()
	require.NoError(t, s.ServeFile(rec, req, path))
	require.Equal(t, http.StatusPartialContent, rec.Code)
	typ, params, err := mime.ParseMediaType(rec.Header().Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/byteranges", typ)
	parts := multipart.NewReader(rec.Body, params["boundary"])
	for _, want := range [][]byte{data[123:76544], data[999995:]} {
		part, err := parts.NextPart()
		require.NoError(t, err)
		got, err := io.ReadAll(part)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	_, err = parts.NextPart()
	require.ErrorIs(t, err, io.EOF)
}
