package edl

import (
	"errors"
	"fmt"
	"math"
)

// Version is the version of the file format.
const Version = 1

// Action values of a Segment.
const (
	// ActionCut removes the whole segment.
	ActionCut = "cut"
	// ActionShorten keeps Keep seconds of the segment and removes the rest.
	ActionShorten = "shorten"
)

// Reason values of a Segment.
const (
	ReasonLeadingSilence  = "leading-silence"
	ReasonTrailingSilence = "trailing-silence"
	ReasonPause           = "pause"
	ReasonFillerCandidate = "filler-candidate"
	// ReasonFiller is a known filler word (for example "um") that the speech
	// recognizer found.
	ReasonFiller = "filler"
	// ReasonFalseStart is a run of words that belongs to no line of the script.
	ReasonFalseStart = "false-start"
	// ReasonRetake is an earlier reading of a script line that the speaker read again.
	ReasonRetake = "retake"
	// ReasonManual is a cut that a person made in the review.
	ReasonManual = "manual"
)

// Decision values of a Segment. An empty decision means that nobody reviewed the segment.
const (
	DecisionAccepted = "accepted"
	DecisionRejected = "rejected"
)

// Segment is one edit on a part of the source recording. All times are
// seconds in the source.
type Segment struct {
	Start      float64 `json:"start"`
	End        float64 `json:"end"`
	Action     string  `json:"action"`
	Keep       float64 `json:"keep,omitempty"` // target length, for ActionShorten only
	Reason     string  `json:"reason"`
	Confidence float64 `json:"confidence"` // 0 to 1
	// Suggestion marks a segment that the render does not apply until a person
	// accepts it. It has no effect when Decision is set.
	Suggestion bool `json:"suggestion"`
	// Decision is the result of the review: "", DecisionAccepted or DecisionRejected.
	Decision string `json:"decision,omitempty"`
}

// Settings are the detection settings that made an EDL.
type Settings struct {
	MinPauseMS  int     `json:"min_pause_ms"`
	KeepPauseMS int     `json:"keep_pause_ms"`
	ThresholdDB float64 `json:"threshold_db"`
}

// MissingLine is a line of the script that the speaker did not read.
type MissingLine struct {
	Index int    `json:"index"` // zero-based line index in the saved script
	Text  string `json:"text"`
}

// EDL is the edit decision list of one recording.
type EDL struct {
	Version      int           `json:"version"`
	Source       float64       `json:"source_duration"` // seconds
	Settings     Settings      `json:"settings"`
	Segments     []Segment     `json:"segments"` // in order of Start
	MissingLines []MissingLine `json:"missing_lines,omitempty"`
}

// ErrInvalid means an EDL fails Validate.
var ErrInvalid = errors.New("invalid edl")

// Validate checks the EDL. Each segment must lie inside the source and have
// Start < End. The segments must be in order and must not overlap. The action
// must be known. A shorten segment needs 0 < Keep < its length.
func (e EDL) Validate() error {
	if !(e.Source > 0) || math.IsInf(e.Source, 0) {
		return fmt.Errorf("%w: source duration %v", ErrInvalid, e.Source)
	}
	prevEnd := 0.0
	for i, s := range e.Segments {
		bad := func(msg string) error { return fmt.Errorf("%w: segment %d: %s", ErrInvalid, i, msg) }
		if math.IsNaN(s.Start) || math.IsNaN(s.End) || math.IsNaN(s.Keep) || math.IsNaN(s.Confidence) {
			return bad("not a number")
		}
		if s.Start >= s.End {
			return bad("start is not before end")
		}
		if s.Start < 0 || s.End > e.Source {
			return bad("outside the source")
		}
		if s.Start < prevEnd {
			return bad("overlaps or is out of order")
		}
		prevEnd = s.End
		if s.Confidence < 0 || s.Confidence > 1 {
			return bad("confidence is outside 0 to 1")
		}
		switch s.Decision {
		case "", DecisionAccepted, DecisionRejected:
		default:
			return bad("unknown decision " + fmt.Sprintf("%q", s.Decision))
		}
		switch s.Action {
		case ActionCut:
		case ActionShorten:
			if !(s.Keep > 0 && s.Keep < s.End-s.Start) {
				return bad("keep must be above 0 and below the segment length")
			}
		default:
			return bad("unknown action " + fmt.Sprintf("%q", s.Action))
		}
	}
	return nil
}

// Interval is a span of source time, in seconds.
type Interval struct{ Start, End float64 }

// Removed returns the source intervals that the edit takes out, in order.
// A cut removes the whole segment. A shorten keeps Keep/2 at each edge and
// removes the middle part. A segment is applied when its decision is accepted,
// or when it has no decision and is not a suggestion. A rejected segment is
// never applied. Call Validate first.
func (e EDL) Removed() []Interval {
	var out []Interval
	for _, s := range e.Segments {
		if s.Decision == DecisionRejected || (s.Decision == "" && s.Suggestion) {
			continue
		}
		switch s.Action {
		case ActionCut:
			out = append(out, Interval{s.Start, s.End})
		case ActionShorten:
			out = append(out, Interval{s.Start + s.Keep/2, s.End - s.Keep/2})
		}
	}
	return out
}

// Map returns the time map of the EDL.
func (e EDL) Map() TimeMap { return NewTimeMap(e.Source, e.Removed()) }
