// Local-only Android A/B driver. The two APKs are built from separate source
// trees. Do not install over an existing package or replace an ADB reverse.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	prefix    = "com.juziss.localmediahub.measure."
	component = "/com.juziss.localmediahub.BenchActivity"
	port      = "tcp:19765"
	rate      = 500000
)

type device struct{ adb, serial string }

func (d device) call(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	shell := args[0] == "shell"
	if d.serial != "" {
		args = append([]string{"-s", d.serial}, args...)
	}
	cmd := exec.CommandContext(ctx, d.adb, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("adb %s failed (%w): %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)+"\n"+stderr.String()))
	}
	if !shell {
		return strings.TrimSpace(string(out) + "\n" + stderr.String()), nil
	}
	// Keep adb warnings out of shell data (package names, JSON, etc.).
	// Some Android commands print errors to stderr and still return zero.
	for _, line := range strings.Split(stderr.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "adb: warning:") || strings.HasPrefix(line, "Warning:") || strings.HasPrefix(line, "* daemon ") {
			fmt.Fprintln(os.Stderr, line)
			continue
		}
		return "", fmt.Errorf("adb %s: %s", strings.Join(args, " "), line)
	}
	return strings.TrimSpace(string(out)), nil
}

func confirmedSuccess(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "Success" {
			return true
		}
	}
	return false
}

func connect(serial string) (device, error) {
	adb, err := exec.LookPath("adb")
	if err != nil {
		candidates := []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT")}
		if home := os.Getenv("LOCALAPPDATA"); home != "" {
			candidates = append(candidates, filepath.Join(home, "Android", "Sdk"))
		}
		for _, dir := range candidates {
			if dir == "" {
				continue
			}
			adb, err = exec.LookPath(filepath.Join(dir, "platform-tools", "adb"))
			if err == nil {
				break
			}
		}
		if err != nil {
			return device{}, errors.New("install Android platform-tools and add adb to PATH")
		}
	}
	d := device{adb: adb}
	list, err := d.call("devices")
	if err != nil {
		return d, err
	}
	var matches []string
	for _, line := range strings.Split(list, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == "device" && (serial == "" || fields[0] == serial) {
			matches = append(matches, fields[0])
		}
	}
	if len(matches) != 1 {
		return d, errors.New("need one authorized Android device, or use -serial SERIAL")
	}
	d.serial = matches[0]
	return d, nil
}

type request struct {
	TimeMS       int64
	Range        string
	Offline      bool
	Interrupted  bool `json:",omitempty"`
	ClientClosed bool `json:",omitempty"`
	EndMS, Bytes int64
}

type link struct {
	mu       sync.Mutex
	path     string
	epoch    time.Time
	requests []request
	current  int
}

func (l *link) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch = time.Time{}
	l.requests = nil
	l.current++
}
func offline(t time.Duration) bool { return t >= 11*time.Second && t < 13*time.Second }

func (l *link) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	paths := r.URL.Query()["path"]
	if r.URL.Path != "/api/v1/media/stream" || len(paths) != 1 || paths[0] != "movie.mp4" || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	l.mu.Lock()
	if l.epoch.IsZero() {
		l.epoch = time.Now()
	}
	now, gen, epoch := time.Since(l.epoch), l.current, l.epoch
	idx := len(l.requests)
	entry := request{TimeMS: now.Milliseconds(), Range: r.Header.Get("Range"), Offline: offline(now)}
	l.requests = append(l.requests, entry)
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.current == gen {
			entry.EndMS = time.Since(epoch).Milliseconds()
			entry.ClientClosed = !entry.Interrupted && r.Context().Err() != nil
			l.requests[idx] = entry
		}
	}()
	select {
	case <-time.After(180 * time.Millisecond):
	case <-r.Context().Done():
		return
	}
	if offline(now) {
		http.Error(w, "temporary outage", 503)
		return
	}
	f, err := os.Open(l.path)
	if err != nil {
		http.Error(w, "fixture unavailable", 500)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp4")
	// ServeContent retains normal 206, seek and 416 behavior. Hide ReaderFrom
	// so zero-copy sends cannot bypass pacing or the connection interruption.
	out := &paced{ResponseWriter: w, started: time.Now(), alive: func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		entry.Interrupted = offline(time.Since(epoch))
		return l.current == gen && !entry.Interrupted && r.Context().Err() == nil
	}, progress: func(sent int) {
		// The final Range is often still open at export. Snapshot successful
		// writes while keeping EndMS zero until the handler actually returns.
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.current == gen {
			l.requests[idx].Bytes = int64(sent)
		}
	}}
	defer func() { entry.Bytes = int64(out.sent) }()
	// Mirror production ServeContent metadata with a stable fixture timestamp.
	http.ServeContent(out, r, "movie.mp4", time.Unix(1700000000, 0), f)
}

