package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRoundReportPairsBytesAndKeepsGestureOrder(t *testing.T) {
	var samples []sample
	for _, round := range []int{8, 2, 1} {
		for _, version := range []string{"after", "before"} {
			s := gestureFixture(version)
			s.Comparison, s.Round = "r6-reuse", round
			network, replay := int64(10), int64(0)
			if round == 8 {
				network, replay = 0, 90
			} else if round == 1 {
				network = 0
			}
			if version == "after" {
				network, replay = 0, 100
				if round == 8 {
					network, replay = 40, 60
					events := s.Trace.Events
					s.Trace.Events = nil
					n := 0
					for _, e := range events {
						s.Trace.Events = append(s.Trace.Events, e)
						if e[1] == "drag-up" {
							n++
						}
						if e[1] == "seek-applied" && n > 0 && n < 10 {
							at := e[0].(float64) + float64(n)
							s.Trace.Events = append(s.Trace.Events, []any{at, "playing", e[2]})
						}
					}
				}
			}
			s.Trace.SourceReads = [][]int64{{18000, 0, network, replay}, {27000, 0, 777, 0}}
			s.Trace.Events = append(s.Trace.Events, []any{26599.0, "state-2", 56030.0},
				[]any{27100.0, "state-3", 56030.0}, []any{27110.0, "playing", 56040.0},
				[]any{29000.0, "end", 58435.0})
			samples = append(samples, s)
		}
	}
	var cli, md bytes.Buffer
	if err := printResults(&cli, samples, &md); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{cli.String(), md.String()} {
		previous := -1
		for _, want := range []string{
			"| #2 | #6 | #7 | #8 | #9 | #10 |",
			"| 1 | 1.6.6 | — | — | — | — | — | 530 | 501 | — |",
			"| 2 | 1.6.6 | — | — | — | — | — | 530 | 501 | 0.00% |",
			"| 8 | 1.6.7 | 17 | 21 | 22 | 23 | 24 | 530 | 501 | 60.00% |",
			"2 组汇总字节，1.6.6 复用率为 90.00%，1.6.7 为 80.00%",
		} {
			if at := strings.Index(out, want); at <= previous {
				t.Fatalf("missing or unordered %q in %s", want, out)
			} else {
				previous = at
			}
		}
		if strings.Contains(out, "首个 UI 回调") {
			t.Fatal("generated badge results for an older probe")
		}
	}
}

func TestBadgeProxyBoundariesAndLostCallbacks(t *testing.T) {
	var samples []sample
	for _, version := range []string{"before", "after"} {
		s := gestureFixture(version)
		s.Round, s.Comparison = 1, "r6-recovery"
		s.Trace.BadgeDrawMS = []int64{17999, 18000, 18240, 18250, 18399, 26999, 27000}
		// Two draws before the same callback must not both claim it.
		// A missing deadline must not get the refresh-rate fallback.
		s.Trace.Frames[0][2] = -1
		s.Trace.Frames = append(s.Trace.Frames, []int64{27000, 100000, 100})
		s.Trace.Events = append(s.Trace.Events, []any{29000.0, "end", 58435.0})
		if version == "after" {
			s.Trace.Missing = 2
		}
		samples = append(samples, s)
	}
	var cli, md bytes.Buffer
	if err := printResults(&cli, samples, &md); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{cli.String(), md.String()} {
		for _, want := range []string{"| 1 | 1.6.5 | 3/5 | 50.000、12.000、24.000 | 1/2 |",
			"| 1 | 1.6.6 | 跳过（全程漏记 2 次） | — | — |", "持续 | 0 | — |"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in %s", want, out)
			}
		}
	}
}

func TestRangeDiagnosticsOnlyIncludeMatchedInteractiveCloses(t *testing.T) {
	tr := trace{RangeEvents: [][]int64{
		{17999, 17, 1, -3, 1}, {18026, 17, 1, -4, 1},
		{18481, 17, 1, -3, 1}, {18583, 17, 1, -4, 1},
		{18585, 23, 1, 0, 0}, {19000, 23, 1, -1, 0},
		{19100, 23, 1, -3, 1}, {19102, 24, 1, -4, 1},
		{26999, 94, 2, -3, 0}, {27001, 94, 2, -4, 0}, {27123, 95, 2, -1, 1},
	}}
	d := describeRound(1, tr)
	if !d.diagnostics || len(d.closes) != 2 || d.closes[0] != 102 || d.closes[1] != 2 || d.interruptions != 1 {
		t.Fatalf("unexpected range diagnostics %+v", d)
	}
}
