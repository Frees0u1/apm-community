package edl

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func asr(start, end float64, reason string, suggestion bool, conf float64) Segment {
	return Segment{Start: start, End: end, Action: ActionCut, Reason: reason, Confidence: conf, Suggestion: suggestion}
}

func TestMerge(t *testing.T) {
	pause := func(s, e, keep float64) Segment { return seg(s, e, ActionShorten, keep) }
	cand := Segment{Start: 4, End: 4.3, Action: ActionCut, Reason: ReasonFillerCandidate, Confidence: 0.3, Suggestion: true}

	tests := []struct {
		name string
		base []Segment
		add  []Segment
		want [][2]float64 // start, end of each result segment
	}{
		{"no overlap", []Segment{pause(1, 3, 0.3)}, []Segment{asr(5, 6, ReasonFiller, false, 0.9)}, [][2]float64{{1, 3}, {5, 6}}},
		{"overlap trims a cut", []Segment{seg(1, 3, ActionCut, 0)}, []Segment{asr(2, 4, ReasonRetake, false, 0.8)}, [][2]float64{{1, 2}, {2, 4}}},
		{"contained in a base segment splits it", []Segment{seg(1, 9, ActionCut, 0)}, []Segment{asr(4, 5, ReasonFiller, false, 0.9)}, [][2]float64{{1, 4}, {4, 5}, {5, 9}}},
		{"contains a base segment", []Segment{pause(2, 3, 0.3)}, []Segment{asr(1, 4, ReasonRetake, false, 0.8)}, [][2]float64{{1, 4}}},
		{"touching does not trim", []Segment{pause(2, 4, 0.5)}, []Segment{asr(1, 2, ReasonFiller, false, 0.9), asr(4, 5, ReasonFiller, false, 0.9)}, [][2]float64{{1, 2}, {2, 4}, {4, 5}}},
		{"filler candidate is replaced", []Segment{cand}, []Segment{asr(3.9, 4.2, ReasonFiller, false, 0.9)}, [][2]float64{{3.9, 4.2}, {4.2, 4.3}}},
		{"shorten trimmed below keep is dropped", []Segment{pause(2, 4, 1)}, []Segment{asr(2.5, 4, ReasonFiller, false, 0.9)}, [][2]float64{{2.5, 4}}},
		{"shorten trimmed above keep stays", []Segment{pause(2, 6, 0.5)}, []Segment{asr(3, 4, ReasonFiller, false, 0.9)}, [][2]float64{{2, 3}, {3, 4}, {4, 6}}},
		{"adds clipped to the source", nil, []Segment{asr(-1, 0.5, ReasonFiller, false, 0.9), asr(9.5, 12, ReasonFiller, false, 0.9)}, [][2]float64{{0, 0.5}, {9.5, 10}}},
		{"empty add after clip is dropped", nil, []Segment{asr(11, 12, ReasonFiller, false, 0.9), asr(3, 3, ReasonFiller, false, 0.9)}, nil},
		{"applied add overlaps a suggestion add", nil, []Segment{asr(3, 5, ReasonFalseStart, true, 0.5), asr(4, 6, ReasonRetake, false, 0.8)}, [][2]float64{{3, 4}, {4, 6}}},
		{"suggestion add keeps an applied pause", []Segment{pause(5.3, 7.7, 0.3)}, []Segment{asr(5, 8, ReasonFalseStart, true, 0.5)}, [][2]float64{{5, 5.3}, {5.3, 7.7}, {7.7, 8}}},
		{"suggestion add keeps an applied silence cut", []Segment{seg(0, 2, ActionCut, 0)}, []Segment{asr(1, 3, ReasonFalseStart, true, 0.5)}, [][2]float64{{0, 2}, {2, 3}}},
		{"suggestion add replaces a suggestion base", []Segment{cand}, []Segment{asr(3.9, 4.2, ReasonFalseStart, true, 0.5)}, [][2]float64{{3.9, 4.2}, {4.2, 4.3}}},
		{"suggestion add inside an applied pause vanishes", []Segment{pause(2, 6, 0.5)}, []Segment{asr(3, 4, ReasonFalseStart, true, 0.5)}, [][2]float64{{2, 6}}},
		{"adds that touch stay apart", nil, []Segment{asr(3, 4, ReasonFiller, false, 0.9), asr(4, 5, ReasonFalseStart, true, 0.5)}, [][2]float64{{3, 4}, {4, 5}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := EDL{Version: Version, Source: 10, Segments: tc.base}
			if err := base.Validate(); err != nil {
				t.Fatalf("base: %v", err)
			}
			got := Merge(base, tc.add)
			if err := got.Validate(); err != nil {
				t.Fatalf("Validate: %v (%+v)", err, got.Segments)
			}
			if len(got.Segments) != len(tc.want) {
				t.Fatalf("segments = %+v, want %v", got.Segments, tc.want)
			}
			for i, w := range tc.want {
				if !near(got.Segments[i].Start, w[0]) || !near(got.Segments[i].End, w[1]) {
					t.Fatalf("segment %d = %v-%v, want %v-%v", i, got.Segments[i].Start, got.Segments[i].End, w[0], w[1])
				}
			}
		})
	}
}