type paced struct {
	http.ResponseWriter
	started  time.Time
	sent     int
	alive    func() bool
	progress func(int)
}

func (w *paced) Write(data []byte) (int, error) {
	var written int
	for len(data) > 0 {
		n := min(16384, len(data))
		time.Sleep(time.Until(w.started.Add(time.Duration(w.sent+n) * time.Second / rate)))
		if !w.alive() {
			panic(http.ErrAbortHandler)
		}
		count, err := w.ResponseWriter.Write(data[:n])
		written += count
		w.sent += count
		w.progress(w.sent)
		if err != nil {
			return written, err
		}
		if count != n {
			return written, io.ErrShortWrite
		}
		data = data[n:]
	}
	return written, nil
}

const (
	frameStartMS = 18000
	frameEndMS   = 27000
)

type trace struct {
	Package   string
	API       int
	RefreshHz float64
	Frames    [][]int64
	// Empty check arrays mean the probe ran but observed no decisions.
	EarlyStarts [][]int64 `json:"earlyStarts"`
	StartChecks [][]int64 `json:"startChecks"`
	LoadChecks  [][]int64 `json:"loadChecks"`
	// Optional parallel arrays from the follow-up probe. Keep nanoseconds,
	// including the platform's -1 sentinel for unavailable GPU metrics.
	FramePipeline [][]int64 `json:",omitempty"`
	FrameStages   [][]int64 `json:",omitempty"`
	DragHz        []float64 `json:",omitempty"`
	// An empty array means the probe ran without displaying the badge.
	// A missing array in older traces means we cannot count its draws.
	BadgeDrawMS       []int64   `json:"badgeDrawMS"`
	SourceReads       [][]int64 `json:",omitempty"`
	RangeEvents       [][]int64 `json:",omitempty"`
	Missing           int
	Rendered, Dropped *int
	Events            [][]any
}
type frameSummary struct {
	Frames, WithBudget, OverBudget int
	P50MS, P95MS, P99MS, MaxMS     float64 `json:",omitempty"`
	times                          []int64
}

func (f *frameSummary) add(ns, budget int64) {
	f.times = append(f.times, ns)
	if budget > 0 {
		f.WithBudget++
		if ns > budget {
			f.OverBudget++
		}
	}
}

func (f *frameSummary) merge(other frameSummary) {
	f.times = append(f.times, other.times...)
	f.WithBudget += other.WithBudget
	f.OverBudget += other.OverBudget
}

func (f *frameSummary) finish() {
	f.Frames = len(f.times)
	slices.Sort(f.times)
	f.P50MS = millis(percentile(f.times, .5))
	f.P95MS = millis(percentile(f.times, .95))
	f.P99MS = millis(percentile(f.times, .99))
	f.MaxMS = millis(percentile(f.times, 1))
}

type recovery struct{ FrameMS, ReadyMS, PlayingMS *int64 }

func (r *recovery) observe(kind string, elapsed int64) {
	switch kind {
	case "frame":
		if r.FrameMS == nil {
			r.FrameMS = &elapsed
		}
	case "state-3":
		if r.ReadyMS == nil {
			r.ReadyMS = &elapsed
		}
	case "playing":
		if r.PlayingMS == nil {
			r.PlayingMS = &elapsed
		}
	}
}

type gestureResult struct {
	PlayingMS  *int64 // elapsed from ACTION_UP, nil when there was no callback
	Continuous bool
	// A separate, shorter observation window. The next ACTION_DOWN
	// does not end the normal release-to-release recovery measurement.
	untilDownMS int64
	beforeDown  recovery
	advancing   bool
	// From the first matching playing callback until the next release or end.
	observedMS   int64
	rebuffered   bool
	earlyMatched bool
}

type summary struct {
	detail                                   roundDetail
	Gestures                                 []gestureResult `json:",omitempty"`
	BadgeDraws, InteractiveDraws             *int64
	ClosedSources, NetworkBytes, ReplayBytes *int64
	FirstBufferMS, BufferSumMS               *int64
	SecondBufferMS, FirstTwoBufferMS         *int64
	EarlyStartCount, MaxDispatchMS           *int64
	LaterBytes, OpenRequests                 *int64
	currentProbe                             bool
	dragHz                                   []float64
	endHz                                    float64
	BufferWindow                             frameSummary
	GestureRecoveries, GestureContinuous     int
	frameSummary
	Spike                                                frameSummary
	FirstFrameMS, SeekReadyMS                            *int64
	Rendered, Dropped                                    *int
	Errors, Interruptions, OutageResponses, ClientClosed int
	LaterRanges, RepeatedRanges                          *int64
	Drags, Releases, DragSeeks, ExtraSeeks, TargetHits   int
	CommitMS, TargetErrorMS                              []int64
	LastCommitMS                                         *int64
	FromRelease, FromApplied                             recovery
	ContinuousPlaying                                    bool
}

