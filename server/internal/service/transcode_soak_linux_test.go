package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Linux opt-in workload. Use LMH_HLS_REPORT=/absolute/report.json and
// -run '^$' -bench '^BenchmarkHlsSoak$' -benchtime=1x. All media and output
// are temporary. Request cancellation is injected at the service boundary.
func BenchmarkHlsSoak(b *testing.B) {
	report := os.Getenv("LMH_HLS_REPORT")
	if report == "" {
		b.Skip("set LMH_HLS_REPORT for the 94-second FFmpeg workload")
	}
	if b.N != 1 {
		b.Fatal("run with -benchtime=1x")
	}
	dir := b.TempDir()
	clip := func(seconds int) string {
		path := filepath.Join(dir, fmt.Sprintf("%d.mp4", seconds))
		cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error",
			"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=30",
			"-f", "lavfi", "-i", "sine=frequency=440",
			"-t", strconv.Itoa(seconds), "-c:v", "libx264", "-preset", "ultrafast",
			"-threads", "1", "-c:a", "aac", path)
		out, err := cmd.CombinedOutput()
		require.NoError(b, err, "%s", out)
		return path
	}
	long, short := clip(64), clip(6)
	link := func(src, phase string, i int) string {
		path := filepath.Join(dir, fmt.Sprintf("%s-%02d.mp4", phase, i))
		require.NoError(b, os.Link(src, path))
		return path
	}
	version, err := exec.Command("ffmpeg", "-version").Output()
	require.NoError(b, err)
	data := struct {
		FFmpeg                       string
		Go                           string
		SampleMs, Slots, BudgetBytes int
		Phases                       []*hlsWorkload
	}{FFmpeg: strings.SplitN(string(version), "\n", 2)[0], Go: runtime.Version(), SampleMs: 200, Slots: 1, BudgetBytes: 2 << 20}

	original := slog.Default()
	defer slog.SetDefault(original)
	run := func(name string, duration time.Duration, work func(*hlsWorkload)) {
		s := NewStreamingService("", nil, data.Slots)
		s.hlsDir = b.TempDir()
		s.hlsDiskCap = int64(data.BudgetBytes)
		defer s.CloseHLS()
		counter := &encoderCount{Handler: slog.NewTextHandler(io.Discard, nil)}
		slog.SetDefault(slog.New(counter))
		w := &hlsWorkload{Name: name, s: s, counter: counter, Outcomes: make(map[string]int), Samples: make([]hlsSample, 0, 400)}
		data.Phases = append(data.Phases, w)
		runtime.GC()
		w.start = time.Now()
		w.Before = w.sample()
		stop := make(chan struct{})
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			ticker := time.NewTicker(time.Duration(data.SampleMs) * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					w.Samples = append(w.Samples, w.sample())
				case <-stop:
					return
				}
			}
		}()
		work(w)
		w.at(duration)
		close(stop)
		<-finished
		w.PreClose = w.sample()
		begin := time.Now()
		s.CloseHLS()
		w.requests.Wait()
		w.CloseMs = time.Since(begin).Milliseconds()
		runtime.GC()
		w.PostGC = w.sample()
		w.s = nil
		payload, err := json.MarshalIndent(data, "", "  ")
		require.NoError(b, err)
		require.NoError(b, os.WriteFile(report, payload, 0600))
	}

	b.ResetTimer()
	run("disconnect", 14*time.Second, func(w *hlsWorkload) {
		// Independent keys, a single encoder slot, same disconnect instant.
		start := make(chan struct{})
		ctx, cancel := context.WithCancel(b.Context())
		for i := range 64 {
			src := link(long, w.Name, i)
			w.requests.Go(func() {
				<-start
				w.request(ctx, src, 0, false)
			})
		}
		cancelAt := time.Now().Add(120 * time.Millisecond)
		close(start)
		time.Sleep(60 * time.Millisecond)
		checkpoint := w.sample()
		w.BeforeCancel = &checkpoint
		time.Sleep(time.Until(cancelAt))
		cancel()
	})
	run("share-and-seek", 14*time.Second, func(w *hlsWorkload) {
		// The first client and three followers leave before the first
		// segment. Eight viewers stay. Then scrub ten times, 150 ms apart.
		ctx, cancel := context.WithCancel(b.Context())
		w.requests.Go(func() { w.request(ctx, long, 0, false) })
		require.Eventually(b, func() bool {
			running, _ := w.s.HlsStatus()
			return running == 1
		}, time.Second, time.Millisecond)
		for range 3 {
			w.requests.Go(func() { w.request(ctx, long, 0, false) })
		}
		for range 8 {
			w.requests.Go(func() { w.request(b.Context(), long, 0, false) })
		}
		time.Sleep(25 * time.Millisecond)
		cancel()
		for i := range 10 {
			w.at(3*time.Second + time.Duration(i)*150*time.Millisecond)
			w.requests.Go(func() { w.request(b.Context(), long, int64((i+1)*5), false) })
		}
		// Stop while an encoder is active.
		w.at(13900 * time.Millisecond)
		w.requests.Go(func() { w.request(b.Context(), long, 4, false) })
	})
	run("complete-and-replay", 66*time.Second, func(w *hlsWorkload) {
		for i := range 30 {
			w.at(time.Duration(i) * 2 * time.Second)
			path := link(short, w.Name, i)
			w.request(b.Context(), path, 0, true)
			w.request(b.Context(), path, 0, false)
		}
	})
}

