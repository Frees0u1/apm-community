package pipeline

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"voiceover-studio/internal/edl"
)

var testSettings = edl.Settings{MinPauseMS: 700, KeepPauseMS: 300, ThresholdDB: -40}

func TestParseSilences(t *testing.T) {
	stderr := `[silencedetect @ 0x1] silence_start: 1.0005
[silencedetect @ 0x1] silence_end: 3.0001 | silence_duration: 2.0
[silencedetect @ 0x1] silence_start: 5.5
size=N/A time=00:00:06.00 bitrate=N/A speed=300x
`
	got := parseSilences(stderr, 6)
	want := []Silence{{1.0005, 3.0001}, {5.5, 6}} // the last silence has no end
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("silence %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestParseSilencesEdges(t *testing.T) {
	// A negative start (rounding), an end past the file, and an empty span.
	stderr := "silence_start: -0.0013\nsilence_end: 1.5 | silence_duration: 1.5\n" +
		"silence_start: 4\nsilence_end: 9 | silence_duration: 5\n" +
		"silence_start: 2\nsilence_end: 2 | silence_duration: 0\n"
	got := parseSilences(stderr, 5)
	want := []Silence{{0, 1.5}, {4, 5}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := parseSilences("no silence here", 5); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestBuildEDLLeadingTrailingAndPause(t *testing.T) {
	sil := []Silence{{0, 0.8}, {3, 5}, {9.2, 10}}
	e := BuildEDL(sil, 10, testSettings)
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(e.Segments) != 3 {
		t.Fatalf("segments = %+v", e.Segments)
	}
	lead, pause, trail := e.Segments[0], e.Segments[1], e.Segments[2]
	if lead.Action != edl.ActionCut || lead.Reason != edl.ReasonLeadingSilence || lead.Start != 0 || lead.End != 0.8 {
		t.Errorf("leading = %+v", lead)
	}
	if pause.Action != edl.ActionShorten || pause.Reason != edl.ReasonPause || pause.Keep != 0.3 {
		t.Errorf("pause = %+v", pause)
	}
	if trail.Action != edl.ActionCut || trail.Reason != edl.ReasonTrailingSilence || trail.End != 10 {
		t.Errorf("trailing = %+v", trail)
	}
	for _, s := range e.Segments {
		if s.Suggestion {
			t.Errorf("segment %+v must not be a suggestion", s)
		}
	}
}

func TestBuildEDLShortSilenceIsIgnored(t *testing.T) {
	e := BuildEDL([]Silence{{3, 3.5}}, 10, testSettings)
	if len(e.Segments) != 0 {
		t.Fatalf("segments = %+v", e.Segments)
	}
	if e.Segments == nil {
		t.Error("segments must be an empty list, not null, in the JSON file")
	}
}

func TestBuildEDLFillerCandidate(t *testing.T) {
	// A 200 ms voiced burst between two long pauses.
	e := BuildEDL([]Silence{{2, 3}, {3.2, 4.5}}, 10, testSettings)
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(e.Segments) != 3 {
		t.Fatalf("segments = %+v", e.Segments)
	}
	f := e.Segments[1]
	if f.Reason != edl.ReasonFillerCandidate || !f.Suggestion || f.Confidence > 0.3 || f.Action != edl.ActionCut {
		t.Errorf("filler = %+v", f)
	}
	if math.Abs(f.Start-3) > 1e-9 || math.Abs(f.End-3.2) > 1e-9 {
		t.Errorf("filler span = %v..%v", f.Start, f.End)
	}
	// The time map does not remove the suggestion.
	removed := 0.0
	for _, r := range e.Removed() {
		removed += r.End - r.Start
	}
	want := (1 - 0.3) + (1.3 - 0.3)
	if math.Abs(removed-want) > 1e-9 {
		t.Errorf("removed = %v, want %v", removed, want)
	}
	if got := e.Map().ToOutput(3.2) - e.Map().ToOutput(3); math.Abs(got-0.2) > 1e-9 {
		t.Errorf("filler length in the output = %v, want 0.2", got)
	}
	// A longer voiced part is no candidate.
	e = BuildEDL([]Silence{{2, 3}, {3.6, 4.5}}, 10, testSettings)
	if len(e.Segments) != 2 {
		t.Errorf("segments = %+v", e.Segments)
	}
}

func TestBuildEDLWholeFileSilent(t *testing.T) {
	e := BuildEDL([]Silence{{0, 5}}, 5, testSettings)
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(e.Segments) != 1 || e.Segments[0].Reason != edl.ReasonLeadingSilence {
		t.Errorf("segments = %+v", e.Segments)
	}
}

// writeSample makes a 48 kHz mono WAV file. The tone is voiced inside the windows only.
func writeSample(t *testing.T, ffmpeg, path string, total float64, voiced [][2]float64) {
	t.Helper()
	gate := ""
	for i, w := range voiced {
		if i > 0 {
			gate += "+"
		}
		gate += fmt.Sprintf("between(t,%g,%g)", w[0], w[1])
	}
	expr := fmt.Sprintf("aevalsrc='0.5*sin(2*PI*440*t)*(%s)':d=%g:s=48000", gate, total)
	out, err := exec.Command(ffmpeg, "-nostdin", "-y", "-f", "lavfi", "-i", expr,
		"-ac", "1", "-c:a", "pcm_s16le", path).CombinedOutput()
	if err != nil {
		t.Fatalf("make sample: %v\n%s", err, out)
	}
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

// AC-1: tone, 2 s silence, tone.
func TestDetectPause(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	file := filepath.Join(t.TempDir(), "master.wav")
	writeSample(t, ffmpeg, file, 4, [][2]float64{{0, 1}, {3, 4}})

	var last float64
	e, err := Detect(context.Background(), ffmpeg, ffprobe, file, testSettings, func(p float64) { last = p })
	if err != nil {
		t.Fatal(err)
	}
	if last != 1 {
		t.Errorf("last progress = %v, want 1", last)
	}
	if len(e.Segments) != 1 {
		t.Fatalf("segments = %+v", e.Segments)
	}
	s := e.Segments[0]
	if s.Action != edl.ActionShorten || s.Reason != edl.ReasonPause || !near(s.Keep, 0.3, 1e-9) {
		t.Errorf("segment = %+v", s)
	}
	if !near(s.Start, 1, 0.05) || !near(s.End, 3, 0.05) {
		t.Errorf("span = %v..%v, want about 1..3", s.Start, s.End)
	}
	m := e.Map()
	// After the time map, the silence lasts the kept pause length.
	got := m.ToOutput(s.End) - m.ToOutput(s.Start)
	if !near(got, 0.3, 0.05) {
		t.Errorf("silence in the output = %v, want 0.3 +- 0.05", got)
	}
	if !near(m.OutputDuration(), e.Source-(s.End-s.Start)+0.3, 0.05) {
		t.Errorf("output duration = %v", m.OutputDuration())
	}
}

// AC-2: leading and trailing silence.
func TestDetectLeadingTrailing(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	file := filepath.Join(t.TempDir(), "master.wav")
	writeSample(t, ffmpeg, file, 5, [][2]float64{{1, 4}})
	e, err := Detect(context.Background(), ffmpeg, ffprobe, file, testSettings, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Segments) != 2 {
		t.Fatalf("segments = %+v", e.Segments)
	}
	lead, trail := e.Segments[0], e.Segments[1]
	if lead.Reason != edl.ReasonLeadingSilence || lead.Action != edl.ActionCut || lead.Start != 0 || !near(lead.End, 1, 0.05) {
		t.Errorf("leading = %+v", lead)
	}
	if trail.Reason != edl.ReasonTrailingSilence || trail.Action != edl.ActionCut || !near(trail.Start, 4, 0.05) || !near(trail.End, e.Source, 1e-9) {
		t.Errorf("trailing = %+v", trail)
	}
}

// AC-3 with real audio: a short burst between two pauses.
func TestDetectFillerCandidate(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	file := filepath.Join(t.TempDir(), "master.wav")
	writeSample(t, ffmpeg, file, 5, [][2]float64{{0, 1}, {2, 2.2}, {3.2, 5}})
	e, err := Detect(context.Background(), ffmpeg, ffprobe, file, testSettings, nil)
	if err != nil {
		t.Fatal(err)
	}
	var found *edl.Segment
	for i := range e.Segments {
		if e.Segments[i].Reason == edl.ReasonFillerCandidate {
			found = &e.Segments[i]
		}
	}
	if found == nil {
		t.Fatalf("no filler candidate in %+v", e.Segments)
	}
	if !found.Suggestion || found.Confidence > 0.3 {
		t.Errorf("filler = %+v", *found)
	}
	for _, r := range e.Removed() {
		if r.Start < found.End && found.Start < r.End {
			t.Errorf("removed %v touches the suggestion %+v", r, *found)
		}
	}
}

// AC-6: detection never changes the stored files.
func TestDetectLeavesSourceUnchanged(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	dir := t.TempDir()
	master := filepath.Join(dir, "master.wav")
	original := filepath.Join(dir, "original.webm")
	writeSample(t, ffmpeg, master, 4, [][2]float64{{0, 1}, {3, 4}})
	if err := os.WriteFile(original, []byte("original bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := func(p string) [32]byte {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return sha256.Sum256(b)
	}
	before := [2][32]byte{sum(master), sum(original)}
	if _, err := Detect(context.Background(), ffmpeg, ffprobe, master, testSettings, nil); err != nil {
		t.Fatal(err)
	}
	if after := [2][32]byte{sum(master), sum(original)}; after != before {
		t.Error("detection changed master.wav or the original")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("detection left extra files: %v", entries)
	}
}

// A relative data folder with a colon in its name must not read as a protocol name.
func TestDetectColonInRelativePath(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "takes:2026"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSample(t, ffmpeg, filepath.Join(root, "takes:2026", "master.wav"), 4, [][2]float64{{0, 1}, {3, 4}})
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	e, err := Detect(context.Background(), ffmpeg, ffprobe, "takes:2026/master.wav", testSettings, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Segments) != 1 {
		t.Errorf("segments = %+v", e.Segments)
	}
}

func TestDetectErrors(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	dir := t.TempDir()
	if _, err := Detect(context.Background(), ffmpeg, ffprobe, filepath.Join(dir, "missing.wav"), testSettings, nil); err == nil {
		t.Error("want error for a missing file")
	}
	bad := filepath.Join(dir, "bad.wav")
	if err := os.WriteFile(bad, []byte("not audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := DetectSilences(context.Background(), ffmpeg, bad, time.Second, testSettings, nil); err == nil {
		t.Error("want error for a file that is not audio")
	}
}

// The detector reads the file with the wav demuxer and the file protocol only,
// so a playlist that is named like a master file is not followed.
func TestDetectRejectsDisguisedInput(t *testing.T) {
	ffmpeg, _ := tools(t)
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.wav")
	writeSample(t, ffmpeg, secret, 1, [][2]float64{{0, 1}})
	disguised := filepath.Join(dir, "master.wav")
	if err := os.WriteFile(disguised, []byte("ffconcat version 1.0\nfile '"+secret+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := DetectSilences(context.Background(), ffmpeg, disguised, time.Second, testSettings, nil); err == nil {
		t.Fatal("want error for a concat file named master.wav")
	}
}
