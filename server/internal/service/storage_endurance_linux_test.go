package service

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Opt in with LMH_STORAGE_TRACE=/absolute/path.json go test ./internal/service
// -run '^TestStorageEndurance$' -count=1 -timeout=10m. Increase LMH_STORAGE_ROUNDS
// and the test timeout for longer runs. This file also runs unchanged on 4ada4d8.
// The JPEG budget is scaled to exercise multiple evictions on a single core.
// Duration probes use a fixed response to isolate version churn from FFprobe.
func TestStorageEndurance(t *testing.T) {
	output := os.Getenv("LMH_STORAGE_TRACE")
	if output == "" {
		t.Skip("set LMH_STORAGE_TRACE to write a Linux endurance trace")
	}
	rounds := 14
	if v := os.Getenv("LMH_STORAGE_ROUNDS"); v != "" {
		_, err := fmt.Sscan(v, &rounds)
		require.NoError(t, err)
		require.Positive(t, rounds)
	}
	const (
		photos   = 112
		videos   = 1300
		side     = 512
		capBytes = 64 << 20
		period   = 8 * time.Second
		idle     = 36 * time.Second
	)
	root, cache := t.TempDir(), t.TempDir()
	// Keep the same logical filenames throughout. Each round replaces their
	// version, as with a rotating library of camera recordings or exports.
	picture := image.NewRGBA(image.Rect(0, 0, side, side))
	_, err := rand.New(rand.NewSource(42)).Read(picture.Pix)
	require.NoError(t, err)
	for i := 3; i < len(picture.Pix); i += 4 {
		picture.Pix[i] = 255
	}
	paths := make([]string, photos+videos)
	for i := range paths {
		if i < photos {
			paths[i] = filepath.Join(root, fmt.Sprintf("photo-%04d.jpg", i))
			f, err := os.Create(paths[i])
			require.NoError(t, err)
			require.NoError(t, jpeg.Encode(f, picture, &jpeg.Options{Quality: 95}))
			require.NoError(t, f.Close())
		} else {
			paths[i] = filepath.Join(root, fmt.Sprintf("video-%04d.mp4", i))
			require.NoError(t, os.WriteFile(paths[i], []byte("probe fixture"), 0600))
		}
	}

	s, err := NewThumbnailService(cache, side, "jpg", "")
	require.NoError(t, err)
	s.diskCacheCapBytes = capBytes
	scanner := NewScanner([]string{".mp4"}, []string{".jpg"}, nil)
	var shutdown sync.Once
	closeServices := func() { shutdown.Do(func() { scanner.Shutdown(); s.Shutdown() }) }
	defer closeServices()
	var probes, images atomic.Int64
	s.probeDuration = func(context.Context, string) (float64, error) {
		probes.Add(1)
		return 90, nil
	}
	type sample struct {
		MS                                                                   int64
		Phase                                                                string
		Round                                                                int
		HeapAlloc, HeapInuse, TotalAlloc, PauseTotalNS                       uint64
		NumGC                                                                uint32
		RSSKiB, PeakRSSKiB, Goroutines                                       int
		ScannedFiles, Durations, JPEGCount, JPEGCapacityBytes, DiskJPEGCount int
		DiskJPEGBytes, DurationFileBytes, Probes, Images                     int64
	}
	var samples []sample
	start := time.Now()
	record := func(phase string, round int) {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		p := sample{
			MS: time.Since(start).Milliseconds(), Phase: phase, Round: round,
			HeapAlloc: m.HeapAlloc, HeapInuse: m.HeapInuse, TotalAlloc: m.TotalAlloc,
			PauseTotalNS: m.PauseTotalNs, NumGC: m.NumGC, Goroutines: runtime.NumGoroutine(),
			Probes: probes.Load(), Images: images.Load(),
		}
		status, err := os.ReadFile("/proc/self/status")
		require.NoError(t, err)
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				_, _ = fmt.Sscanf(line, "VmRSS: %d kB", &p.RSSKiB)
			}
			if strings.HasPrefix(line, "VmHWM:") {
				_, _ = fmt.Sscanf(line, "VmHWM: %d kB", &p.PeakRSSKiB)
			}
		}
		scanner.mu.RLock()
		p.ScannedFiles = len(scanner.cache["all"])
		scanner.mu.RUnlock()
		s.durMu.RLock()
		p.Durations = s.durCache.Len()
		s.durMu.RUnlock()
		for _, b := range s.memCache.Values() {
			p.JPEGCount++
			p.JPEGCapacityBytes += cap(b)
		}
		for _, dir := range []string{cache, filepath.Join(cache, "system")} {
			entries, err := os.ReadDir(dir)
			if os.IsNotExist(err) {
				continue
			}
			require.NoError(t, err)
			for _, e := range entries {
				if filepath.Ext(e.Name()) != ".jpg" || strings.HasPrefix(e.Name(), "thumb-tmp-") {
					continue
				}
				fi, err := e.Info()
				if os.IsNotExist(err) {
					continue
				} // concurrent sweep
				require.NoError(t, err)
				p.DiskJPEGCount++
				p.DiskJPEGBytes += fi.Size()
			}
		}
		if fi, err := os.Stat(filepath.Join(cache, "durations.json")); err == nil {
			p.DurationFileBytes = fi.Size()
		}
		samples = append(samples, p)
	}
	runtime.GC()
	record("start", 0)
	for round := 1; round <= rounds; round++ {
		time.Sleep(time.Until(start.Add(time.Duration(round-1) * period)))
		stamp := time.Unix(1_700_000_000+int64(round), 0)
		for _, path := range paths {
			require.NoError(t, os.Chtimes(path, stamp, stamp))
		}
		files, err := scanner.Scan(t.Context(), []string{root})
		require.NoError(t, err)
		require.Len(t, files, len(paths))
		for _, path := range paths[photos:] {
			duration, err := s.VideoDurationContext(t.Context(), path)
			require.NoError(t, err)
			require.Equal(t, 90.0, duration)
		}
		record("scan+duration", round)
		for i, path := range paths[:photos] {
			generate := s.GenerateThumbnailBytes
			if i%2 == 1 {
				generate = s.GenerateSystemThumbnailBytes
			}
			data, err := generate(path)
			require.NoError(t, err)
			require.NotEmpty(t, data)
			images.Add(1)
			if i == photos/2-1 {
				record("mid-burst", round)
			}
		}
		record("burst", round)
	}
	for elapsed := time.Duration(0); elapsed < idle; elapsed += 3 * time.Second {
		time.Sleep(3 * time.Second)
		record("idle", rounds)
	}
	// Observe ordinary idle recovery first. Force GC only for a separate
	// reachable-heap measurement with both services still alive.
	runtime.GC()
	record("idle-gc", rounds)
	closeServices()
	record("shutdown", rounds)
	require.EqualValues(t, rounds*videos, probes.Load())
	require.EqualValues(t, rounds*photos, images.Load())
	report, err := json.MarshalIndent(map[string]any{
		"go": runtime.Version(), "gomaxprocs": runtime.GOMAXPROCS(0), "rounds": rounds,
		"period_ms": period.Milliseconds(), "idle_ms": idle.Milliseconds(), "disk_budget_bytes": capBytes,
		"photo_count": photos, "photo_side": side, "stub_probes_per_round": videos, "samples": samples,
	}, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(output, report, 0600))
}