type encoderCount struct {
	slog.Handler
	started atomic.Int64
}

func (c *encoderCount) Handle(ctx context.Context, entry slog.Record) error {
	if entry.Message == "hls transcode session started" {
		c.started.Add(1)
	}
	return c.Handler.Handle(ctx, entry)
}

type hlsWorkload struct {
	Name                     string
	BeforeCancel             *hlsSample
	Before, PreClose, PostGC hlsSample
	CloseMs                  int64
	Outcomes                 map[string]int
	Samples                  []hlsSample
	s                        *StreamingService
	counter                  *encoderCount
	start                    time.Time
	mu                       sync.Mutex
	requests                 sync.WaitGroup
}

func (w *hlsWorkload) at(d time.Duration) { time.Sleep(time.Until(w.start.Add(d))) }

func (w *hlsWorkload) request(ctx context.Context, path string, anchor int64, complete bool) {
	fi, err := os.Stat(path)
	kind := "other-error"
	if err == nil {
		var sess *hlsSession
		sess, err = w.s.GetOrCreateHlsSessionContext(ctx, path, fi.ModTime(), anchor)
		if err == nil && complete {
			<-sess.done
			err = sess.Err()
		}
		if err == nil {
			_, err = sess.ClientPlaylist(path, anchor)
		}
		if err == nil {
			seg, _ := sess.SegmentPath("seg00000.ts")
			_, err = os.Stat(seg)
		}
	}
	switch {
	case err == nil && ctx.Err() != nil:
		kind = "delivered-after-disconnect"
	case err == nil:
		kind = "readable"
	case errors.Is(err, context.Canceled):
		kind = "cancelled"
	case errors.Is(err, ErrTranscodeSlotUnavailable):
		kind = "unavailable"
	}
	if w.Name == "share-and-seek" {
		group := "superseded"
		switch anchor {
		case 0:
			group = "shared"
		case 50:
			group = "last-seek"
		case 4:
			group = "in-flight-at-stop"
		}
		kind = group + "/" + kind
	}
	w.mu.Lock()
	w.Outcomes[kind]++
	w.mu.Unlock()
}

type hlsSample struct {
	ElapsedMs, Starts, ChildCpuMs, DiskBytes                    int64
	HeapBytes, AllocatedBytes                                   uint64
	RssBytes, ChildRssBytes                                     int64
	Active, Running, Completed, Queued, FFmpeg, FDs, Goroutines int
}

func (w *hlsWorkload) sample() hlsSample {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	var cpu syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_CHILDREN, &cpu)
	status := w.s.TranscodeStatus()
	fds, _ := os.ReadDir("/proc/self/fd")
	s := hlsSample{
		ElapsedMs: time.Since(w.start).Milliseconds(), Starts: w.counter.started.Load(),
		ChildCpuMs: (cpu.Utime.Nano() + cpu.Stime.Nano()) / 1e6,
		HeapBytes:  mem.HeapAlloc, AllocatedBytes: mem.TotalAlloc,
		Active: status.Active, Running: status.Hls.Running, Completed: status.Hls.Total - status.Hls.Running,
		Queued: max(0, status.Hls.Running-status.Active), FDs: len(fds), Goroutines: runtime.NumGoroutine(),
	}
	rss := func(pid string) int64 {
		data, _ := os.ReadFile("/proc/" + pid + "/statm")
		if fields := strings.Fields(string(data)); len(fields) > 1 {
			pages, _ := strconv.ParseInt(fields[1], 10, 64)
			return pages * int64(os.Getpagesize())
		}
		return 0
	}
	s.RssBytes = rss("self")
	// Go 1.25 exposes live subprocess pidfds on modern Linux. Scanning
	// only this process's descriptors avoids unrelated FFmpeg jobs and
	// does not require /proc/<pid>/task/.../children in the guest kernel.
	for _, fd := range fds {
		target, _ := os.Readlink("/proc/self/fd/" + fd.Name())
		if target != "anon_inode:[pidfd]" {
			continue
		}
		info, _ := os.ReadFile("/proc/self/fdinfo/" + fd.Name())
		for line := range strings.SplitSeq(string(info), "\n") {
			if pid, ok := strings.CutPrefix(line, "Pid:"); ok {
				if n := rss(strings.TrimSpace(pid)); n > 0 {
					s.FFmpeg++
					s.ChildRssBytes += n
				}
			}
		}
	}
	_ = filepath.WalkDir(w.s.hlsDir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				s.DiskBytes += fi.Size()
			}
		}
		return nil
	})
	return s
}
