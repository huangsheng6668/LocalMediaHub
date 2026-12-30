package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// Only the successful ffmpeg waiter publishes this record. A crashed encoder,
// another app's files, and earlier servers' unmarked sessions are not ours to
// restore or evict.
const hlsCompleteFile = "complete.sha256"
const hlsCacheMagic = "LocalMediaHub HLS v1\n"

var errIncompleteHls = errors.New("incomplete HLS output")
var hlsKeyPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

func regularHlsFile(path string) (int64, bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 {
		return 0, false
	}
	return fi.Size(), true
}

// fingerprint checks the final playlist and the size of every named segment.
// This catches missing and truncated files without rereading GiBs of video.
// The digest detects stale artifacts, not tampering with the local cache.
func (s *hlsSession) fingerprint(stop <-chan struct{}) ([]byte, int64, int, error) {
	total, ok := regularHlsFile(s.playlist)
	if !ok || total > 8<<20 {
		return nil, 0, 0, errIncompleteHls
	}
	body, err := os.ReadFile(s.playlist)
	if err != nil {
		return nil, 0, 0, err
	}
	if !bytes.HasPrefix(body, []byte("#EXTM3U")) || !bytes.HasSuffix(bytes.TrimSpace(body), []byte("#EXT-X-ENDLIST")) {
		return nil, 0, 0, errIncompleteHls
	}
	sum := sha256.New()
	sum.Write([]byte(s.key))
	sum.Write(body)
	var count int
	var encoded [8]byte
	for raw := range bytes.SplitSeq(body, []byte{'\n'}) {
		select {
		case <-stop:
			return nil, 0, 0, ErrTranscodeSlotUnavailable
		default:
		}
		line := bytes.TrimSpace(raw)
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		path, ok := s.SegmentPath(string(line))
		if !ok {
			return nil, 0, 0, errIncompleteHls
		}
		idx, _ := strconv.Atoi(string(line[3:8]))
		size, ok := regularHlsFile(path)
		if !ok || idx != count {
			return nil, 0, 0, errIncompleteHls
		}
		binary.LittleEndian.PutUint64(encoded[:], uint64(size))
		sum.Write(encoded[:])
		total += size
		count++
	}
	if count == 0 {
		return nil, 0, 0, errIncompleteHls
	}
	return sum.Sum([]byte(hlsCacheMagic)), total, count, nil
}

func newHlsSession(root, key string) *hlsSession {
	dir := filepath.Join(root, key)
	return &hlsSession{
		key: key, dir: dir, playlist: filepath.Join(dir, hlsPlaylistName),
		done: make(chan struct{}), ready: make(chan struct{}),
	}
}

// restore only mutates an unpublished candidate, never a live session.
func (s *hlsSession) restore(stop <-chan struct{}) bool {
	fi, err := os.Lstat(s.dir)
	if err != nil || !fi.IsDir() || IsLinkEntry(fi.Mode()) {
		return false
	}
	path := filepath.Join(s.dir, hlsCompleteFile)
	record, err := os.Lstat(path)
	if err != nil || !record.Mode().IsRegular() || record.Size() != int64(len(hlsCacheMagic)+sha256.Size) {
		return false
	}
	saved, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(saved, []byte(hlsCacheMagic)) {
		return false
	}
	digest, size, count, err := s.fingerprint(stop)
	if err != nil || !bytes.Equal(digest, saved) {
		return false
	}
	// Every expected file passed Lstat above. Matching the exact number
	// of directory entries rules out additional files or subdirectories.
	entries, err := os.ReadDir(s.dir)
	if err != nil || len(entries) != count+2 {
		return false
	}
	s.size = size + record.Size()
	s.lastAccess = record.ModTime()
	return true
}

func hlsArtifactName(name string) bool {
	return name == hlsPlaylistName || name == hlsCompleteFile || validHlsSegmentName(name)
}