func TestMergeJoinedSegment(t *testing.T) {
	base := EDL{Version: Version, Source: 10}
	got := Merge(base, []Segment{
		asr(3, 5, ReasonFalseStart, true, 0.5),
		asr(4, 6, ReasonFiller, true, 0.9),
	})
	if len(got.Segments) != 1 {
		t.Fatalf("segments = %+v", got.Segments)
	}
	s := got.Segments[0]
	if s.Reason != ReasonFiller || !s.Suggestion || s.Confidence != 0.9 || s.Action != ActionCut {
		t.Fatalf("joined = %+v", s)
	}
	got = Merge(base, []Segment{asr(3, 5, ReasonFalseStart, false, 0.5), asr(4, 6, ReasonRetake, false, 0.8)})
	if s := got.Segments[0]; len(got.Segments) != 1 || s.Reason != ReasonRetake || s.Suggestion {
		t.Fatalf("joined with a retake = %+v", got.Segments)
	}
}

// A suggestion must stay a suggestion: an applied add that overlaps it by a few
// milliseconds must not turn it into an applied cut.
func TestMergeKeepsSuggestions(t *testing.T) {
	base := EDL{Version: Version, Source: 10}
	got := Merge(base, []Segment{
		asr(3.00, 3.25, ReasonFiller, false, 0.9),
		asr(3.20, 6.00, ReasonFalseStart, true, 0.5),
	})
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(got.Segments) != 2 {
		t.Fatalf("segments = %+v", got.Segments)
	}
	a, b := got.Segments[0], got.Segments[1]
	if a.Reason != ReasonFiller || a.Suggestion || !near(a.End, 3.25) {
		t.Fatalf("applied part = %+v", a)
	}
	if b.Reason != ReasonFalseStart || !b.Suggestion || !near(b.Start, 3.25) || !near(b.End, 6) {
		t.Fatalf("suggestion part = %+v", b)
	}
}

func TestMergeBadConfidence(t *testing.T) {
	base := EDL{Version: Version, Source: 10}
	nan := math.NaN()
	got := Merge(base, []Segment{
		asr(1, 2, ReasonFiller, false, nan),
		asr(3, 4, ReasonFiller, false, 1.2),
		asr(5, 6, ReasonFiller, false, -0.5),
	})
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(got.Segments) != 2 || got.Segments[0].Confidence != 1 || got.Segments[1].Confidence != 0 {
		t.Fatalf("segments = %+v", got.Segments)
	}
}

func TestMergeKeepsBase(t *testing.T) {
	base := EDL{
		Version:      Version,
		Source:       10,
		Settings:     Settings{MinPauseMS: 700},
		Segments:     []Segment{seg(1, 3, ActionCut, 0)},
		MissingLines: []MissingLine{{Index: 2, Text: "x"}},
	}
	got := Merge(base, []Segment{asr(2, 4, ReasonRetake, false, 0.8)})
	if got.Settings != base.Settings || got.Version != Version || len(got.MissingLines) != 1 {
		t.Fatalf("got %+v", got)
	}
	if len(base.Segments) != 1 || base.Segments[0].End != 3 {
		t.Fatalf("base changed: %+v", base.Segments)
	}
}

func TestMissingLinesJSON(t *testing.T) {
	b, err := json.Marshal(EDL{Version: Version, Source: 1})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "missing_lines") {
		t.Fatalf("empty missing_lines is encoded: %s", b)
	}
	b, err = json.Marshal(EDL{Version: Version, Source: 1, MissingLines: []MissingLine{{Index: 3, Text: "Bye."}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"missing_lines":[{"index":3,"text":"Bye."}]`) {
		t.Fatalf("json = %s", b)
	}
}
