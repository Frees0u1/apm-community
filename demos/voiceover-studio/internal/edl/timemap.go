package edl

import "sort"

// TimeMap converts time between the source and the edited output.
// Both conversions are monotonic.
type TimeMap struct {
	source  float64
	removed []Interval // sorted, no overlap, no empty interval
}

// NewTimeMap builds a map for a source of the given length (seconds) and the
// removed intervals. It sorts and merges the intervals and clamps them to the source.
func NewTimeMap(source float64, removed []Interval) TimeMap {
	iv := make([]Interval, 0, len(removed))
	for _, r := range removed {
		if r.Start < 0 {
			r.Start = 0
		}
		if r.End > source {
			r.End = source
		}
		if r.Start < r.End {
			iv = append(iv, r)
		}
	}
	sort.Slice(iv, func(i, j int) bool { return iv[i].Start < iv[j].Start })
	merged := iv[:0]
	for _, r := range iv {
		if n := len(merged); n > 0 && r.Start <= merged[n-1].End {
			if r.End > merged[n-1].End {
				merged[n-1].End = r.End
			}
			continue
		}
		merged = append(merged, r)
	}
	return TimeMap{source: source, removed: merged}
}

// RemovedTotal returns the total removed time in seconds.
func (m TimeMap) RemovedTotal() float64 {
	t := 0.0
	for _, r := range m.removed {
		t += r.End - r.Start
	}
	return t
}

// Kept returns the source intervals that stay in the result, in order. They are
// the gaps between the merged removed intervals. An interval is never empty.
func (m TimeMap) Kept() []Interval {
	var out []Interval
	pos := 0.0
	for _, r := range m.removed {
		if r.Start > pos {
			out = append(out, Interval{pos, r.Start})
		}
		pos = r.End
	}
	if pos < m.source {
		out = append(out, Interval{pos, m.source})
	}
	return out
}

// OutputDuration returns the length of the edited result in seconds.
func (m TimeMap) OutputDuration() float64 { return m.source - m.RemovedTotal() }

// ToOutput converts a source time to an output time. A source time inside a
// removed interval maps to the output point of that cut.
func (m TimeMap) ToOutput(src float64) float64 {
	if src < 0 {
		src = 0
	}
	if src > m.source {
		src = m.source
	}
	removed := 0.0
	for _, r := range m.removed {
		if src <= r.Start {
			break
		}
		if src < r.End {
			return r.Start - removed
		}
		removed += r.End - r.Start
	}
	return src - removed
}

// ToSource converts an output time to a source time. An output time at a cut
// maps to the source time after the cut.
func (m TimeMap) ToSource(out float64) float64 {
	if out < 0 {
		out = 0
	}
	if d := m.OutputDuration(); out > d {
		out = d
	}
	removed := 0.0
	for _, r := range m.removed {
		if out < r.Start-removed {
			break
		}
		removed += r.End - r.Start
	}
	return out + removed
}
