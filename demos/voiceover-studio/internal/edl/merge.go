package edl

import (
	"math"
	"sort"
)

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
// empty or has a NaN confidence. It clamps the confidence to 0 to 1 and turns
// every added segment into a cut.
//
// Added segments that overlap each other become one segment, if they are both
// applied or both suggestions. The joined segment has the reason of the highest
// priority (retake, then filler, then false-start) and the highest confidence.
//
// An applied added segment wins over each base segment that it overlaps, and
// over each added suggestion that it overlaps. Merge trims the other segment to
// the parts outside the applied segment. It drops a trimmed shorten part whose
// length is at or below Keep.
//
// A suggestion is not applied until a person accepts it, so it must not remove
// an applied edit. An added suggestion wins only over a base suggestion (for
// example a filler candidate). Merge clips it around every applied segment.
//
// Segments that only touch do not overlap. The segments of the result are in
// order of Start, and the result passes Validate when base does.
func Merge(base EDL, add []Segment) EDL {
	out := base
	out.Segments = nil
	out.MissingLines = append([]MissingLine(nil), base.MissingLines...)

	var applied, suggested []Segment
	for _, s := range clipAdds(add, base.Source) {
		if s.Suggestion {
			suggested = append(suggested, s)
		} else {
			applied = append(applied, s)
		}
	}
	applied = joinAdds(applied)
	suggested = joinAdds(suggested)

	// Clip each added suggestion around the applied segments.
	walls := append([]Segment(nil), applied...)
	for _, b := range base.Segments {
		if !b.Suggestion {
			walls = append(walls, b)
		}
	}
	sort.SliceStable(walls, func(i, j int) bool { return walls[i].Start < walls[j].Start })
	var clipped []Segment
	for _, s := range suggested {
		clipped = append(clipped, subtract(s, walls)...)
	}

	for _, b := range base.Segments {
		cuts := applied
		if b.Suggestion {
			cuts = append(append([]Segment(nil), applied...), clipped...)
			sort.SliceStable(cuts, func(i, j int) bool { return cuts[i].Start < cuts[j].Start })
		}
		out.Segments = append(out.Segments, trim(b, cuts)...)
	}
	out.Segments = append(out.Segments, applied...)
	out.Segments = append(out.Segments, clipped...)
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
		if !(s.Start < s.End) || math.IsNaN(s.Confidence) { // the first is also false for NaN
			continue
		}
		s.Confidence = math.Min(1, math.Max(0, s.Confidence))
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

// trim returns the parts of the base segment b outside the cuts. It drops a
// trimmed shorten part whose length is at or below Keep.
func trim(b Segment, cuts []Segment) []Segment {
	pieces := subtract(b, cuts)
	if len(pieces) == 1 && pieces[0] == b {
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

// subtract returns the parts of b outside the cuts.
func subtract(b Segment, cuts []Segment) []Segment {
	pieces := []Segment{b}
	for _, c := range cuts {
		var next []Segment
		for _, p := range pieces {
			if c.End <= p.Start || c.Start >= p.End {
				next = append(next, p)
				continue
			}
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
	return pieces
}