// Never recursively delete a cache path. A failed encoder can leave an
// index.m3u8.tmp. Completed entries must pass restore again before eviction.
func (s *hlsSession) removeArtifacts(completed bool, stop <-chan struct{}) error {
	fi, err := os.Lstat(s.dir)
	if err != nil || !fi.IsDir() || IsLinkEntry(fi.Mode()) {
		return errIncompleteHls
	}
	if completed && !newHlsSession(filepath.Dir(s.dir), s.key).restore(stop) {
		return errIncompleteHls
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || (!hlsArtifactName(entry.Name()) && (completed || entry.Name() != hlsPlaylistName+".tmp")) {
			return errIncompleteHls
		}
	}
	for _, entry := range entries {
		if err := os.Remove(filepath.Join(s.dir, entry.Name())); err != nil {
			return err
		}
	}
	return os.Remove(s.dir)
}

// indexHlsCache runs once in the reaper, off the first-playlist path. A
// request can concurrently restore the same key, and always takes precedence.
// Use marker mtime as the restart-time recency estimate (no per-hit writes).
func (s *StreamingService) indexHlsCache() {
	info, err := os.Lstat(s.hlsDir)
	if err != nil || !info.IsDir() || IsLinkEntry(info.Mode()) {
		return
	}
	entries, err := os.ReadDir(s.hlsDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		select {
		case <-s.hlsStop:
			return
		default:
		}
		key := entry.Name()
		if !entry.IsDir() || !hlsKeyPattern.MatchString(key) {
			continue
		}
		s.hlsMu.Lock()
		existing := s.hlsSessions[key]
		s.hlsMu.Unlock()
		if existing != nil {
			continue
		}
		candidate := newHlsSession(s.hlsDir, key)
		if !candidate.restore(s.hlsStop) {
			continue
		}
		close(candidate.done)
		close(candidate.ready)
		s.hlsMu.Lock()
		select {
		case <-s.hlsStop:
			s.hlsMu.Unlock()
			return
		default:
			if s.hlsSessions[key] == nil {
				s.hlsSessions[key] = candidate
			}
		}
		s.hlsMu.Unlock()
	}
}

// Allow a player two nominal 4-second HLS intervals to fetch another
// segment. This is a soft disk budget: a newly finished video must not
// disappear between its initial playlist and the first segment request.
const hlsPlaybackGrace = 8 * time.Second

// Sort a snapshot off-lock. Reserve only a victim's key during removal;
// unrelated playlists, status calls and CloseHLS never queue behind disk I/O.
func (s *StreamingService) reapHlsSessions() time.Time {
	type victim struct {
		sess *hlsSession
		last time.Time
	}
	var completed []victim
	var total int64
	now := time.Now()
	s.hlsMu.Lock()
	for _, sess := range s.hlsSessions {
		if sess.Running() {
			if now.Sub(sess.LastAccess()) > hlsIdleTimeout && sess.cancel != nil {
				sess.cancel()
			}
			continue
		}
		if sess.Err() != nil || sess.evicting != nil {
			continue
		}
		completed = append(completed, victim{sess, sess.LastAccess()})
		total += sess.size
	}
	cap := s.hlsDiskCap
	s.hlsMu.Unlock()
	if total <= cap {
		return time.Time{}
	}
	sort.Slice(completed, func(i, j int) bool { return completed[i].last.Before(completed[j].last) })
	for _, item := range completed {
		select {
		case <-s.hlsStop:
			return time.Time{}
		default:
		}
		eligible := item.last.Add(hlsPlaybackGrace)
		if eligible.After(now) {
			return eligible
		}
		sess := item.sess
		s.hlsMu.Lock()
		if s.hlsSessions[sess.key] != sess || sess.evicting != nil || !sess.LastAccess().Equal(item.last) {
			s.hlsMu.Unlock()
			continue
		}
		sess.evicting = make(chan struct{})
		s.hlsMu.Unlock()
		err := sess.removeArtifacts(true, s.hlsStop)
		s.hlsMu.Lock()
		delete(s.hlsSessions, sess.key)
		s.hlsEvictions++
		close(sess.evicting)
		s.hlsMu.Unlock()
		if err == nil {
			total -= sess.size
		}
		if total <= cap {
			return time.Time{}
		}
	}
	return time.Time{}
}
