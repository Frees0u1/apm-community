package edl

import (
	"math"
	"reflect"
	"testing"
)

func TestKept(t *testing.T) {
	tests := []struct {
		name    string
		source  float64
		removed []Interval
		want    []Interval
	}{
		{"nothing removed", 10, nil, []Interval{{0, 10}}},
		{"middle", 10, []Interval{{2, 4}}, []Interval{{0, 2}, {4, 10}}},
		{"leading and trailing", 10, []Interval{{0, 1}, {9, 10}}, []Interval{{1, 9}}},
		{"unsorted and overlapping", 10, []Interval{{6, 8}, {2, 4}, {3, 5}}, []Interval{{0, 2}, {5, 6}, {8, 10}}},
		{"touching intervals merge", 10, []Interval{{2, 4}, {4, 6}}, []Interval{{0, 2}, {6, 10}}},
		{"clamped to the source", 10, []Interval{{-3, 1}, {8, 20}}, []Interval{{1, 8}}},
		{"everything removed", 10, []Interval{{0, 10}}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NewTimeMap(tc.source, tc.removed).Kept()
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// The kept time plus the removed time is the source time.
func TestKeptSumsToOutputDuration(t *testing.T) {
	e := EDL{
		Version: Version, Source: 10,
		Segments: []Segment{
			{Start: 0, End: 1, Action: ActionCut, Reason: ReasonLeadingSilence, Confidence: 1},
			{Start: 2, End: 4, Action: ActionShorten, Keep: 0.5, Reason: ReasonPause, Confidence: 1},
			{Start: 6, End: 6.2, Action: ActionCut, Reason: ReasonFillerCandidate, Confidence: 0.3, Suggestion: true},
		},
	}
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	m := e.Map()
	sum := 0.0
	for _, k := range m.Kept() {
		sum += k.End - k.Start
	}
	if math.Abs(sum-m.OutputDuration()) > 1e-9 {
		t.Errorf("kept sum %v, output duration %v", sum, m.OutputDuration())
	}
	// The suggestion at 6 to 6.2 is not applied: it stays inside a kept interval.
	want := []Interval{{1, 2.25}, {3.75, 10}}
	if got := m.Kept(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
