package edl

import "sort"

// Restore returns the EDL with the audio in [start, end] put back. It does not
// change e.
//
// Each segment that overlaps the range is split. The parts outside the range
// keep all their fields, including the decision. Restore drops an outside
// shorten part whose length is at or below Keep. The part inside the range
// stays in the EDL with the decision rejected, so the render does not apply it.
// The inside part of a shorten segment becomes a cut with Keep 0, so Validate
// passes.
//
// Segments that only touch the range do not change. A range with no overlap
// gives the same segments. The segments of the result are in order of Start,
// and the result passes Validate when e does.
func Restore(e EDL, start, end float64) EDL {
	out := e
	out.MissingLines = append([]MissingLine(nil), e.MissingLines...)
	out.Segments = make([]Segment, 0, len(e.Segments)+2)
	if !(start < end) {
		out.Segments = append(out.Segments, e.Segments...)
		return out
	}
	rng := []Segment{{Start: start, End: end}}
	for _, s := range e.Segments {
		if s.End <= start || s.Start >= end {
			out.Segments = append(out.Segments, s)
			continue
		}
		out.Segments = append(out.Segments, trim(s, rng)...)
		in := s
		if in.Start < start {
			in.Start = start
		}
		if in.End > end {
			in.End = end
		}
		in.Decision = DecisionRejected
		if in.Action == ActionShorten {
			in.Action = ActionCut
			in.Keep = 0
		}
		out.Segments = append(out.Segments, in)
	}
	sort.SliceStable(out.Segments, func(i, j int) bool { return out.Segments[i].Start < out.Segments[j].Start })
	return out
}
