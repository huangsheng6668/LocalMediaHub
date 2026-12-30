package main

import (
	"bytes"
	"io"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestEarlyRecoveryKeepsTheFullReleaseWindow(t *testing.T) {
	var samples []sample
	for _, version := range []string{"before", "after"} {
		s := gestureFixture(version)
		s.Comparison = "r6-early"
		played := 18900.0 // Same timestamp as next press, even if delivered first.
		if version == "after" {
			played--
		}
		var events [][]any
		for _, e := range s.Trace.Events {
			if e[0] == 20700.0 {
				e[2] = 40130.0 // Progress without a callback on the third drag.
			}
			events = append(events, e)
			switch e[0] {
			case 18495.0:
				events = append(events, []any{18500.0, "state-2", 40030.0},
					[]any{18501.0, "stopped", 40030.0}, []any{18504.0, "playing", 56030.0},
					[]any{18895.0, "frame", 40030.0}, []any{18898.0, "state-3", 40030.0},
					[]any{played, "playing", 40030.0})
			case 21195.0:
				events = append(events, []any{21200.0, "state-2", 56030.0}, []any{21323.0, "state-3", 56030.0})
			}
		}
		s.Trace.Events = append(events, []any{29000.0, "end", 58435.0})
		samples = append(samples, s)
	}
	var md bytes.Buffer
	if err := printResults(io.Discard, samples, &md); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| 1 | 1.6.8 | 1 | 420 | 1 | 1 | 0 | 0 | 1 |",
		"| 1 | 1.6.9 | 1 | 420 | 1 | 1 | 1 | 0 | 0 |",
		"| 3 | 1.6.9 | 1 | 420 | 0 | 0 | 1 | 1 | 0 |",
		"| 1 | 1/1（100.0%） | 0 | 420（1） |",
		"| 交互期第二段缓冲 | 1 | 123 | 123 |",
		"| 交互期前两段缓冲合计 | 1 | 521 | 521 |",
	} {
		if !strings.Contains(md.String(), want) {
			t.Fatalf("missing %q in %s", want, md.String())
		}
	}
}

func TestReleaseReadsCountOnlyPreviouslyFetchedBytes(t *testing.T) {
	s := gestureFixture("before")
	s.Trace.Events = append(s.Trace.Events, []any{29000.0, "end", 58435.0})
	s.Trace.SourceReads = [][]int64{
		{9000, 125, 10, 0}, {6000, 100, 20, 10}, // union [110,135)
		{17999, 140, 10, 0}, {18000, 155, 20, 0},
		{18480, 100, 40, 20}, // [120,160) overlaps 15 + 10 bytes
		{18500, 130, 8, 0},   // another 5 bytes on retry
		{19380, 100, 0, 100}, // memory only
	}
	if _, err := s.recalculate(); err != nil {
		t.Fatal(err)
	}
	r := s.Summary.detail.reads
	if !r[0].prior || r[0].reread != 30 || r[1].reread != 0 || s.Summary.FirstTwoBufferMS != nil {
		t.Fatal(r)
	}
	s.Trace.SourceReads = [][]int64{{18480, math.MaxInt64 - 4, 4, 1}}
	if _, err := s.recalculate(); err == nil {
		t.Fatal("overflowing byte range accepted")
	}
}

func TestReleaseFrameBoundaries(t *testing.T) {
	r, halves := releaseFrames(trace{
		Events: [][]any{{18480.0, "drag-up"}, {18500.0, "drag-up"}, {19400.0, "drag-up"}},
		Frames: [][]int64{
			{18479, 99, 1}, {18480, 0, 1}, {18480, 8, 8}, // same ms, valid duration
			{18500, 15, 10}, {18549, 20, -1}, {18550, 99, 1}, {18600, 111, 1},
			{19401, 1, 10}, {19401, 2, 10}, {19402, 99, 10},
			{19499, 3, -1}, {19500, 111, 1},
		},
	})
	if !slices.Equal(r[0].times, []int64{8, 15, 1}) || r[0].OverBudget != 1 || r[0].WithBudget != 3 ||
		!slices.Equal(r[1].times, []int64{20, 2}) || r[1].WithBudget != 1 {
		t.Fatalf("unexpected callbacks %+v", r)
	}
	if !slices.Equal(halves[0].times, []int64{8, 15, 20, 1, 2, 99}) || halves[0].OverBudget != 2 ||
		!slices.Equal(halves[1].times, []int64{99, 3}) || halves[1].WithBudget != 1 {
		t.Fatalf("unexpected windows %+v", halves)
	}
}