// Overridden by -ldflags "-X main.comparisonID=r6-followup" when packaging.
var comparisonID = "r5-r6"

func versionNames(id string) ([2]string, bool) {
	switch id {
	case "r5-r6":
		return [2]string{"第五轮", "第六轮"}, true
	case "r6-recovery":
		return [2]string{"1.6.5", "1.6.6"}, true
	case "r6-budget":
		return [2]string{"1.6.7", "1.6.8"}, true
	case "r6-early":
		return [2]string{"1.6.8", "1.6.9"}, true
	case "r6-tail":
		return [2]string{"1.6.9", "1.6.10"}, true
	case "r6-reuse":
		return [2]string{"1.6.6", "1.6.7"}, true
	case "r6-followup":
		return [2]string{"1.6.4", "1.6.5"}, true
	}
	return [2]string{}, false
}

type sample struct {
	Comparison string `json:",omitempty"`
	Version    string
	Round      int
	Summary    summary
	Trace      trace
	Requests   []request
	Error      string `json:",omitempty"`
}

// Nearest rank on sorted values. Never mix per-run percentiles into a
// pooled frame percentile.
func percentile(sorted []int64, q float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[int(math.Ceil(q*float64(len(sorted))))-1]
}

func millis(ns int64) float64 { return math.Round(float64(ns)/1000) / 1000 }

