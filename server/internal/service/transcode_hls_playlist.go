package service

import (
	"bytes"
	"net/url"
	"os"
	"strconv"
)

// ClientPlaylist rewrites bare segment names to the same origin-relative URLs
// for hls.js, native HLS and ExoPlayer. Read the EVENT file on every refresh:
// ffmpeg atomically replaces it as new segments arrive.
func (s *hlsSession) ClientPlaylist(sourcePath string, startSec int64) ([]byte, error) {
	data, err := os.ReadFile(s.playlist)
	if err != nil {
		return nil, err
	}
	prefix := "/api/v1/media/hls/segment?path=" + url.QueryEscape(sourcePath) + "&name="
	suffix := ""
	if startSec > 0 {
		suffix = "&start=" + strconv.FormatInt(startSec, 10)
	}
	// The path and anchor are identical for every segment. Count EXTINF
	// records to size a single output buffer even for long live playlists.
	n := bytes.Count(data, []byte("#EXTINF:"))
	body := make([]byte, 0, len(data)+n*(len(prefix)+len(suffix)))
	for len(data) != 0 {
		line, rest, newline := bytes.Cut(data, []byte{'\n'})
		name := bytes.TrimSpace(line)
		if len(name) == len("seg00000.ts") && hlsSegmentNameRe.Match(name) {
			// The strict name whitelist contains only URL-safe characters.
			body = append(body, prefix...)
			body = append(body, name...)
			body = append(body, suffix...)
		} else {
			body = append(body, line...)
		}
		if newline {
			body = append(body, '\n')
		}
		data = rest
	}
	return body, nil
}
