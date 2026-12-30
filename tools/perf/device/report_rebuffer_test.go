package main

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestRebufferWindowsAndMatchedGrants(t *testing.T) {
	var samples []sample
	for _, version := range []string{"before", "after"} {
		s := gestureFixture(version)
		s.Comparison = "r6-tail"
		s.Trace.EarlyStarts = [][]int64{}
		if version == "after" {
			s.Trace.EarlyStarts = [][]int64{
				{18479, 40030, 170000},                         // before the release
				{18482, 40030, 170000},                         // before the seek callback but after release
				{19400, 40030, 190000},                         // stale first target
				{19451, 56030, 190000},                         // after the first playing callback
				{20300, 40030, 180000},                         // no matching playing callback
				{26900, 56030, 180000}, {27100, 56030, 185000}, // one recovery
			}
		}
		var events [][]any
		for _, e := range s.Trace.Events {
			events = append(events, e)
			switch e[0] {
			case 18495.0:
				events = append(events, []any{18620.0, "playing", 40030.0})
			case 18900.0: // Next press has occurred, but not the release.
				events = append(events, []any{18940.0, "state-2", 40350.0}, []any{18950.0, "state-2", 40350.0})
			case 19395.0:
				events = append(events, []any{19400.0, "playing", 40030.0}, // stale
					[]any{19410.0, "state-2", 56030.0}, []any{19440.0, "state-3", 56030.0},
					[]any{19450.0, "playing", 56030.0})
			}
		}
		s.Trace.Events = append(events, []any{27100.0, "playing", 56030.0},
			[]any{27500.0, "state-2", 56430.0}, []any{29000.0, "end", 56430.0})
		samples = append(samples, s)
	}
	var md bytes.Buffer
	if err := printResults(io.Discard, samples, &md); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| 1.6.9 | 2/3 | 830 | 0 | 0 | — |",
		"| 1.6.10 | 2/3 | 830 | 7 | 2 | 2/2 |",
	} {
		if !strings.Contains(md.String(), want) {
			t.Fatalf("missing %q in %s", want, md.String())
		}
	}
}

func TestMissingGrantsAndEmptyObservation(t *testing.T) {
	m := &summary{Gestures: []gestureResult{{Continuous: true}, {PlayingMS: new(int64)}}}
	var out bytes.Buffer
	writeRebuffering(&out, [][2]*summary{{m, m}}, [2]string{"old", "new"})
	if !strings.Contains(out.String(), "| old | — | — | — | — | — |") {
		t.Fatal(out.String())
	}
}

func TestDecisionTraceRoundTripAndValidation(t *testing.T) {
	tr := fixture("before").Trace
	tr.StartChecks = [][]int64{{20314, 40030, 40030000, 180000}}
	tr.LoadChecks = [][]int64{{20315, 40030, 180000, 0}, {20450, 40030, 2200000, 1}}
	for _, empty := range []bool{false, true} {
		if empty {
			tr.StartChecks, tr.LoadChecks = [][]int64{}, [][]int64{}
		}
		data, err := json.Marshal(tr)
		if err != nil {
			t.Fatal(err)
		}
		var got trace
		if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(got.StartChecks, tr.StartChecks) ||
			!reflect.DeepEqual(got.LoadChecks, tr.LoadChecks) {
			t.Fatal("decision trace lost", err)
		}
		if _, err := summarize(got); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range [][]int64{{1, 2, 3}, {1, 2, -1, 1}, {1, 2, 3, -1}} {
		tr.StartChecks, tr.LoadChecks = [][]int64{row}, nil
		if _, err := summarize(tr); err == nil {
			t.Fatal("invalid start check accepted", row)
		}
		tr.StartChecks, tr.LoadChecks = nil, [][]int64{row}
		if _, err := summarize(tr); err == nil {
			t.Fatal("invalid load check accepted", row)
		}
	}
	tr.LoadChecks = [][]int64{{1, 2, 3, 2}}
	if _, err := summarize(tr); err == nil {
		t.Fatal("invalid defer flag accepted")
	}
}
