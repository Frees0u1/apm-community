package edl

import (
	"reflect"
	"testing"
)

func restoreBase() EDL {
	return EDL{
		Version: Version, Source: 20,
		Segments: []Segment{
			{Start: 2, End: 4, Action: ActionCut, Reason: ReasonManual, Confidence: 1},
			{Start: 6, End: 8, Action: ActionShorten, Keep: 0.5, Reason: ReasonPause, Confidence: 1, Decision: DecisionAccepted},
			{Start: 10, End: 12, Action: ActionCut, Reason: ReasonFillerCandidate, Confidence: 0.3, Suggestion: true},
		},
	}
}

func mustValid(t *testing.T, e EDL) {
	t.Helper()
	if err := e.Validate(); err != nil {
		t.Fatalf("Validate: %v\n%+v", err, e.Segments)
	}
}

func TestRestoreFullOverlap(t *testing.T) {
	base := restoreBase()
	got := Restore(base, 1, 5)
	mustValid(t, got)
	want := []Segment{
		{Start: 2, End: 4, Action: ActionCut, Reason: ReasonManual, Confidence: 1, Decision: DecisionRejected},
		base.Segments[1], base.Segments[2],
	}
	if !reflect.DeepEqual(got.Segments, want) {
		t.Errorf("segments = %+v\nwant %+v", got.Segments, want)
	}
}

func TestRestorePartialOverlap(t *testing.T) {
	got := Restore(restoreBase(), 3, 11)
	mustValid(t, got)
	want := []Segment{
		{Start: 2, End: 3, Action: ActionCut, Reason: ReasonManual, Confidence: 1},
		{Start: 3, End: 4, Action: ActionCut, Reason: ReasonManual, Confidence: 1, Decision: DecisionRejected},
		{Start: 6, End: 8, Action: ActionCut, Reason: ReasonPause, Confidence: 1, Decision: DecisionRejected},
		{Start: 10, End: 11, Action: ActionCut, Reason: ReasonFillerCandidate, Confidence: 0.3, Suggestion: true, Decision: DecisionRejected},
		{Start: 11, End: 12, Action: ActionCut, Reason: ReasonFillerCandidate, Confidence: 0.3, Suggestion: true},
	}
	if !reflect.DeepEqual(got.Segments, want) {
		t.Errorf("segments = %+v\nwant %+v", got.Segments, want)
	}
}

func TestRestoreShortenPause(t *testing.T) {
	base := restoreBase()
	// The pause [6,8] keeps 0.5 s. Inside [6.2,7.9], the outside parts are
	// 0.2 s and 0.1 s long, both at or below Keep, so Restore drops them.
	got := Restore(base, 6.2, 7.9)
	mustValid(t, got)
	var mid []Segment
	for _, s := range got.Segments {
		if s.Start >= 6 && s.End <= 8 {
			mid = append(mid, s)
		}
	}
	want := []Segment{{Start: 6.2, End: 7.9, Action: ActionCut, Keep: 0, Reason: ReasonPause, Confidence: 1, Decision: DecisionRejected}}
	if !reflect.DeepEqual(mid, want) {
		t.Errorf("pause segments = %+v\nwant %+v", mid, want)
	}

	// A longer outside part stays a shorten segment and keeps its decision.
	got = Restore(base, 7, 7.5)
	mustValid(t, got)
	if s := got.Segments[1]; s.Start != 6 || s.End != 7 || s.Action != ActionShorten || s.Keep != 0.5 || s.Decision != DecisionAccepted {
		t.Errorf("left part = %+v", s)
	}
	if s := got.Segments[2]; s.Start != 7 || s.End != 7.5 || s.Action != ActionCut || s.Keep != 0 || s.Decision != DecisionRejected {
		t.Errorf("inside part = %+v", s)
	}
	// The right part is 0.5 s long and Keep is 0.5, so Restore drops it.
	if len(got.Segments) != 4 || got.Segments[3].Start != 10 {
		t.Errorf("segments = %+v", got.Segments)
	}
}

func TestRestoreNoSegment(t *testing.T) {
	base := restoreBase()
	for _, r := range [][2]float64{{0, 1}, {4, 6}, {12, 20}, {13, 14}, {4.5, 5}} {
		got := Restore(base, r[0], r[1])
		mustValid(t, got)
		if !reflect.DeepEqual(got, base) {
			t.Errorf("range %v changed the EDL: %+v", r, got.Segments)
		}
	}
}

func TestRestoreDoesNotChangeInput(t *testing.T) {
	base := restoreBase()
	want := restoreBase()
	Restore(base, 3, 11)
	if !reflect.DeepEqual(base, want) {
		t.Errorf("input changed: %+v", base.Segments)
	}
}
