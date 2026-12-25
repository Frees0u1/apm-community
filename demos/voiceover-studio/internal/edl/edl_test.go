package edl

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func seg(start, end float64, action string, keep float64) Segment {
	return Segment{Start: start, End: end, Action: action, Keep: keep, Reason: ReasonPause, Confidence: 1}
}

func TestValidate(t *testing.T) {
	ok := EDL{Version: Version, Source: 10, Segments: []Segment{
		seg(0, 1, ActionCut, 0), seg(2, 4, ActionShorten, 0.5), seg(4, 5, ActionCut, 0),
	}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid EDL: %v", err)
	}
	if err := (EDL{Source: 10}).Validate(); err != nil {
		t.Fatalf("empty EDL: %v", err)
	}

	tests := []struct {
		name string
		e    EDL
	}{
		{"overlap", EDL{Source: 10, Segments: []Segment{seg(1, 3, ActionCut, 0), seg(2, 4, ActionCut, 0)}}},
		{"out of order", EDL{Source: 10, Segments: []Segment{seg(5, 6, ActionCut, 0), seg(1, 2, ActionCut, 0)}}},
		{"start equals end", EDL{Source: 10, Segments: []Segment{seg(2, 2, ActionCut, 0)}}},
		{"start after end", EDL{Source: 10, Segments: []Segment{seg(3, 2, ActionCut, 0)}}},
		{"negative start", EDL{Source: 10, Segments: []Segment{seg(-1, 2, ActionCut, 0)}}},
		{"past the source", EDL{Source: 10, Segments: []Segment{seg(9, 11, ActionCut, 0)}}},
		{"unknown action", EDL{Source: 10, Segments: []Segment{seg(1, 2, "mute", 0)}}},
		{"shorten without keep", EDL{Source: 10, Segments: []Segment{seg(1, 3, ActionShorten, 0)}}},
		{"keep equals length", EDL{Source: 10, Segments: []Segment{seg(1, 3, ActionShorten, 2)}}},
		{"keep above length", EDL{Source: 10, Segments: []Segment{seg(1, 3, ActionShorten, 5)}}},
		{"negative keep", EDL{Source: 10, Segments: []Segment{seg(1, 3, ActionShorten, -1)}}},
		{"confidence above 1", EDL{Source: 10, Segments: []Segment{{Start: 1, End: 2, Action: ActionCut, Confidence: 2}}}},
		{"nan", EDL{Source: 10, Segments: []Segment{seg(math.NaN(), 2, ActionCut, 0)}}},
		{"zero source", EDL{Source: 0}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.e.Validate(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestRemoved(t *testing.T) {
	e := EDL{Source: 20, Segments: []Segment{
		seg(0, 1, ActionCut, 0),
		seg(5, 9, ActionShorten, 1),
		{Start: 12, End: 12.3, Action: ActionCut, Reason: ReasonFillerCandidate, Confidence: 0.3, Suggestion: true},
	}}
	got := e.Removed()
	want := []Interval{{0, 1}, {5.5, 8.5}}
	if len(got) != len(want) {
		t.Fatalf("removed = %v, want %v", got, want)
	}
	for i := range want {
		if !near(got[i].Start, want[i].Start) || !near(got[i].End, want[i].End) {
			t.Errorf("removed[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	if d := e.Map().OutputDuration(); !near(d, 20-1-3) {
		t.Errorf("output duration = %v", d)
	}
}

func TestEDLJSON(t *testing.T) {
	e := EDL{Version: Version, Source: 3, Settings: Settings{700, 300, -40},
		Segments: []Segment{seg(1, 2, ActionShorten, 0.3)}}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var back EDL
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Settings != e.Settings || len(back.Segments) != 1 || back.Segments[0] != e.Segments[0] {
		t.Errorf("round trip = %+v", back)
	}
	var raw map[string]any
	_ = json.Unmarshal(b, &raw)
	for _, k := range []string{"version", "source_duration", "settings", "segments"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("key %q missing in %s", k, b)
		}
	}
}

func TestTimeMap(t *testing.T) {
	type pt struct{ src, out float64 }
	tests := []struct {
		name    string
		source  float64
		removed []Interval
		outDur  float64
		toOut   []pt // source -> output
		toSrc   []pt // output -> source (src field is the expected result)
	}{
		{"no segments", 10, nil, 10,
			[]pt{{0, 0}, {3, 3}, {10, 10}},
			[]pt{{0, 0}, {4, 4}, {10, 10}}},
		{"cut at 0", 10, []Interval{{0, 2}}, 8,
			[]pt{{0, 0}, {1, 0}, {2, 0}, {5, 3}, {10, 8}},
			[]pt{{0, 2}, {3, 5}, {8, 10}}},
		{"cut at the end", 10, []Interval{{8, 10}}, 8,
			[]pt{{5, 5}, {8, 8}, {9, 8}, {10, 8}},
			[]pt{{5, 5}, {8, 10}}},
		{"shorten middle", 10, []Interval{{2.15, 4.85}}, 7.3,
			[]pt{{2, 2}, {2.15, 2.15}, {3, 2.15}, {4.85, 2.15}, {5, 2.3}, {10, 7.3}},
			[]pt{{2, 2}, {2.3, 5}, {7.3, 10}}},
		{"adjacent segments", 10, []Interval{{1, 2}, {2, 3}}, 8,
			[]pt{{0.5, 0.5}, {1, 1}, {2, 1}, {3, 1}, {4, 2}},
			[]pt{{1, 3}, {2, 4}}},
		{"two separate cuts", 20, []Interval{{2, 4}, {10, 15}}, 13,
			[]pt{{1, 1}, {3, 2}, {5, 3}, {10, 8}, {12, 8}, {16, 9}, {20, 13}},
			[]pt{{1, 1}, {2, 4}, {7.9, 9.9}, {8, 15}, {9, 16}}},
		{"unsorted and overlapping input", 10, []Interval{{5, 7}, {1, 2}, {6, 8}}, 6,
			[]pt{{1.5, 1}, {6, 4}, {9, 5}},
			[]pt{{1, 2}, {3, 4}, {4, 8}}},
		{"clamped to the source", 10, []Interval{{-3, 1}, {9, 14}}, 8,
			[]pt{{0, 0}, {5, 4}, {10, 8}},
			[]pt{{0, 1}, {8, 10}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := NewTimeMap(tc.source, tc.removed)
			if !near(m.OutputDuration(), tc.outDur) {
				t.Errorf("output duration = %v, want %v", m.OutputDuration(), tc.outDur)
			}
			for _, p := range tc.toOut {
				if got := m.ToOutput(p.src); !near(got, p.out) {
					t.Errorf("ToOutput(%v) = %v, want %v", p.src, got, p.out)
				}
			}
			for _, p := range tc.toSrc {
				if got := m.ToSource(p.src); !near(got, p.out) {
					t.Errorf("ToSource(%v) = %v, want %v", p.src, got, p.out)
				}
			}
		})
	}
}

// A time outside every removed interval survives the trip to the output and back.
// Both conversions never go backward.
func TestTimeMapRoundTripAndMonotonic(t *testing.T) {
	removed := []Interval{{0, 1}, {3, 3.5}, {3.5, 4}, {7, 9.5}}
	m := NewTimeMap(10, removed)
	inRemoved := func(x float64) bool {
		for _, r := range m.removed {
			if x >= r.Start && x <= r.End {
				return true
			}
		}
		return false
	}
	prevOut, prevSrc := -1.0, -1.0
	for i := 0; i <= 1000; i++ {
		x := float64(i) / 100
		o := m.ToOutput(x)
		if o < prevOut {
			t.Fatalf("ToOutput not monotonic at %v", x)
		}
		prevOut = o
		if !inRemoved(x) {
			if back := m.ToSource(o); !near(back, x) {
				t.Errorf("round trip %v -> %v -> %v", x, o, back)
			}
		}
		s := m.ToSource(float64(i) / 100 * m.OutputDuration() / 10)
		if s < prevSrc {
			t.Fatalf("ToSource not monotonic at step %d", i)
		}
		prevSrc = s
	}
}
