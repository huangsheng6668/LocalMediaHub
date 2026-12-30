package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const target = "/api/v1/media/stream?path=movie.mp4"

func TestFixtureRanges(t *testing.T) {
	l := link{path: filepath.Join(t.TempDir(), "clip")}
	if err := os.WriteFile(l.path, []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		header             string
		status             int
		contentRange, body string
	}{
		{"bytes=3-5", 206, "bytes 3-5/10", "345"},
		{"bytes=-2", 206, "bytes 8-9/10", "89"},
		{"bytes=10-", 416, "bytes */10", ""},
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Range", tc.header)
		w := httptest.NewRecorder()
		l.ServeHTTP(w, req)
		if tc.status == 206 && (w.Header().Get("Last-Modified") != "Tue, 14 Nov 2023 22:13:20 GMT" || w.Header().Get("Cache-Control") != "") {
			t.Fatalf("unexpected metadata for Range request: %v", w.Header())
		}
		if w.Code != tc.status || w.Header().Get("Content-Range") != tc.contentRange || tc.status == 206 && w.Body.String() != tc.body {
			t.Fatalf("%s got %d, %s, %q", tc.header, w.Code, w.Header(), w.Body.String())
		}
	}
	if l.requests[0].Bytes != 3 || l.requests[0].Range != "bytes=3-5" {
		t.Fatal(l.requests)
	}
}

type inspectWriter struct {
	*httptest.ResponseRecorder
	check func()
}

func (w inspectWriter) Write(p []byte) (int, error) {
	w.check()
	return w.ResponseRecorder.Write(p)
}

