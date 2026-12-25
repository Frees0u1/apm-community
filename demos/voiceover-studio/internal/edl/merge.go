package edl

import "sort"

// reasonRank gives the priority of the reasons that Merge joins. A higher
// number wins.
func reasonRank(reason string) int {
	switch reason {
	case ReasonRetake:
		return 3
	case ReasonFiller:
		return 2
	case ReasonFalseStart:
		return 1
	}
	return 0
}

// Merge adds segments to base and returns the new EDL. Base is not changed.
//
// Merge clips each added segment to [0, Source] and drops one that becomes
// empty. It turns every added segment into a cut. Added segments that overlap
// each other become one segment. The joined segment has the reason of the
// highest priority (retake, then filler, then false-start), the highest
// confidence, and it is a suggestion only when all its parts are suggestions.
//
// An added segment wins over each base segment that it overlaps. Merge trims
// the base segment to the parts outside the added segment. It drops a trimmed
// shorten part whose length is at or below Keep. Segments that only touch do
// not overlap. The segments of the result are in order of Start, and the result
// passes Validate when base does.
func Merge(base EDL, add []Segment) EDL {
	out := base
	out.Segments = nil
	out.MissingLines = append([]MissingLine(nil), base.MissingLines...)

	joined := joinAdds(clipAdds(add, base.Source))
	for _, b := range base.Segments {
		out.Segments = append(out.Segments, trim(b, joined)...)
	}
	out.Segments = append(out.Segments, joined...)
	sort.SliceStable(out.Segments, func(i, j int) bool { return out.Segments[i].Start < out.Segments[j].Start })
	return out
}

// clipAdds clips segments to [0, source], makes them cuts and sorts them.
func clipAdds(add []Segment, source float64) []Segment {
	var out []Segment
	for _, s := range add {
		if s.Start < 0 {
			s.Start = 0
		}
		if s.End > source {
			s.End = source
		}
		if !(s.Start < s.End) { // also false for NaN
			continue
		}
		s.Action = ActionCut
		s.Keep = 0
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// joinAdds joins sorted segments that overlap. Segments that touch stay apart.
func joinAdds(sorted []Segment) []Segment {
	var out []Segment
	for _, s := range sorted {
		if n := len(out); n > 0 && s.Start < out[n-1].End {
			last := &out[n-1]
			if s.End > last.End {
				last.End = s.End
			}
			if reasonRank(s.Reason) > reasonRank(last.Reason) {
				last.Reason = s.Reason
			}
			if s.Confidence > last.Confidence {
				last.Confidence = s.Confidence
			}
			last.Suggestion = last.Suggestion && s.Suggestion
			continue
		}
		out = append(out, s)
	}
	return out
}

// trim returns the parts of b outside the cuts. The cuts are sorted and do not
// overlap each other.
func trim(b Segment, cuts []Segment) []Segment {
	pieces := []Segment{b}
	trimmed := false
	for _, c := range cuts {
		var next []Segment
		for _, p := range pieces {
			if c.End <= p.Start || c.Start >= p.End {
				next = append(next, p)
				continue
			}
			trimmed = true
			if c.Start > p.Start {
				left := p
				left.End = c.Start
				next = append(next, left)
			}
			if c.End < p.End {
				right := p
				right.Start = c.End
				next = append(next, right)
			}
		}
		pieces = next
	}
	if !trimmed {
		return pieces
	}
	var out []Segment
	for _, p := range pieces {
		if p.Action == ActionShorten && p.End-p.Start <= p.Keep {
			continue
		}
		out = append(out, p)
	}
	return out
}