// Gesture and player callbacks use the same elapsedRealtime clock. R5
// recorded the seek but had no ACTION_UP timestamp or independent target.
func summarize(t trace) (summary, error) {
	s := summary{Rendered: t.Rendered, Dropped: t.Dropped, dragHz: t.DragHz, endHz: t.RefreshHz}
	for _, row := range t.EarlyStarts {
		if len(row) != 3 || row[0] < 0 || row[1] < 0 || row[2] < 0 {
			return summary{}, errors.New("invalid early start")
		}
	}
	for _, row := range t.StartChecks {
		if len(row) != 4 || row[0] < 0 || row[1] < 0 || row[2] < 0 || row[3] < 0 {
			return summary{}, errors.New("invalid start check")
		}
	}
	for _, row := range t.LoadChecks {
		if len(row) != 4 || row[0] < 0 || row[1] < 0 || row[2] < 0 || row[3] < 0 || row[3] > 1 {
			return summary{}, errors.New("invalid load check")
		}
	}
	if len(t.FramePipeline) > 0 {
		if len(t.FramePipeline) != len(t.Frames) {
			return summary{}, errors.New("frame pipeline count mismatch")
		}
		for _, row := range t.FramePipeline {
			if len(row) != 5 {
				return summary{}, errors.New("invalid frame pipeline")
			}
		}
	}
	if len(t.FrameStages) > 0 {
		if len(t.FrameStages) != len(t.Frames) {
			return summary{}, errors.New("frame stage count mismatch")
		}
		for _, stages := range t.FrameStages {
			if len(stages) != 4 {
				return summary{}, errors.New("invalid frame stages")
			}
		}
	}
	var starts, buffering []int64
	var last, seek, up, target, applied, landed, bufferStart, bufferSum int64
	var dispatches, longestDispatch int64
	var dispatched bool
	var ready, playing, uninterrupted, ended, dragging bool
	resetGesture := func() {
		up, applied = 0, 0
		s.LastCommitMS = nil
		s.FromApplied, s.FromRelease = recovery{}, recovery{}
	}
	modern := false
	for _, event := range t.Events {
		if len(event) == 4 {
			modern = true
			break
		}
	}
	for i, event := range t.Events {
		if len(event) != 3 && len(event) != 4 {
			return summary{}, fmt.Errorf("invalid event tuple %d", i)
		}
		at, ok := integer(event[0])
		kind, isString := event[1].(string)
		pos, valid := integer(event[2])
		if !ok || at < last || !isString || kind == "" || !valid || ended || (kind == "drag-up") != (len(event) == 4) {
			return summary{}, fmt.Errorf("invalid event %d", i)
		}
		last = at
		// A new ACTION_DOWN does not supersede playback. A seek can still
		// finish during the next drag until the user actually releases it.
		if up > 0 && applied > 0 && (kind == "drag-up" || kind == "end") {
			g := &s.Gestures[len(s.Gestures)-1]
			if s.FromRelease.PlayingMS != nil {
				g.PlayingMS = s.FromRelease.PlayingMS
				s.GestureRecoveries++
				playedAt := up + *g.PlayingMS
				g.observedMS = at - playedAt
				// The playback thread can grant a start before the UI
				// thread receives seek-applied. Use the same release and
				// exact applied target, and count each recovery only once.
				for _, grant := range t.EarlyStarts {
					if grant[0] >= up && grant[0] <= playedAt && grant[0] < at && grant[1] == landed {
						g.earlyMatched = true
						break
					}
				}
			} else if uninterrupted && pos > landed && pos <= landed+(at-applied)+100 {
				s.GestureRecoveries++
				g.Continuous = true
				s.GestureContinuous++
			}
		}
		switch kind {
		case "frame":
			if s.FirstFrameMS == nil && seek == 0 && at < 6000 {
				s.FirstFrameMS = &at
			}
		case "seek":
			if seek != 0 || at < 6000 {
				return summary{}, fmt.Errorf("unexpected seek at %d ms", at)
			}
			seek = at
		case "state-3":
			ready = true
			if bufferStart != 0 {
				duration := at - bufferStart
				if s.FirstBufferMS == nil {
					s.FirstBufferMS = &duration
				} else if s.SecondBufferMS == nil {
					s.SecondBufferMS = &duration
					both := *s.FirstBufferMS + duration
					s.FirstTwoBufferMS = &both
				}
				bufferSum += duration
				bufferStart = 0
			}
			if seek > 0 && at < frameStartMS && s.SeekReadyMS == nil && pos >= 47900 && pos <= 48100 {
				elapsed := at - seek
				s.SeekReadyMS = &elapsed
			}
		case "state-1", "state-2", "state-4":
			ready = false
			if kind == "state-2" && up > 0 && applied > 0 && s.FromRelease.PlayingMS != nil {
				s.Gestures[len(s.Gestures)-1].rebuffered = true
			}
			if kind == "state-2" && at >= frameStartMS && at < frameEndMS {
				buffering = append(buffering, at)
				if bufferStart == 0 {
					bufferStart = at
				}
			}
		case "playing":
			playing = true
		case "stopped":
			playing = false
		case "drag":
			if at < frameStartMS || at >= frameEndMS {
				return summary{}, fmt.Errorf("drag outside UI window at %d ms", at)
			}
			if up > 0 && applied > 0 && !dragging {
				g := &s.Gestures[len(s.Gestures)-1]
				g.untilDownMS, g.beforeDown = at-up, s.FromRelease
				g.advancing = s.FromRelease.PlayingMS == nil && uninterrupted && pos > landed && pos <= landed+(at-applied)+100
			}
			starts = append(starts, at)
			s.Drags++
			dragging = true
			if !modern {
				resetGesture()
			}
		case "drag-up":
			target, ok = integer(event[3])
			if !ok || target > 84000 || !dragging {
				return summary{}, fmt.Errorf("invalid release %d", i)
			}
			resetGesture()
			dragging = false
			s.Releases++
			s.Gestures = append(s.Gestures, gestureResult{})
			up = at
			dispatched = false
		case "drag-return":
			if up == 0 || dragging || dispatched {
				return summary{}, errors.New("unmatched drag dispatch")
			}
			dispatched = true
			dispatches++
			longestDispatch = max(longestDispatch, at-up)
		case "seek-applied":
			if s.Drags == 0 {
				continue
			}
			if applied != 0 || (modern && dragging) {
				s.ExtraSeeks++
				s.LastCommitMS = nil
				applied = -1
				s.FromApplied, s.FromRelease = recovery{}, recovery{}
				continue
			}
			s.DragSeeks++
			applied, landed = at, pos
			uninterrupted = playing && ready
			if up != 0 {
				delta := max(pos-target, target-pos)
				s.TargetErrorMS = append(s.TargetErrorMS, delta)
				if delta > 100 {
					applied = -1
					continue
				}
				s.TargetHits++
				delay := at - up
				s.CommitMS = append(s.CommitMS, delay)
				s.LastCommitMS = &delay
			}
		case "end":
			if modern && dragging {
				resetGesture()
			}
			ended = true
		default:
			if strings.HasPrefix(kind, "error-") {
				s.Errors++
				uninterrupted = false
			}
		}
		if applied <= 0 {
			continue
		}
		uninterrupted = uninterrupted && playing && ready
		// Ignore callbacks at an unrelated media position. Allow for the
		// advancement of the player clock between commit and callback.
		if pos < landed-100 || pos > landed+(at-applied)+100 {
			continue
		}
		s.FromApplied.observe(kind, at-applied)
		if up != 0 {
			s.FromRelease.observe(kind, at-up)
		}
		// A buffered seek may not produce any state transition. Require
		// actual advancement, and never manufacture a zero-ms playing event.
		if ended && uninterrupted && s.FromApplied.PlayingMS == nil && pos > landed {
			s.ContinuousPlaying = true
		}
	}
	if !ended || last < frameEndMS {
		return summary{}, errors.New("missing end of measurement")
	}
	if dispatches > 0 && int(dispatches) == s.Releases {
		s.MaxDispatchMS = &longestDispatch
	}
	if t.EarlyStarts != nil {
		count := int64(len(t.EarlyStarts))
		s.EarlyStartCount = &count
	}
	if bufferStart == 0 {
		s.BufferSumMS = &bufferSum
	}
	for _, event := range t.RangeEvents {
		if len(event) != 5 || event[0] < 0 || event[1] < 0 || event[2] < 0 || event[2] > 2 ||
			event[3] < -4 || event[4] < 0 || event[4] > 1 {
			return summary{}, errors.New("invalid range diagnostic event")
		}
	}
	// Only closed intervals with a validated direct response can be
	// attributed to the player. Never subtract these from host snapshots.
	for _, row := range t.SourceReads {
		if len(row) != 4 || row[0] < 0 || row[0] > last || row[1] < 0 || row[2] < 0 || row[3] < 0 {
			return summary{}, errors.New("invalid closed source interval")
		}
		if row[1] > math.MaxInt64-row[2]-row[3] {
			return summary{}, errors.New("closed source offset overflow")
		}
		if row[0] < frameStartMS || row[0] >= frameEndMS {
			continue
		}
		if s.ClosedSources == nil {
			s.ClosedSources, s.NetworkBytes, s.ReplayBytes = new(int64), new(int64), new(int64)
		}
		*s.ClosedSources++
		*s.NetworkBytes += row[2]
		*s.ReplayBytes += row[3]
	}
	if t.BadgeDrawMS != nil {
		count := int64(len(t.BadgeDrawMS))
		s.BadgeDraws, s.InteractiveDraws = &count, new(int64)
		for _, at := range t.BadgeDrawMS {
			if at < 0 || at > last {
				return summary{}, fmt.Errorf("invalid badge draw time %d", at)
			}
			if at >= frameStartMS && at < frameEndMS {
				(*s.InteractiveDraws)++
			}
		}
	}
	for _, frame := range t.Frames {
		if len(frame) != 3 {
			return summary{}, errors.New("invalid frame tuple")
		}
		at, ns, budget := frame[0], frame[1], frame[2]
		if at < frameStartMS || at >= frameEndMS || ns <= 0 {
			continue
		}
		if budget <= 0 && t.RefreshHz >= 1 {
			budget = int64(1e9 / t.RefreshHz)
		}
		s.add(ns, budget)
		for _, start := range buffering {
			if at >= start+300 && at < start+450 {
				s.BufferWindow.add(ns, budget)
				break
			}
		}
		// Callback timestamps, not the start time of the rendering work.
		for _, start := range starts {
			if at >= start+240 && at < start+400 {
				s.Spike.add(ns, budget)
				break
			}
		}
	}
	s.finish()
	s.Spike.finish()
	s.BufferWindow.finish()
	return s, nil
}

