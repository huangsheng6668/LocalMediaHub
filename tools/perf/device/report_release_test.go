package main

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestReleaseFrameBoundaries(t *testing.T) {
	r := releaseFrames(trace{
		Events: [][]any{{18480.0, "drag-up"}, {18500.0, "drag-up"}, {19400.0, "drag-up"}},
		Frames: [][]int64{
			{18479, 99, 1}, {18480, 0, 1}, {18480, 8, 8}, // same ms, valid duration
			{18500, 15, 10}, {18549, 20, -1}, {18550, 99, 1},
			{19401, 1, 10}, {19401, 2, 10}, {19402, 99, 10},
		},
	})
	if !slices.Equal(r[0].times, []int64{8, 15, 1}) || r[0].OverBudget != 1 || r[0].WithBudget != 3 ||
		!slices.Equal(r[1].times, []int64{20, 2}) || r[1].WithBudget != 1 {
		t.Fatalf("unexpected callbacks %+v", r)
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
	for _, want := range []string{"| 1 | 1 | old | 7 | 20 | 1 |", "| 1 | 1 | new | 0 | 21 | 0 |", "| 2 | 0 | — | — | — | — |", "| 10 | 0 | — | — | — | — |"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
}
