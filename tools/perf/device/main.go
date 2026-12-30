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
	"sort"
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
	if d.serial != "" {
		args = append([]string{"-s", d.serial}, args...)
	}
	out, err := exec.CommandContext(ctx, d.adb, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("adb %s failed (%w): %s", args[len(args)-1], err, out)
	}
	return strings.TrimSpace(string(out)), nil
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
	w.Header().Set("Cache-Control", "no-store")
	// ServeContent retains normal 206, seek and 416 behavior. Hide ReaderFrom
	// so zero-copy sends cannot bypass pacing or the connection interruption.
	out := &paced{ResponseWriter: w, started: time.Now(), alive: func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		entry.Interrupted = offline(time.Since(epoch))
		return l.current == gen && !entry.Interrupted && r.Context().Err() == nil
	}}
	defer func() { entry.Bytes = int64(out.sent) }()
	http.ServeContent(out, r, "movie.mp4", time.Time{}, f)
}

type paced struct {
	http.ResponseWriter
	started time.Time
	sent    int
	alive   func() bool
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
	Package           string
	API               int
	RefreshHz         float64
	Frames            [][]int64
	Missing           int
	Rendered, Dropped *int
	Events            [][]any
}
type summary struct {
	FirstFrameMS, SeekReadyMS              *int64
	Frames, WithBudget, OverBudget         int
	P50MS, P95MS, P99MS                    float64
	Rendered, Dropped                      *int
	Errors, Interruptions, OutageResponses int
	Drags, DragSeeks                       int
}
type sample struct {
	Version  string
	Round    int
	Summary  summary
	Trace    trace
	Requests []request
	Error    string `json:",omitempty"`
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

// The handset's elapsed clock starts before the first HTTP request. A
// "playing" event at 13 seconds cannot prove recovery from the server's
// interruption. Retain the raw events and count actual interruptions instead.
func summarize(t trace) (summary, []int64, error) {
	s := summary{Rendered: t.Rendered, Dropped: t.Dropped}
	var times []int64
	for _, frame := range t.Frames {
		if len(frame) != 3 {
			return summary{}, nil, errors.New("invalid frame tuple")
		}
		if frame[0] < frameStartMS || frame[0] >= frameEndMS || frame[1] <= 0 {
			continue
		}
		times = append(times, frame[1])
		budget := frame[2]
		if budget <= 0 && t.RefreshHz >= 1 {
			budget = int64(1e9 / t.RefreshHz)
		}
		if budget > 0 {
			s.WithBudget++
			if frame[1] > budget {
				s.OverBudget++
			}
		}
	}
	s.Frames = len(times)
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	s.P50MS = millis(percentile(times, .50))
	s.P95MS = millis(percentile(times, .95))
	s.P99MS = millis(percentile(times, .99))
	var last, seek int64
	ended := false
	for i, event := range t.Events {
		if len(event) != 3 {
			return summary{}, nil, fmt.Errorf("invalid event tuple %d", i)
		}
		elapsed, ok := event[0].(float64)
		kind, isString := event[1].(string)
		position, isNumber := event[2].(float64)
		if !ok || elapsed != math.Trunc(elapsed) || elapsed < float64(last) || elapsed > math.MaxInt32 ||
			!isString || kind == "" || !isNumber || position != math.Trunc(position) || position < 0 || ended {
			return summary{}, nil, fmt.Errorf("invalid event %d", i)
		}
		at := int64(elapsed)
		last = at
		switch kind {
		case "frame":
			if s.FirstFrameMS == nil && seek == 0 && at < 6000 {
				s.FirstFrameMS = &at
			}
		case "seek":
			if seek != 0 || at < 6000 {
				return summary{}, nil, fmt.Errorf("unexpected seek at %d ms", at)
			}
			seek = at
		case "state-3":
			// Media3 READY at the requested 48 s position, not a resumed
			// playback callback or an unrelated subsequent drag.
			if seek > 0 && at < frameStartMS && s.SeekReadyMS == nil && math.Abs(position-48000) <= 100 {
				elapsed := at - seek
				s.SeekReadyMS = &elapsed
			}
		case "drag":
			if at >= frameStartMS && at < frameEndMS {
				s.Drags++
			}
		case "seek-applied":
			if at >= frameStartMS && at < frameEndMS && s.Drags > s.DragSeeks {
				s.DragSeeks++
			}
		case "end":
			ended = true
		default:
			if strings.HasPrefix(kind, "error-") {
				s.Errors++
			}
		}
	}
	if !ended || last < frameEndMS {
		return summary{}, nil, errors.New("missing end of measurement")
	}
	return s, times, nil
}

// Ignore any previously calculated Summary when reading saved results.
func (s *sample) recalculate() ([]int64, error) {
	s.Summary = summary{}
	for _, req := range s.Requests {
		if req.Interrupted {
			s.Summary.Interruptions++
		}
		if req.Offline {
			s.Summary.OutageResponses++
		}
	}
	if s.Error != "" {
		return nil, nil
	}
	if s.Trace.Package != prefix+s.Version || len(s.Requests) == 0 {
		return nil, errors.New("wrong APK or missing HTTP requests")
	}
	summary, times, err := summarize(s.Trace)
	if err != nil {
		return nil, err
	}
	summary.Interruptions = s.Summary.Interruptions
	summary.OutageResponses = s.Summary.OutageResponses
	s.Summary = summary
	return times, nil
}

func (m summary) complete() bool {
	return m.FirstFrameMS != nil && m.SeekReadyMS != nil && m.Frames > 0 && m.DragSeeks > 0
}

func report(w io.Writer, samples []sample) error {
	if len(samples) == 0 {
		return errors.New("empty results")
	}
	fmt.Fprintln(w, "UI window [18000, 27000) ms. Success requires first frame, seek READY, UI frames and an applied drag.")
	fmt.Fprintln(w, "Nearest rank in ms. First/seek use available runs. UI P95 pools individual frames.")
	for _, v := range []string{"before", "after"} {
		var first, seek, frames []int64
		var success, budget, over, errorsSeen, interruptions, offline, missing, drags, applied int
		rounds := map[int]bool{}
		for i := range samples {
			s := &samples[i]
			if s.Version != "before" && s.Version != "after" {
				return fmt.Errorf("unknown version %q", s.Version)
			}
			if s.Version != v {
				continue
			}
			if s.Round < 1 || rounds[s.Round] {
				return fmt.Errorf("invalid or duplicate %s round %d", v, s.Round)
			}
			rounds[s.Round] = true
			times, err := s.recalculate()
			if err != nil {
				return fmt.Errorf("%s round %d: %w", v, s.Round, err)
			}
			m := s.Summary
			if m.FirstFrameMS != nil {
				first = append(first, *m.FirstFrameMS)
			}
			if m.SeekReadyMS != nil {
				seek = append(seek, *m.SeekReadyMS)
			}
			frames = append(frames, times...)
			drags += m.Drags
			applied += m.DragSeeks
			if m.complete() {
				success++
			}
			budget += m.WithBudget
			over += m.OverBudget
			missing += s.Trace.Missing
			errorsSeen += m.Errors
			interruptions += m.Interruptions
			offline += m.OutageResponses
		}
		if len(rounds) == 0 {
			continue
		}
		stats := func(a []int64) string {
			if len(a) == 0 {
				return "n/a (0)"
			}
			sort.Slice(a, func(i, j int) bool { return a[i] < a[j] })
			return fmt.Sprintf("%d/%d (%d)", percentile(a, .50), percentile(a, .95), len(a))
		}
		ui, ratio := "n/a", "n/a"
		if len(frames) > 0 {
			sort.Slice(frames, func(i, j int) bool { return frames[i] < frames[j] })
			ui = fmt.Sprintf("%.3f", millis(percentile(frames, .95)))
		}
		if budget > 0 {
			ratio = fmt.Sprintf("%.2f%% (%d/%d)", 100*float64(over)/float64(budget), over, budget)
		}
		fmt.Fprintf(w, "%s  success=%d/%d  first P50/P95=%s  seek P50/P95=%s\n  UI P95=%s (%d frames)  over budget=%s  missing callbacks=%d\n  applied drags=%d/%d  player errors=%d  interrupted streams=%d  requests during outage=%d\n", v, success, len(rounds), stats(first), stats(seek), ui, len(frames), ratio, missing, applied, drags, errorsSeen, interruptions, offline)
	}
	return nil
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

func measure(ctx context.Context, d device, l *link, version string, round int) (s sample, err error) {
	pkg := prefix + version
	s = sample{Version: version, Round: round}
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
		return d.call("shell", "run-as", pkg, "sh", "-c", "'if [ -f files/frames.json ]; then cat files/frames.json; fi'")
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
	msg, err := d.call("shell", "am", "start", "-W", "-n", pkg+component)
	if err != nil {
		return s, err
	}
	if strings.Contains(msg, "Error") {
		return s, errors.New(msg)
	}
	defer d.call("shell", "am", "force-stop", pkg)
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

func run(ctx context.Context, d device, rounds int) error {
	for _, ver := range []string{"before", "after"} {
		if packages, err := d.call("shell", "pm", "list", "packages", prefix+ver); err != nil || packages != "" {
			return fmt.Errorf("cannot confirm %s is unused - refusing to overwrite", prefix+ver)
		}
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
		msg, err := d.call("install", "-t", ver+".apk")
		if err != nil {
			return err
		}
		if !strings.Contains(msg, "Success") {
			return errors.New(msg)
		}
		defer func(pkg string) {
			if output, err := d.call("uninstall", pkg); err != nil || !strings.Contains(output, "Success") {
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
	return report(os.Stdout, samples)
}

func main() {
	serial := flag.String("serial", os.Getenv("ANDROID_SERIAL"), "authorized ADB device")
	rounds := flag.Int("rounds", 3, "alternating pairs")
	input := flag.String("analyze", "", "recalculate an existing results JSON without ADB")
	flag.Parse()
	if flag.NArg() != 0 {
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
	for _, name := range []string{"movie.mp4", "before.apk", "after.apk"} {
		if fi, err := os.Lstat(name); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
			fmt.Fprintln(os.Stderr, "Expected a non-empty regular file:", name)
			os.Exit(1)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	d, err := connect(*serial)
	if err == nil {
		err = run(ctx, d, *rounds)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