func integer(v any) (int64, bool) {
	n, ok := v.(float64)
	return int64(n), ok && n >= 0 && n <= math.MaxInt32 && n == math.Trunc(n)
}

// Count on the host clock alone. The first request at/after 13 s is
// the restart; only Range requests after it contribute to this count.
func (m *summary) requests(reqs []request, complete bool) {
	seen := make(map[string]bool)
	for _, r := range reqs {
		if r.Interrupted {
			m.Interruptions++
		}
		if r.Offline {
			m.OutageResponses++
		}
		if r.ClientClosed {
			m.ClientClosed++
		}
		if !complete || r.TimeMS < 13000 || r.Offline || (m.Interruptions == 0 && m.OutageResponses == 0) {
			continue
		}
		if m.LaterRanges == nil {
			m.LaterRanges, m.RepeatedRanges = new(int64), new(int64)
			m.LaterBytes, m.OpenRequests = new(int64), new(int64)
			continue
		}
		*m.LaterBytes += r.Bytes
		if r.EndMS == 0 {
			(*m.OpenRequests)++
		}
		if r.Range != "" {
			(*m.LaterRanges)++
			if seen[r.Range] {
				(*m.RepeatedRanges)++
			}
			seen[r.Range] = true
		}
	}
}

func (s *sample) recalculate() ([]int64, error) {
	s.Summary = summary{}
	if s.Error == "" {
		if s.Trace.Package != prefix+s.Version || len(s.Requests) == 0 {
			return nil, errors.New("wrong APK or missing HTTP requests")
		}
		var err error
		s.Summary, err = summarize(s.Trace)
		if err != nil {
			return nil, err
		}
		s.Summary.detail = describeRound(s.Round, s.Trace)
	}
	_, identified := versionNames(s.Comparison)
	s.Summary.currentProbe = identified || s.Summary.Releases > 0
	s.Summary.requests(s.Requests, s.Summary.complete())
	// R5/R6 only stored byte counts once each HTTP handler finished.
	if n := s.Summary.OpenRequests; n != nil && *n > 0 && (!identified || s.Comparison == "r5-r6") {
		s.Summary.LaterBytes = nil
	}
	return s.Summary.times, nil
}