func TestReleaseReportSkipsLostPairsAndWrongTargets(t *testing.T) {
	var samples []sample
	for round := 1; round <= 3; round++ {
		for _, version := range []string{"before", "after"} {
			s := gestureFixture(version)
			s.Comparison, s.Round = "r6-reuse", round
			s.Trace.Frames = [][]int64{{18240, 5e6, 10e6}, {18480, 12e6, 10e6}, {18530, 99e6, 1}}
			if version == "after" {
				s.Trace.Frames[2] = []int64{18529, 18e6, -1}
				switch round {
				case 2:
					s.Trace.Missing = 1
				case 3:
					s.Trace.Events[7][2] = 100.0 // wrong target on the first release
				}
			}
			s.Trace.Events = append(s.Trace.Events, []any{29000.0, "end", 58435.0})
			samples = append(samples, s)
		}
	}
	var out bytes.Buffer
	if err := printResults(io.Discard, samples, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| 第 1 个 | 1.6.6 | 1/10 | 12.000 | 12.000 | 12.000 | 12.000 | 1/1（100.00%） |",
		"| 第 2 个 | 1.6.6 | 0/10 | — | — | — | — | — |",
		"| 第 2 个 | 1.6.7 | 1/10 | 18.000 | 18.000 | 18.000 | 18.000 | — |",
		"| [0, 50) | 1.6.7 | 2 | 1/1（100.00%） | 18.000 | 18.000 |",
		"| [50, 100) | 1.6.6 | 1 | 1/1（100.00%） | 99.000 | 99.000 |",
		"| [50, 100) | 1.6.7 | 0 | — | — | — |",
		"| [0, 100) | 1.6.6 | 2 | 2/2（100.00%） | 99.000 | 99.000 |",
		"| 6 | 0 | — | — | — | — | — |",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, out.String())
		}
	}
}

func TestGestureTailsCompareOnlyPairedCallbacks(t *testing.T) {
	var pairs [][2]*summary
	for i := int64(1); i <= 21; i++ {
		a, b := &summary{Gestures: make([]gestureResult, 10)}, &summary{Gestures: make([]gestureResult, 10)}
		before, after := i, int64(15)
		if i == 21 {
			before = 500 // Exclude this unmatched callback even from the old P95.
			b.Gestures[7].Continuous = true
		} else {
			b.Gestures[7].PlayingMS = &after
		}
		a.Gestures[7].PlayingMS = &before
		pairs = append(pairs, [2]*summary{a, b})
	}
	var out bytes.Buffer
	writeGestureTails(&out, pairs, [2]string{"before", "after"})
	if !strings.Contains(out.String(), "| 8 | 20 | 19 | 15 | 14 | 1 | 5 |") {
		t.Fatal(out.String())
	}
}

func TestReleaseReadsExcludeOpenTailAndPairByOrdinal(t *testing.T) {
	var events [][]any
	for i := range 10 {
		events = append(events, []any{18480.0 + 900*float64(i), "drag-up"})
	}
	tr := trace{Events: events, SourceReads: [][]int64{
		{18479, 1, 70, 0}, {18480, 3, 3, 20}, {19379, 20, 4, 0},
		{19380, 7, 0, 8}, {27000, 7, 100, 0},
	}}
	a, b := &summary{}, &summary{}
	a.detail.reads = releaseReads(tr)
	tr.SourceReads = [][]int64{{18495, 6, 0, 21}, {26999, 9, 80, 0}}
	b.detail.reads = releaseReads(tr)
	if a.detail.reads[9].total != 0 || a.detail.reads[1].reused != 8 || b.detail.reads[9].total != 80 {
		t.Fatal("read attributed to the wrong gesture")
	}
	var out bytes.Buffer
	writeReleaseReads(&out, [][2]*summary{{a, b}}, [2]string{"old", "new"})
	for _, want := range []string{"| 1 | 1 | old | 7 | 20 | 1 | — |", "| 1 | 1 | new | 0 | 21 | 0 | — |", "| 2 | 0 | — | — | — | — |", "| 10 | 0 | — | — | — | — |"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
}

func TestOptionalFramePipelineAndEarlyStartChecks(t *testing.T) {
	s := gestureFixture("after")
	s.Trace.Events = append(s.Trace.Events, []any{29000.0, "end", 58435.0})
	s.Trace.EarlyStarts = [][]int64{{20811, 43978, 185000}}
	var events [][]any
	for _, e := range s.Trace.Events {
		events = append(events, e)
		if e[1] == "drag-up" {
			events = append(events, []any{e[0].(float64) + 1, "drag-return", e[2]})
		}
	}
	s.Trace.Events = events
	for range s.Trace.Frames {
		s.Trace.FramePipeline = append(s.Trace.FramePipeline, []int64{0, 1, 2, 3, 4})
	}
	if _, err := s.recalculate(); err != nil {
		t.Fatal(err)
	}
	if s.Summary.MaxDispatchMS == nil || *s.Summary.MaxDispatchMS != 1 || s.Summary.EarlyStartCount == nil || *s.Summary.EarlyStartCount != 1 {
		t.Fatal("missing dispatch or early start")
	}
	s.Trace.EarlyStarts[0] = []int64{20811, 43978}
	if _, err := s.recalculate(); err == nil {
		t.Fatal("truncated start accepted")
	}
	s.Trace.EarlyStarts = nil
	s.Trace.FramePipeline = append(s.Trace.FramePipeline, []int64{0, 1, 2, 3, 4})
	if _, err := s.recalculate(); err == nil {
		t.Fatal("extra pipeline row accepted")
	}
}
