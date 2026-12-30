package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxVideoJobs       = 4 // shared by duration probes and thumbnail frame extraction
	maxDurationEntries = 16_384
	maxDurationRetries = 256
	durationFailureTTL = 5 * time.Second
)

// Register work under the same lock as Shutdown. No Add can race with Wait
// after cancellation, including a late singleflight leader or a flush timer.
func (s *ThumbnailService) beginWork() bool {
	s.workMu.Lock()
	defer s.workMu.Unlock()
	if s.ctx.Err() != nil {
		return false
	}
	s.workWG.Add(1)
	return true
}

// A slot covers just one process, so a frame request never holds a slot
// while waiting for the duration probe it needs. Queue time is bounded too.
func (s *ThumbnailService) startVideoJob(timeout time.Duration) (context.Context, func(), error) {
	if !s.beginWork() {
		return nil, nil, context.Canceled
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	select {
	case s.videoSlots <- struct{}{}:
		if ctx.Err() == nil && s.ctx.Err() == nil {
			return ctx, func() {
				cancel()
				<-s.videoSlots
				s.workWG.Done()
			}, nil
		}
		<-s.videoSlots
	case <-ctx.Done():
	}
	cancel()
	s.workWG.Done()
	return nil, nil, ctx.Err()
}

func probeVideoDuration(ctx context.Context, sourcePath string) (float64, error) {
	sourcePath, err := sanitizeMediaArg(sourcePath)
	if err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		sourcePath)
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe error: %w", err)
	}
	duration, ok := parseFFprobeDuration(string(out))
	if !ok {
		return 0, errors.New("ffprobe returned no usable duration")
	}
	return duration, nil
}

func parseFFprobeDuration(out string) (float64, bool) {
	d, err := strconv.ParseFloat(strings.TrimSpace(out), 64)
	if err != nil || d <= 0 || math.IsNaN(d) || math.IsInf(d, 0) {
		return 0, false
	}
	return d, true
}

// VideoDuration is the thumbnail path. A missing duration still permits
// frame extraction with the default seek offset.
func (s *ThumbnailService) VideoDuration(sourcePath string) (float64, bool) {
	d, err := s.VideoDurationContext(s.ctx, sourcePath)
	return d, err == nil
}

// VideoDurationContext lets a disconnected HTTP client stop waiting without
// cancelling a shared probe needed by another player or thumbnail request.
func (s *ThumbnailService) VideoDurationContext(ctx context.Context, sourcePath string) (float64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	fi, err := os.Stat(sourcePath)
	if err != nil {
		return 0, err
	}
	key := sourcePath + "|" + fi.ModTime().Format(time.RFC3339Nano)
	if d, ok, err := s.lookupDuration(key); ok || err != nil {
		return d, err
	}
	result := s.sf.DoChan("dur:"+key, func() (any, error) {
		if d, ok, err := s.lookupDuration(key); ok || err != nil {
			return d, err
		}
		job, release, err := s.startVideoJob(10 * time.Second)
		if err != nil {
			return nil, err
		}
		defer release()
		d, err := s.probeDuration(job, sourcePath)
		if job.Err() != nil {
			return nil, job.Err()
		}
		s.durMu.Lock()
		defer s.durMu.Unlock()
		if err != nil {
			// Retain only a short retry deadline for this file version.
			s.durRetry.Add(key, time.Now().Add(durationFailureTTL))
			return nil, err
		}
		// A concurrent probe of a replacement may have already published.
		// Recheck only on a version change, outside the lock (possibly a
		// network drive), and never displace a result published during Stat.
		if prev := s.durVersions[sourcePath]; prev != "" && prev != key {
			s.durMu.Unlock()
			current, statErr := os.Stat(sourcePath)
			s.durMu.Lock()
			if statErr != nil || !current.ModTime().Equal(fi.ModTime()) || !os.SameFile(fi, current) ||
				s.durVersions[sourcePath] != prev {
				return d, nil
			}
		}
		s.putDuration(key, durationEntry{Duration: d, ModTime: fi.ModTime()})
		s.markDurDirty()
		return d, nil
	})
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return 0, r.Err
		}
		return r.Val.(float64), nil
	}
}