func (m summary) recovered() bool {
	return m.ContinuousPlaying || m.FromApplied.PlayingMS != nil
}

func (m summary) complete() bool {
	if m.currentProbe && (m.Drags != 10 || m.Releases != 10 || !m.recovered()) {
		return false
	}
	return m.Errors == 0 && m.FirstFrameMS != nil && m.SeekReadyMS != nil && m.Frames > 0 && m.Drags > 0 && m.DragSeeks == m.Drags &&
		m.ExtraSeeks == 0 && (m.Releases == 0 || m.TargetHits == m.Drags)
}

func stats(a []int64) string {
	if len(a) == 0 {
		return "n/a (0)"
	}
	slices.Sort(a)
	return fmt.Sprintf("%d/%d (%d)", percentile(a, .50), percentile(a, .95), len(a))
}

func (f *frameSummary) describe() string {
	f.finish()
	if f.Frames == 0 {
		return "P95=n/a"
	}
	ratio := "n/a"
	if f.WithBudget > 0 {
		ratio = fmt.Sprintf("%.2f%% (%d/%d)", 100*float64(f.OverBudget)/float64(f.WithBudget), f.OverBudget, f.WithBudget)
	}
	return fmt.Sprintf("P95=%.3f (%d frames) P99=%.3f max=%.3f over budget=%s", f.P95MS, f.Frames, f.P99MS, f.MaxMS, ratio)
}

func report(w io.Writer, samples []sample) error {
	return printResults(w, samples, nil)
}

