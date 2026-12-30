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
		if w.Code != tc.status || w.Header().Get("Content-Range") != tc.contentRange || tc.status == 206 && w.Body.String() != tc.body {
			t.Fatalf("%s got %d, %s, %q", tc.header, w.Code, w.Header(), w.Body.String())
		}
	}
	if l.requests[0].Bytes != 3 || l.requests[0].Range != "bytes=3-5" {
		t.Fatal(l.requests)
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
	script := "#!/bin/sh\necho \"$*\" >> \"$CALL_LOG\"\ncase $1 in\n install) case $* in *after.apk*) exit 2;; esac; echo Success;;\n uninstall) echo Success;;\nesac\n"
	if err := os.WriteFile(adb, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if run(context.Background(), device{adb: adb}, 1) == nil {
		t.Fatal("second install failure ignored")
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(b)
	if !strings.Contains(calls, "uninstall "+prefix+"before") || strings.Contains(calls, "uninstall "+prefix+"after") || !strings.Contains(calls, "reverse --remove "+port) {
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
 run-as) shift 3; exec sh -c "$*";;
 am) echo "$3" >> lifecycle;;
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
	s, err := measure(ctx, device{adb: adb}, &link{}, "before", 1)
	if !errors.Is(err, context.Canceled) || s.Error == "" {
		t.Fatalf("interruption missing: %+v, %v", s, err)
	}
	b, err := os.ReadFile(log)
	if err != nil || string(b) != "start\nforce-stop\n" {
		t.Fatalf("lifecycle: %q %v", b, err)
	}
}