func (s *ThumbnailService) lookupDuration(key string) (float64, bool, error) {
	s.durMu.Lock()
	defer s.durMu.Unlock()
	if entry, ok := s.durCache.Get(key); ok {
		// Preserve changes in recency on shutdown without scheduling disk
		// writes for every cache hit.
		s.durDirty = true
		return entry.Duration, true, nil
	}
	if until, ok := s.durRetry.Peek(key); ok {
		if time.Now().Before(until) {
			return 0, false, errors.New("duration probe temporarily unavailable")
		}
		s.durRetry.Remove(key)
	}
	return 0, false, nil
}

// Keep the existing path|mtime JSON map. Order is an optional oldest-first
// rank so restart does not randomize eviction order. Legacy entries lack it.
type durationEntry struct {
	Duration float64   `json:"duration"`
	ModTime  time.Time `json:"modTime"`
	Order    int       `json:"order,omitempty"`
}

// A Unix filename can itself contain '|'. The timestamp cannot.
func durationSource(key string) string {
	if pos := strings.LastIndexByte(key, '|'); pos >= 0 {
		return key[:pos]
	}
	return key
}

// Called under durMu or during construction. The LRU eviction callback
// removes the reverse index entry, including on explicit removal.
func (s *ThumbnailService) putDuration(key string, entry durationEntry) {
	path := durationSource(key)
	if prev, ok := s.durVersions[path]; ok && prev != key {
		s.durCache.Remove(prev)
	}
	s.durCache.Add(key, entry)
	s.durVersions[path] = key
}

func (s *ThumbnailService) loadDurationCache() {
	data, err := os.ReadFile(filepath.Join(s.cacheDir, "durations.json"))
	if err != nil {
		return
	}
	var entries map[string]durationEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		slog.Warn("Failed to unmarshal durations.json, starting with empty cache", "error", err)
		return
	}
	keys := make([]string, 0, len(entries))
	for key, entry := range entries {
		if entry.Duration > 0 {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := entries[keys[i]], entries[keys[j]]
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		if !a.ModTime.Equal(b.ModTime) {
			return a.ModTime.Before(b.ModTime)
		}
		return keys[i] < keys[j]
	})
	for _, key := range keys {
		s.putDuration(key, entries[key])
	}
	s.durDirty = len(entries) != s.durCache.Len()
}

// Caller holds durMu. Coalesce successful probes into one delayed flush.
func (s *ThumbnailService) markDurDirty() {
	s.durDirty = true
	if s.durTimerPending || !s.beginWork() {
		return
	}
	s.durTimerPending = true
	go func() {
		defer s.workWG.Done()
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		s.persistDurationCache()
	}()
}

func (s *ThumbnailService) persistDurationCache() {
	s.durPersistMu.Lock()
	defer s.durPersistMu.Unlock()
	s.durMu.Lock()
	s.durTimerPending = false
	if !s.durDirty {
		s.durMu.Unlock()
		return
	}
	entries := make(map[string]durationEntry, s.durCache.Len())
	for rank, key := range s.durCache.Keys() {
		entry, _ := s.durCache.Peek(key)
		entry.Order = rank + 1
		entries[key] = entry
	}
	s.durDirty = false
	s.durMu.Unlock()

	if err := s.writeDurations(entries); err != nil {
		slog.Warn("Failed to persist durations.json", "error", err)
		s.durMu.Lock()
		s.durDirty = true
		s.durMu.Unlock()
	}
}

func (s *ThumbnailService) writeDurations(entries map[string]durationEntry) error {
	tmp, err := os.CreateTemp(s.cacheDir, "durations-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := json.NewEncoder(tmp).Encode(entries); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.cacheDir, "durations.json"))
}