func printResults(w io.Writer, samples []sample, brief io.Writer) error {
	if len(samples) == 0 {
		return errors.New("empty results")
	}
	var runs [2]map[int]*summary
	fmt.Fprintln(w, "Device clock in ms. UI [18000,27000), spike [240,400) after each drag. Nearest rank.")
	for side, v := range []string{"before", "after"} {
		runs[side] = make(map[int]*summary)
		var ui, spike, buffered frameSummary
		var commits, offsets []int64
		var success, errorsSeen, interruptions, offline, closed, missing int
		var drags, applied, releases, hits, continuous, resumed, recovered, keptPlaying int
		for i := range samples {
			s := &samples[i]
			if s.Comparison != samples[0].Comparison {
				return errors.New("mixed comparison identifiers")
			}
			if s.Version != "before" && s.Version != "after" {
				return fmt.Errorf("unknown version %q", s.Version)
			}
			if s.Version != v {
				continue
			}
			if s.Round < 1 || runs[side][s.Round] != nil {
				return fmt.Errorf("invalid or duplicate %s round %d", v, s.Round)
			}
			if _, err := s.recalculate(); err != nil {
				return fmt.Errorf("%s round %d: %w", v, s.Round, err)
			}
			m := &s.Summary
			runs[side][s.Round] = m
			if m.complete() {
				success++
			}
			if m.recovered() {
				resumed++
			}
			if m.ContinuousPlaying {
				continuous++
			}
			ui.merge(m.frameSummary)
			spike.merge(m.Spike)
			buffered.merge(m.BufferWindow)
			recovered += m.GestureRecoveries
			keptPlaying += m.GestureContinuous
			commits = append(commits, m.CommitMS...)
			offsets = append(offsets, m.TargetErrorMS...)
			drags += m.Drags
			applied += m.DragSeeks
			releases += m.Releases
			hits += m.TargetHits
			missing += s.Trace.Missing
			errorsSeen += m.Errors
			interruptions += m.Interruptions
			offline += m.OutageResponses
			closed += m.ClientClosed
		}
		if len(runs[side]) == 0 {
			continue
		}
		fmt.Fprintf(w, "%s  success=%d/%d  applied drags=%d/%d  final playback=%d/%d (continuous=%d)  player errors=%d\n", v, success, len(runs[side]), applied, drags, resumed, len(runs[side]), continuous, errorsSeen)
		fmt.Fprintf(w, "  UI %s  missing callbacks=%d\n  spike %s\n", ui.describe(), missing, spike.describe())
		if releases > 0 {
			fmt.Fprintf(w, "  gestures playing before next release or end=%d/%d (continuous=%d)  buffer +[300,450) ms %s\n", recovered, releases, keptPlaying, buffered.describe())
			fmt.Fprintf(w, "  target within 100 ms=%d/%d releases  abs error P50/P95=%s  commit P50/P95=%s\n", hits, releases, stats(offsets), stats(commits))
		}
		fmt.Fprintf(w, "  host interrupted streams=%d  requests during outage=%d  client closed=%d\n", interruptions, offline, closed)
	}
	var pairs [][2]*summary
	for round, a := range runs[0] {
		b := runs[1][round]
		if b != nil && a.complete() && b.complete() && a.Drags == 10 && b.Drags == 10 && a.Releases == b.Releases && a.Spike.Frames > 0 && b.Spike.Frames > 0 {
			pairs = append(pairs, [2]*summary{a, b})
		}
	}
	if len(pairs) > 0 && (len(pairs) < len(runs[0]) || len(pairs) < len(runs[1])) {
		for side, v := range []string{"before", "after"} {
			var ui, spike frameSummary
			for _, pair := range pairs {
				ui.merge(pair[side].frameSummary)
				spike.merge(pair[side].Spike)
			}
			fmt.Fprintf(w, "Matched %s UI %s\n  spike %s\n", v, ui.describe(), spike.describe())
		}
	}
	fmt.Fprintf(w, "Matched complete rounds with ten gestures: %d. Each row pairs only observed values.\n", len(pairs))
	printMeasurements(w, runs, pairs)
	versions, ok := versionNames(samples[0].Comparison)
	if ok {
		writeGestureTable(w, pairs, versions)
		fmt.Fprintln(w, "Host bytes exclude the first resume request. Open requests are measured only through export.")
	}
	if brief != nil {
		if !ok {
			return errors.New("unknown kit identifier")
		}
		writeBrief(brief, runs, pairs, versions)
	}
	return nil
}

func printMeasurements(w io.Writer, runs [2]map[int]*summary, pairs [][2]*summary) {
	fmt.Fprintf(w, "%-22s %-18s %-18s %s\n", "Measure", "before P50/P95 (n)", "after P50/P95 (n)", "paired P50 before/after (n)")
	for _, metric := range measurements {
		var all [2][]int64
		for side, group := range runs {
			for _, m := range group {
				if n := metric.value(m); n != nil {
					all[side] = append(all[side], *n)
				}
			}
		}
		comparison := "n/a (0)"
		if a, b, n := metric.medians(pairs); n > 0 {
			comparison = fmt.Sprintf("%d/%d (%d)", a, b, n)
		}
		fmt.Fprintf(w, "%-22s %-18s %-18s %s\n", metric.label, stats(all[0]), stats(all[1]), comparison)
	}
}

func analyze(path string, w io.Writer) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var samples []sample
	if err = json.Unmarshal(data, &samples); err != nil {
		return err
	}
	return report(w, samples)
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func measure(ctx context.Context, d testDevice, l *link, version string, round int) (s sample, err error) {
	pkg := prefix + version
	s = sample{Comparison: comparisonID, Version: version, Round: round}
	l.reset()
	defer func() {
		l.mu.Lock()
		s.Requests = append([]request(nil), l.requests...)
		l.mu.Unlock()
		if err != nil {
			s.Error = err.Error()
		}
		if _, e := s.recalculate(); e != nil {
			s.Error = e.Error()
			err = e
		}
	}()
	read := func() (string, error) {
		// adb shell joins arguments into one command. Quote this fixed
		// script for the device shell; the first run has no files directory yet.
		return d.call("shell", "run-as", pkg, "--user", d.user, "sh", "-c", "'if [ -f files/frames.json ]; then cat files/frames.json; fi'")
	}
	previous, readErr := read()
	if readErr != nil {
		return s, readErr
	}
	if ctx.Err() != nil {
		return s, ctx.Err()
	}
	fmt.Printf("Round %d, %s. Leave the phone unlocked for 30 seconds.\n", round, version)
	started := time.Now()
	msg, err := d.call("shell", "am", "start", "--user", d.user, "-W", "-n", pkg+component)
	if err != nil {
		return s, err
	}
	if strings.Contains(msg, "Error") {
		return s, errors.New(msg)
	}
	defer d.call("shell", "am", "force-stop", "--user", d.user, pkg)
	if err = wait(ctx, time.Until(started.Add(29*time.Second))); err != nil {
		return s, err
	}
	for time.Since(started) < 55*time.Second {
		data, readErr := read()
		if readErr != nil {
			return s, readErr
		}
		if data != "" && data != previous {
			err = json.Unmarshal([]byte(data), &s.Trace)
			return s, err
		}
		if err = wait(ctx, time.Second); err != nil {
			return s, err
		}
	}
	return s, errors.New("no new frame data (check screen lock, player start and run-as permission)")
}