func TestInFlightBytesReportedWithoutSettlingOrCrossingRounds(t *testing.T) {
	l := link{path: filepath.Join(t.TempDir(), "clip")}
	if err := os.WriteFile(l.path, make([]byte, 2*16384), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	w := inspectWriter{httptest.NewRecorder(), func() {
		calls++
		if calls == 2 {
			if got := l.requests[0]; got.Bytes != 16384 || got.EndMS != 0 {
				t.Fatal(got)
			}
			l.reset() // old request finishes after the next round starts
		}
	}}
	l.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	if calls != 2 || len(l.requests) != 0 {
		t.Fatal(calls, l.requests)
	}
}

func TestRejectOtherPathsBeforeStartingClock(t *testing.T) {
	l := link{}
	for _, url := range []string{"/api/v1/media/stream?path=..%2Fsecrets", target + "&path=other", "/not-media?path=movie.mp4", "/api/v1/media/stream"} {
		w := httptest.NewRecorder()
		l.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
		if w.Code != 404 || len(l.requests) != 0 || !l.epoch.IsZero() {
			t.Fatal(url)
		}
	}
}

func TestInjectedDisconnectIsRecorded(t *testing.T) {
	l := link{path: filepath.Join(t.TempDir(), "clip")}
	if err := os.WriteFile(l.path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	l.epoch = time.Now().Add(-10900 * time.Millisecond)
	func() {
		defer func() {
			if recover() != http.ErrAbortHandler {
				t.Fatal("connection not interrupted")
			}
		}()
		l.ServeHTTP(httptest.NewRecorder(), req)
	}()
	if !l.requests[0].Interrupted || l.requests[0].Offline || l.requests[0].EndMS < 11000 {
		t.Fatal(l.requests)
	}
	l.reset()
	l.epoch = time.Now().Add(-12 * time.Second)
	w := httptest.NewRecorder()
	l.ServeHTTP(w, req)
	if w.Code != 503 || l.requests[0].Interrupted || !l.requests[0].Offline {
		t.Fatal(l.requests)
	}
}

func fixture(v string) sample {
	return sample{Version: v, Round: 1, Requests: []request{{Interrupted: true}, {Offline: true}},
		Trace: trace{Package: prefix + v, RefreshHz: 60,
			Frames: [][]int64{{17999, 99999999, 0}, {18000, 10000000, 10000000}, {22000, 0, -1}, {26999, 17000499, -1}, {27000, 99999999, -1}},
			Events: [][]any{{675.0, "frame", 0.0}, {6090.0, "seek", 4540.0}, {6450.0, "state-3", 72000.0}, {6700.0, "state-3", 48000.0}, {13200.0, "playing", 51300.0}, {18000.0, "drag", 56000.0}, {18490.0, "seek-applied", 40000.0}, {29000.0, "end", 0.0}}}}
}

func TestWindowAndNearestRank(t *testing.T) {
	s := fixture("before")
	f, err := s.recalculate()
	if err != nil {
		t.Fatal(err)
	}
	m := s.Summary
	if len(f) != 2 || m.Frames != 2 || m.OverBudget != 1 || m.P50MS != 10 || m.P95MS != 17 || m.WithBudget != 2 ||
		m.FirstFrameMS == nil || *m.FirstFrameMS != 675 || m.SeekReadyMS == nil || *m.SeekReadyMS != 610 {
		t.Fatal(m)
	}
	a := make([]int64, 20)
	for i := range a {
		a[i] = int64(i + 1)
	}
	if percentile(a, .95) != 19 || percentile(a, .99) != 20 || percentile(nil, .5) != 0 {
		t.Fatal("incorrect percentile")
	}
}

func TestRejectMalformedEvents(t *testing.T) {
	for _, bad := range [][]any{{nil, "frame", 0.0}, {1000.0, "frame"}, {-1.0, "frame", 0.0}, {0.5, "frame", 0.0}, {6500.0, "state-3", "48000"}, {12000.0, "frame", 0.0}} {
		s := fixture("after")
		s.Trace.Events[0] = bad
		if _, err := s.recalculate(); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestPlaybackEventsAreNotSubstitutes(t *testing.T) {
	s := fixture("before")
	s.Trace.Events = [][]any{{6000.0, "seek", 0.0}, {6200.0, "frame", 48000.0}, {14000.0, "playing", 48000.0}, {18000.0, "state-3", 48000.0}, {29000.0, "end", 0.0}}
	if _, err := s.recalculate(); err != nil || s.Summary.FirstFrameMS != nil || s.Summary.SeekReadyMS != nil {
		t.Fatal(s.Summary, err)
	}
}

func TestOfflineAnalysisRecomputesPartialRun(t *testing.T) {
	a, b := fixture("before"), fixture("after")
	a.Summary.Frames = 999
	b.Trace.Frames = nil
	failed := sample{Version: "before", Round: 2, Error: "disconnected"}
	path := filepath.Join(t.TempDir(), "raw.json")
	data, err := json.Marshal([]sample{a, b, failed})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = analyze(path, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"before  success=1/2", "after  success=0/1", "UI P95=17.000 (2 frames)", "50.00% (1/2)", "interrupted streams=1", "applied drags=1/1", "UI P95=n/a"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
	if report(io.Discard, []sample{a, a}) == nil {
		t.Fatal("duplicate round accepted")
	}
}

func TestFailedInstallCleansOnlySuccessfulInstalls(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake adb uses a shell script")
	}
	dir := t.TempDir()
	adb := filepath.Join(dir, "adb")
	log := filepath.Join(dir, "calls")
	t.Setenv("CALL_LOG", log)
	script := `#!/bin/sh
echo "$*" >> "$CALL_LOG"
case "$*" in
 "shell am get-current-user") echo 10;;
 "shell getprop ro.build.version.sdk") echo 36;;
 "shell pm list packages -u --user 10 com.juziss.localmediahub.measure.") exit 0;;
 "install -t -R --user 10 before.apk") printf 'Performing Streamed Install\r\nSuccess\r\n';;
 "install -t -R --user 10 after.apk") echo 'Failure [INSTALL_FAILED_ALREADY_EXISTS]' >&2; exit 2;;
 uninstall*|reverse*) echo Success;;
 *) exit 3;;
esac
`
	if err := os.WriteFile(adb, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), device{adb: adb}, 1, false); err == nil || !strings.Contains(err.Error(), "INSTALL_FAILED_ALREADY_EXISTS") {
		t.Fatalf("second install failure lost: %v", err)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(b)
	if !strings.Contains(calls, "uninstall --user 10 "+prefix+"before") || strings.Count(calls, "uninstall ") != 1 || strings.Count(calls, "\ninstall ") != 2 || !strings.Contains(calls, "reverse --remove "+port) {
		t.Fatal(calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(wait(ctx, time.Minute), context.Canceled) {
		t.Fatal("wait ignored cancellation")
	}
}

func TestFirstRunAndCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake adb uses a shell script")
	}
	dir := t.TempDir()
	adb := filepath.Join(dir, "adb")
	t.Setenv("MOCK_DATA", dir)
	// Simulate adb joining the shell command arguments, without a files folder.
	script := `#!/bin/sh
cd "$MOCK_DATA" || exit 1
case "$2" in
 run-as) [ "$4 $5" = "--user 10" ] || exit 3; shift 5; exec sh -c "$*";;
 am) [ "$4 $5" = "--user 10" ] || exit 3; echo "$3" >> lifecycle;;
esac
`
	if err := os.WriteFile(adb, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	log := filepath.Join(dir, "lifecycle")
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(log); err == nil {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	s, err := measure(ctx, testDevice{device: device{adb: adb}, user: "10", sdk: 36}, &link{}, "before", 1)
	if !errors.Is(err, context.Canceled) || s.Error == "" {
		t.Fatalf("interruption missing: %+v, %v", s, err)
	}
	b, err := os.ReadFile(log)
	if err != nil || string(b) != "start\nforce-stop\n" {
		t.Fatalf("lifecycle: %q %v", b, err)
	}
}

// Both callbacks and frame timestamps are relative to preparation on the
// device. The independent request trace deliberately has different timings.
func gestureFixture(version string) sample {
	s := fixture(version)
	s.Requests = []request{
		{TimeMS: 0, Interrupted: true}, {TimeMS: 12000, Offline: true},
		{TimeMS: 13000, Range: "bytes=100-"},
		{TimeMS: 13900, Range: "bytes=300-", ClientClosed: true},
		{TimeMS: 14600, Range: "bytes=200-"}, {TimeMS: 14800, Range: "bytes=300-"},
	}
	s.Trace.Frames = nil
	s.Trace.Events = s.Trace.Events[:5]
	from, to := 56000.0, 40000.0
	for i := int64(0); i < 10; i++ {
		start := 18000 + i*900
		at := float64(start)
		s.Trace.Events = append(s.Trace.Events, []any{at, "drag", from},
			[]any{at + 480, "drag-up", from, to}, []any{at + 495, "seek-applied", to + 30})
		s.Trace.Frames = append(s.Trace.Frames,
			[]int64{start + 239, 50000000, 30000000},
			[]int64{start + 240, 12000000, 12000000},
			[]int64{start + 399, 24000000, 18000000},
			[]int64{start + 400, 64000000, 30000000})
		from, to = to, from
	}
	return s
}

func TestLastGestureAndSpike(t *testing.T) {
	s := gestureFixture("after")
	s.Trace.Events = append(s.Trace.Events, []any{26599.0, "state-2", 56030.0}, []any{26600.0, "stopped", 56030.0},
		[]any{26610.0, "frame", 40030.0}, // stale position
		[]any{27000.0, "frame", 56030.0}, []any{27100.0, "state-3", 56031.0},
		[]any{27125.0, "playing", 56056.0}, []any{29000.0, "end", 57931.0})
	if _, err := s.recalculate(); err != nil {
		t.Fatal(err)
	}
	m := s.Summary
	if !m.complete() || !m.recovered() || m.ContinuousPlaying || m.TargetHits != 10 || len(m.CommitMS) != 10 ||
		*m.LastCommitMS != 15 || *m.FromRelease.FrameMS != 420 || *m.FromRelease.ReadyMS != 520 ||
		*m.FromRelease.PlayingMS != 545 || *m.FromApplied.FrameMS != 405 || *m.FromApplied.ReadyMS != 505 || *m.FromApplied.PlayingMS != 530 {
		t.Fatalf("unexpected playback summary %+v", m)
	}
	if m.Frames != 40 || m.MaxMS != 64 || m.Spike.Frames != 20 || m.Spike.OverBudget != 10 || m.Spike.P95MS != 24 || m.Spike.P99MS != 24 || m.Spike.MaxMS != 24 {
		t.Fatalf("unexpected frame window %+v", m.Spike)
	}
	if m.ClientClosed != 1 || *m.LaterRanges != 3 || *m.RepeatedRanges != 1 {
		t.Fatal("wrong host request accounting")
	}
}

func TestNoSyntheticRecoveryTimes(t *testing.T) {
	for _, tc := range []struct {
		kind       string
		event      []any
		end        float64
		continuous bool
	}{
		{"playing without interruption", []any{26700.0, "frame", 56135.0}, 58435, true},
		{"position did not advance", []any{26700.0, "frame", 56030.0}, 56030, false},
		{"still buffering", []any{26700.0, "state-2", 56030.0}, 56030, false},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			s := gestureFixture("before")
			s.Trace.Events = append(s.Trace.Events, tc.event, []any{29000.0, "end", tc.end})
			if _, err := s.recalculate(); err != nil {
				t.Fatal(err)
			}
			m := s.Summary
			if m.ContinuousPlaying != tc.continuous || m.recovered() != tc.continuous || m.FromRelease.ReadyMS != nil || m.FromApplied.PlayingMS != nil {
				t.Fatal("state inferred as event")
			}
		})
	}
}

func TestRejectMismatchedAndIncompleteFinalGesture(t *testing.T) {
	for _, invalid := range []string{"wrong target", "no submit", "no release", "extra seek", "bad tuple"} {
		t.Run(invalid, func(t *testing.T) {
			s := gestureFixture("after")
			e := s.Trace.Events
			switch invalid {
			case "wrong target":
				e[len(e)-1][2] = 56101.0
			case "no submit":
				e = e[:len(e)-1]
			case "no release":
				e = append(e[:len(e)-2], e[len(e)-1])
			case "extra seek":
				e = append(e, e[len(e)-1])
			case "bad tuple":
				e[len(e)-2][3] = nil
			}
			s.Trace.Events = append(e, []any{27000.0, "playing", 56030.0}, []any{29000.0, "end", 58030.0})
			_, err := s.recalculate()
			if (err != nil) != (invalid == "bad tuple") || s.Summary.complete() || s.Summary.FromApplied.PlayingMS != nil || s.Summary.LastCommitMS != nil {
				t.Fatalf("invalid gesture accepted: %v", err)
			}
		})
	}
}

func TestMatchedRoundsAndLegacyEvents(t *testing.T) {
	a, b := gestureFixture("before"), gestureFixture("after")
	a.Trace.Events = append(a.Trace.Events, []any{27100.0, "playing", 56030.0}, []any{29000.0, "end", 57930.0})
	b.Trace.Events = append(b.Trace.Events, []any{29000.0, "end", 58435.0})
	failed := sample{Version: "after", Round: 2, Error: "disconnected", Requests: a.Requests}
	var out bytes.Buffer
	if err := report(&out, []sample{a, b, failed}); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{"ten gestures: 1", "last release->commit 15/15 (1) 15/15 (1) 15/15 (1)", "commit->playing 505/505 (1) n/a (0) n/a (0)", "host later Ranges 3/3 (1) 3/3 (1) 3/3 (1)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	old := fixture("before")
	old.Trace.Events = append(old.Trace.Events[:7], []any{19490.0, "playing", 40000.0}, []any{29000.0, "end", 49000.0})
	if _, err := old.recalculate(); err != nil || old.Summary.LastCommitMS != nil || old.Summary.FromRelease.PlayingMS != nil || *old.Summary.FromApplied.PlayingMS != 1000 {
		t.Fatal("legacy data lost or synthesized")
	}
}

func TestChineseBriefUsesOnlyMatchedObservations(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "results-123.json")
	var records []sample
	for round := 1; round <= 3; round++ {
		for _, v := range []string{"before", "after"} {
			s := gestureFixture(v)
			s.Comparison, s.Round = "r5-r6", round
			if v == "after" {
				s.Trace.Events[0][0] = 610.0
				switch round {
				case 1: // Buffer hit, no state callbacks.
				case 2:
					s.Trace.Events = append(s.Trace.Events, []any{26700.0, "error-2001", 56030.0})
				case 3:
					s.Trace.Events = s.Trace.Events[:len(s.Trace.Events)-3]
				}
			} else {
				s.Trace.Events = append(s.Trace.Events, []any{26700.0, "state-2", 56030.0}, []any{26705.0, "stopped", 56030.0},
					[]any{27000.0, "state-3", 56030.0}, []any{27005.0, "playing", 56035.0})
			}
			s.Trace.Events = append(s.Trace.Events, []any{29000.0, "end", 58435.0})
			records = append(records, s)
		}
	}
	if err := finishReport(io.Discard, output, records); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "results-123.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"有效配对 1 / 3 组", "| 第六轮 | 3 | 2 | 1 | 1 |", "| 起播首帧 | 1 | 675 | 610 | -65 |",
		"| 松手到提交 | 1 | 15 | 15 |", "| 松手到播放 | 0 | — | — | — |", "| 恢复后新增 Range（次） | 1 | 3 | 3 |", "| 尖峰 | 第六轮 | 20 | 24.000 |", "10/20（50.00%）"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Fatalf("missing %q in %s", want, data)
		}
	}
}

func TestBriefRequiresKitIDAndHandlesNoPairs(t *testing.T) {
	s := fixture("before")
	var out bytes.Buffer
	if err := printResults(io.Discard, []sample{s}, &out); err == nil || out.Len() != 0 {
		t.Fatal("unmarked archive labeled with new versions")
	}
	s.Comparison = comparisonID
	if err := printResults(io.Discard, []sample{s}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "没有有效配对") || !strings.Contains(out.String(), "| 起播首帧 | 0 | — | — | — |") {
		t.Fatal(out.String())
	}
}

func TestFollowupReportAndFrameTrace(t *testing.T) {
	var records []sample
	for _, v := range []string{"before", "after"} {
		s := gestureFixture(v)
		s.Comparison = "r6-followup"
		// Gesture one only recovers after the second ACTION_DOWN. Multiple
		// playing events within that window must still count as one recovery.
		e := s.Trace.Events
		events := append([][]any{}, e[:8]...)
		events = append(events, []any{18500.0, "state-2", 40030.0}, []any{18501.0, "stopped", 40030.0}, e[8],
			[]any{18918.0, "state-3", 40030.0}, []any{18920.0, "playing", 40030.0}, []any{18921.0, "playing", 40031.0})
		events = append(events, e[9:]...)
		s.Trace.Events = append(events, []any{29000.0, "end", 58435.0})
		for _, at := range []int64{18799, 18800, 18949, 18950} {
			s.Trace.Frames = append(s.Trace.Frames, []int64{at, 20000000, 16666667})
		}
		for range s.Trace.Frames {
			s.Trace.FrameStages = append(s.Trace.FrameStages, []int64{101, 202, 303, -1})
		}
		s.Trace.DragHz = []float64{90, 90, 90, 60, 60, 30, 30, 30, 30, 30}
		records = append(records, s)
	}
	data, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []sample
	if err = json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	var md bytes.Buffer
	if err = printResults(io.Discard, decoded, &md); err != nil {
		t.Fatal(err)
	}
	for _, s := range decoded {
		if s.Trace.FrameStages[0][3] != -1 || len(s.Trace.DragHz) != 10 || s.Summary.BufferWindow.Frames != 2 ||
			s.Summary.GestureRecoveries != 2 || s.Summary.GestureContinuous != 1 || !s.Summary.ContinuousPlaying {
			t.Fatalf("trace or gesture attribution lost for %s", s.Version)
		}
	}
	for _, want := range []string{"| 1.6.4 | 2 / 10 | 1 | 30.0–90.0 |", "| 缓冲 | 1.6.5 | 2 |", "下一次松手前", "刷新率仅为采样时刻的快照", "1.6.5 减 1.6.4"} {
		if !strings.Contains(md.String(), want) {
			t.Fatalf("missing %q in %s", want, md.String())
		}
	}
	if strings.Contains(md.String(), "第五轮") {
		t.Fatal("wrong kit label")
	}
}

func TestIncompleteStageRecordsRejected(t *testing.T) {
	s := fixture("before")
	s.Trace.FrameStages = [][]int64{{1, 2, 3, -1}}
	if _, err := s.recalculate(); err == nil {
		t.Fatal("unmatched frame stages")
	}
	s.Trace.FrameStages = make([][]int64, len(s.Trace.Frames))
	if _, err := s.recalculate(); err == nil {
		t.Fatal("incomplete stage tuple")
	}
}

func TestRecoveryKitBadgeAndWriteSnapshots(t *testing.T) {
	var records []sample
	for _, v := range []string{"before", "after"} {
		s := gestureFixture(v)
		s.Comparison = "r6-recovery"
		s.Trace.BadgeDrawMS = []int64{501, 18000, 26999, 27000}
		if v == "after" {
			s.Trace.BadgeDrawMS = []int64{}
		}
		s.Trace.SourceReads = [][]int64{{79, 0, 25712, 1200}, {19422, 4567, 0, 789}}
		s.Requests[2].Bytes = 600000 // first resume request is excluded
		s.Requests[3].Bytes, s.Requests[3].EndMS = 120, 14000
		s.Requests[4].Bytes, s.Requests[4].EndMS = 100, 14800
		s.Requests[5].Bytes = 40 // still open
		s.Trace.Events = append(s.Trace.Events, []any{29000.0, "end", 58435.0})
		records = append(records, s)
	}
	data, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"badgeDrawMS":[]`)) {
		t.Fatal("measured zero dropped")
	}
	var decoded []sample
	if err = json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	var md bytes.Buffer
	if err = printResults(io.Discard, decoded, &md); err != nil {
		t.Fatal(err)
	}
	if got := decoded[0].Trace.SourceReads; len(got) != 2 || got[1][3] != 789 {
		t.Fatal(got)
	}
	for _, want := range []string{"1.6.6 减 1.6.5", "| 缓冲提示实际出现（全程，次） | 1 | 4 | 0 |", "| 其中交互窗口内（次） | 1 | 2 | 0 |", "| 续传后已写出（字节） | 1 | 260 | 260 |", "| 其中未结束请求（条） | 1 | 1 | 1 |", "| 10 | 1/1（100.0%） | 1 | — |"} {
		if !strings.Contains(md.String(), want) {
			t.Fatalf("missing %s in %s", want, md.String())
		}
	}
	old := records[0]
	old.Comparison = "r5-r6"
	old.Trace.BadgeDrawMS = nil
	if _, err = old.recalculate(); err != nil || old.Summary.BadgeDraws != nil || old.Summary.LaterBytes != nil {
		t.Fatal("old trace missing data treated as zero", err)
	}
}

func TestRecoveryRowsKeepMissingAndContinuousSeparate(t *testing.T) {
	var pairs [][2]*summary
	for _, ms := range []int64{596, 577, 586} {
		a := summary{Gestures: []gestureResult{{}, {Continuous: true}}}
		b := summary{Gestures: []gestureResult{{}, {PlayingMS: &ms}}}
		pairs = append(pairs, [2]*summary{&a, &b})
	}
	var out bytes.Buffer
	versions, _ := versionNames("r6-recovery")
	writeGestureTable(&out, pairs, versions)
	for _, want := range []string{"| 1 | 0/3（0.0%） | 0 | — | 0/3（0.0%） | 0 | — |", "| 2 | 3/3（100.0%） | 3 | — | 3/3（100.0%） | 0 | 586（3） |"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
	out.Reset()
	writeGestureTable(&out, [][2]*summary{{{}, {}}}, versions)
	if out.Len() != 0 {
		t.Fatal("unobserved releases printed")
	}
}

func TestInterruptionSpansGesturesAndCountsOnlyClosedInteractiveSources(t *testing.T) {
	s := gestureFixture("before")
	s.Trace.SourceReads = [][]int64{{6000, 70, 150, 0}, {18000, 200, 1200, 32}, {19500, 80, 0, 2000}, {27000, 90, 500, 0}}
	var events [][]any
	for _, event := range s.Trace.Events {
		events = append(events, event)
		switch event[0].(float64) {
		case 18495:
			events = append(events, []any{18500.0, "state-2", 40030.0})
		case 19395:
			events = append(events, []any{19400.0, "state-3", 56030.0})
		}
	}
	s.Trace.Events = append(events, []any{26596.0, "state-2", 56030.0}, []any{27100.0, "state-3", 56030.0},
		[]any{27125.0, "playing", 56056.0}, []any{29000.0, "end", 57931.0})
	m, err := summarize(s.Trace)
	if err != nil || m.FirstBufferMS == nil || *m.FirstBufferMS != 900 || *m.BufferSumMS != 1404 ||
		*m.ClosedSources != 2 || *m.NetworkBytes != 1200 || *m.ReplayBytes != 2032 {
		t.Fatal(m, err)
	}
	s.Trace.SourceReads = [][]int64{{6000, 20}}
	if _, err = summarize(s.Trace); err == nil {
		t.Fatal("incomplete source record accepted")
	}
}
