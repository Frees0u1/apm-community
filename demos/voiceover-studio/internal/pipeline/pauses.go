package pipeline

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"voiceover-studio/internal/edl"
)

// detectTimeout limits one silencedetect run.
const detectTimeout = 5 * time.Minute

// fillerMax is the longest voiced part between two pauses that counts as a filler candidate.
const fillerMax = 0.4 // seconds

// fillerConfidence is the confidence of a filler candidate. It is low on purpose.
const fillerConfidence = 0.3

// edgeTolerance is how close (seconds) a silence must come to the start or the
// end of the file to count as leading or trailing silence.
const edgeTolerance = 0.05

// Silence is one silent span in the source, in seconds.
type Silence struct{ Start, End float64 }

var (
	silenceStartRe = regexp.MustCompile(`silence_start:\s*(-?[0-9.]+(?:e-?[0-9]+)?)`)
	silenceEndRe   = regexp.MustCompile(`silence_end:\s*(-?[0-9.]+(?:e-?[0-9]+)?)`)
)

// parseSilences reads the silencedetect lines from the stderr text of ffmpeg.
// A silence that starts and never ends (the file ends in silence) ends at
// duration. Times are clamped to 0..duration. Spans of zero length are dropped.
func parseSilences(stderr string, duration float64) []Silence {
	var out []Silence
	open := false
	start := 0.0
	clamp := func(v float64) float64 { return math.Max(0, math.Min(duration, v)) }
	for _, line := range strings.Split(stderr, "\n") {
		if m := silenceStartRe.FindStringSubmatch(line); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				if open {
					out = append(out, Silence{clamp(start), duration})
				}
				start, open = v, true
			}
			continue
		}
		if m := silenceEndRe.FindStringSubmatch(line); m != nil && open {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				out = append(out, Silence{clamp(start), clamp(v)})
				open = false
			}
		}
	}
	if open {
		out = append(out, Silence{clamp(start), duration})
	}
	kept := out[:0]
	for _, s := range out {
		if s.End > s.Start {
			kept = append(kept, s)
		}
	}
	return kept
}

// BuildEDL turns the silences of a recording into an EDL.
//
//   - A silence at the start or the end becomes a cut.
//   - An inner silence of at least min_pause becomes a shorten segment that keeps keep_pause.
//   - A short voiced part between two silences becomes a filler candidate:
//     a suggestion with low confidence that the render does not apply.
func BuildEDL(silences []Silence, duration float64, s edl.Settings) edl.EDL {
	minPause := float64(s.MinPauseMS) / 1000
	keep := float64(s.KeepPauseMS) / 1000
	e := edl.EDL{Version: edl.Version, Source: duration, Settings: s, Segments: []edl.Segment{}}

	sorted := append([]Silence(nil), silences...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })
	// Keep only the silences that the rules below use, so a filler candidate
	// always sits between two segments.
	var use []edl.Segment
	for _, sl := range sorted {
		start, end := math.Max(0, sl.Start), math.Min(duration, sl.End)
		if end <= start {
			continue
		}
		seg := edl.Segment{Start: start, End: end, Confidence: 1}
		switch {
		case start <= edgeTolerance:
			seg.Start, seg.Action, seg.Reason = 0, edl.ActionCut, edl.ReasonLeadingSilence
		case end >= duration-edgeTolerance:
			seg.End, seg.Action, seg.Reason = duration, edl.ActionCut, edl.ReasonTrailingSilence
		case end-start >= minPause:
			seg.Action, seg.Keep, seg.Reason = edl.ActionShorten, keep, edl.ReasonPause
		default:
			continue
		}
		if n := len(use); n > 0 && seg.Start < use[n-1].End {
			continue // overlapping input: the first silence wins
		}
		use = append(use, seg)
	}
	for i, seg := range use {
		if i > 0 {
			prev := use[i-1]
			if gap := seg.Start - prev.End; gap > 0 && gap < fillerMax {
				e.Segments = append(e.Segments, edl.Segment{
					Start: prev.End, End: seg.Start,
					Action: edl.ActionCut, Reason: edl.ReasonFillerCandidate,
					Confidence: fillerConfidence, Suggestion: true,
				})
			}
		}
		e.Segments = append(e.Segments, seg)
	}
	return e
}

// DetectSilences runs ffmpeg silencedetect on the master file. progress gets
// values from 0 to 1 and may be nil. duration is the length of the file.
//
// The call uses the same input hardening as ToMaster: no stdin, no shell, only
// the file protocol, a fixed input demuxer, a file: prefix and a timeout.
// The command only reads the file: its output goes to the null muxer.
func DetectSilences(ctx context.Context, ffmpegPath, file string, duration time.Duration, s edl.Settings, progress func(float64)) ([]Silence, error) {
	ctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	filter := fmt.Sprintf("silencedetect=noise=%gdB:d=%g", s.ThresholdDB, float64(s.MinPauseMS)/1000)
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-nostdin", "-hide_banner", "-nostats", "-protocol_whitelist", "file",
		"-f", "wav", "-i", "file:"+file,
		"-vn", "-af", filter, "-f", "null", "-progress", "pipe:1", "-")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	total := duration.Seconds()
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := sc.Text()
		if progress == nil || !strings.HasPrefix(line, "out_time_us=") {
			continue
		}
		us, err := strconv.ParseFloat(strings.TrimPrefix(line, "out_time_us="), 64)
		if err != nil || total <= 0 {
			continue
		}
		progress(math.Max(0, math.Min(1, us/1e6/total)))
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w: %s", err, tail(errb.String(), 400))
	}
	if progress != nil {
		progress(1)
	}
	return parseSilences(errb.String(), total), nil
}

// Detect finds the long pauses in the master file and returns the EDL.
// It does not change the file.
func Detect(ctx context.Context, ffmpegPath, ffprobePath, file string, s edl.Settings, progress func(float64)) (edl.EDL, error) {
	info, err := Probe(ctx, ffprobePath, file)
	if err != nil {
		return edl.EDL{}, err
	}
	if info.Duration <= 0 {
		return edl.EDL{}, fmt.Errorf("the recording is empty")
	}
	silences, err := DetectSilences(ctx, ffmpegPath, file, info.Duration, s, progress)
	if err != nil {
		return edl.EDL{}, err
	}
	e := BuildEDL(silences, info.Duration.Seconds(), s)
	if err := e.Validate(); err != nil {
		return edl.EDL{}, err
	}
	return e, nil
}