func run(ctx context.Context, connected device, rounds int, checkOnly bool) error {
	d, err := connected.preflight()
	if err != nil {
		return err
	}
	fmt.Printf("Package check OK (Android user %s, API %d). Both test package names are available.\n", d.user, d.sdk)
	if checkOnly || ctx.Err() != nil {
		return ctx.Err()
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	l := &link{path: "movie.mp4"}
	server := &http.Server{Handler: l, ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(listener)
	defer server.Close()
	if _, err = d.call("reverse", "--no-rebind", port, fmt.Sprintf("tcp:%d", listener.Addr().(*net.TCPAddr).Port)); err != nil {
		return err
	}
	defer func() {
		if _, err := d.call("reverse", "--remove", port); err != nil {
			fmt.Fprintln(os.Stderr, "Could not remove adb reverse", port, err)
		}
	}()
	for _, ver := range []string{"before", "after"} {
		// Do not cancel installation mid-command. Wait for confirmation
		// before scheduling cleanup of this specific package.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg, err := d.call(d.installArgs(ver + ".apk")...)
		if err != nil {
			return err
		}
		if !confirmedSuccess(msg) {
			return fmt.Errorf("installation of %s.apk not confirmed: %q", ver, msg)
		}
		defer func(pkg string) {
			if output, err := d.call("uninstall", "--user", d.user, pkg); err != nil || !confirmedSuccess(output) {
				fmt.Println("Could not remove temporary test app", pkg)
			}
		}(prefix + ver)
	}
	var samples []sample
	output := "results-" + time.Now().Format("20060102-150405.000") + ".json"
	fmt.Println("Output:", output)
	for i := 0; i < rounds; i++ {
		for j := 0; j < 2; j++ {
			v := []string{"before", "after"}[(i+j)%2]
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s, measureErr := measure(ctx, d, l, v, i+1)
			samples = append(samples, s)
			data, err := json.MarshalIndent(samples, "", "  ")
			if err != nil {
				return err
			}
			if err = os.WriteFile(output, data, 0600); err != nil {
				return err
			}
			if measureErr != nil {
				_ = report(os.Stdout, samples)
				return measureErr
			}
			brief, _ := json.Marshal(s.Summary)
			fmt.Println(v, string(brief))
			if !s.Summary.complete() {
				fmt.Println("WARNING: incomplete playback or UI data, do not infer a speedup from this sample")
			}
		}
	}
	return finishReport(os.Stdout, output, samples)
}

func finishReport(w io.Writer, output string, samples []sample) error {
	var brief strings.Builder
	if err := printResults(w, samples, &brief); err != nil {
		return err
	}
	path := strings.TrimSuffix(output, ".json") + ".md"
	if err := os.WriteFile(path, []byte(brief.String()), 0600); err != nil {
		return err
	}
	fmt.Fprintln(w, "中文简报", path)
	return nil
}

func main() {
	serial := flag.String("serial", os.Getenv("ANDROID_SERIAL"), "authorized ADB device")
	rounds := flag.Int("rounds", 3, "alternating pairs")
	input := flag.String("analyze", "", "recalculate an existing results JSON without ADB")
	checkOnly := flag.Bool("check", false, "only check the device and test package names, without installing or forwarding")
	flag.Parse()
	if flag.NArg() != 0 || (*checkOnly && *input != "") {
		flag.Usage()
		os.Exit(2)
	}
	if *input != "" {
		if err := analyze(*input, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *rounds < 1 || *rounds > 20 {
		fmt.Fprintln(os.Stderr, "rounds must be between 1 and 20")
		os.Exit(1)
	}
	if !*checkOnly {
		for _, name := range []string{"movie.mp4", "before.apk", "after.apk"} {
			if fi, err := os.Lstat(name); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
				fmt.Fprintln(os.Stderr, "Expected a non-empty regular file:", name)
				os.Exit(1)
			}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	d, err := connect(*serial)
	if err == nil {
		err = run(ctx, d, *rounds, *checkOnly)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
