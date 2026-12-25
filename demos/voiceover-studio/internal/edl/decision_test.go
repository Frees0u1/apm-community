package edl

import (
	"errors"
	"reflect"
	"testing"
)

// AC-1: the Removed rule for each combination of decision and suggestion.
func TestRemovedDecision(t *testing.T) {
	cases := []struct {
		name       string
		suggestion bool
		decision   string
		applied    bool
	}{
		{"no decision, applied segment", false, "", true},
		{"no decision, suggestion", true, "", false},
		{"accepted suggestion", true, DecisionAccepted, true},
		{"accepted applied segment", false, DecisionAccepted, true},
		{"rejected suggestion", true, DecisionRejected, false},
		{"rejected applied segment", false, DecisionRejected, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := EDL{Version: Version, Source: 10, Segments: []Segment{
				{Start: 2, End: 3, Action: ActionCut, Reason: ReasonFiller, Confidence: 0.5, Suggestion: c.suggestion, Decision: c.decision},
			}}
			if err := e.Validate(); err != nil {
				t.Fatal(err)
			}
			var want []Interval
			if c.applied {
				want = []Interval{{2, 3}}
			}
			if got := e.Removed(); !reflect.DeepEqual(got, want) {
				t.Errorf("Removed = %v, want %v", got, want)
			}
		})
	}
}

// AC-1: an accepted shorten segment removes its middle part.
func TestRemovedAcceptedShorten(t *testing.T) {
	e := EDL{Version: Version, Source: 10, Segments: []Segment{
		{Start: 2, End: 4, Action: ActionShorten, Keep: 0.5, Reason: ReasonPause, Confidence: 1, Suggestion: true, Decision: DecisionAccepted},
	}}
	want := []Interval{{2.25, 3.75}}
	if got := e.Removed(); !reflect.DeepEqual(got, want) {
		t.Errorf("Removed = %v, want %v", got, want)
	}
}

// AC-1: Validate refuses an unknown decision.
func TestValidateDecision(t *testing.T) {
	seg := Segment{Start: 1, End: 2, Action: ActionCut, Reason: ReasonPause, Confidence: 1}
	for _, d := range []string{"", DecisionAccepted, DecisionRejected} {
		seg.Decision = d
		if err := (EDL{Version: Version, Source: 10, Segments: []Segment{seg}}).Validate(); err != nil {
			t.Errorf("decision %q: %v", d, err)
		}
	}
	for _, d := range []string{"maybe", "Accepted", " "} {
		seg.Decision = d
		err := (EDL{Version: Version, Source: 10, Segments: []Segment{seg}}).Validate()
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("decision %q: err = %v, want ErrInvalid", d, err)
		}
	}
}
