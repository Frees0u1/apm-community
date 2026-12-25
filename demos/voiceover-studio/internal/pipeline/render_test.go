package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"voiceover-studio/internal/edl"
)

var testRender = RenderSettings{CrossfadeMS: 20, TargetLUFS: -16}

// ivs makes intervals from start and end pairs.
func ivs(pairs ...[2]float64) []edl.Interval {
	out := make([]edl.Interval, len(pairs))
	for i, p := range pairs {
		out[i] = edl.Interval{Start: p[0], End: p[1]}
	}
	return out
}

func sumKept(kept []edl.Interval) float64 {
	t := 0.0
	for _, k := range kept {
		t += k.End - k.Start
	}
	return t
}

func TestFilterGraphSingleInterval(t *testing.T) {
	g, joins, err := FilterGraph(ivs([2]float64{1, 5}), testRender)
	if err != nil {
		t.Fatal(err)
	}
	if joins != 0 || strings.Contains(g, "acrossfade") || strings.Contains(g, "concat") {
		t.Errorf("one interval needs no join: %s", g)
	}
	if !strings.Contains(g, "atrim=start=1.000000:end=5.000000") || !strings.Contains(g, "loudnorm=I=-16:TP=-1.5:LRA=11[out]") {
		t.Errorf("graph = %s", g)
	}
}

func TestFilterGraphJoins(t *testing.T) {
	// 20 ms crossfade: a piece of 0.03 s is shorter than 2 x 20 ms and joins with concat.
	kept := ivs([2]float64{0, 1}, [2]float64{2, 2.03}, [2]float64{3, 4}, [2]float64{5, 6})
	g, joins, err := FilterGraph(kept, testRender)
	if err != nil {
		t.Fatal(err)
	}
	// Only the join with the short piece uses concat. The joined stream is long
	// after it, so the two joins after it use a crossfade.
	if n := strings.Count(g, "acrossfade=d=0.020000:c1=tri:c2=tri"); n != 2 || joins != 2 {
		t.Errorf("acrossfade joins = %d (reported %d), want 2: %s", n, joins, g)
	}
	if n := strings.Count(g, "concat=n=2:v=0:a=1"); n != 1 {
		t.Errorf("concat joins = %d, want 1: %s", n, g)
	}
	if strings.Count(g, "atrim=") != 4 {
		t.Errorf("want 4 pieces: %s", g)
	}
}

func TestRenderedSeconds(t *testing.T) {
	// 3.03 s kept. The 0.03 s piece joins with concat, the other two joins crossfade.
	kept := ivs([2]float64{0, 1}, [2]float64{2, 2.03}, [2]float64{3, 4}, [2]float64{5, 6})
	if got := RenderedSeconds(kept, testRender); !near(got, 3.03-2*0.02, 1e-9) {
		t.Errorf("got %v, want %v", got, 3.03-2*0.02)
	}
	if got := RenderedSeconds(ivs([2]float64{1, 5}), testRender); got != 4 {
		t.Errorf("one interval: got %v, want 4", got)
	}
	if got := RenderedSeconds(nil, testRender); got != 0 {
		t.Errorf("no interval: got %v, want 0", got)
	}
}

func TestFilterGraphInvalid(t *testing.T) {
	if _, _, err := FilterGraph(nil, testRender); err == nil {
		t.Error("want an error for no interval")
	}
	if _, _, err := FilterGraph(ivs([2]float64{3, 3}), testRender); err == nil {
		t.Error("want an error for an empty interval")
	}
	if _, _, err := FilterGraph(ivs([2]float64{0, 1}), RenderSettings{CrossfadeMS: 0, TargetLUFS: -16}); err == nil {
		t.Error("want an error for no crossfade")
	}
}

// A fixture of 8 s: tones at 0-2, 3-5 and 6-8 with silence between.
func renderFixture(t *testing.T) (ffmpeg, ffprobe, master string) {
	t.Helper()
	ffmpeg, ffprobe = tools(t)
	master = filepath.Join(t.TempDir(), "master.wav")
	writeSample(t, ffmpeg, master, 8, [][2]float64{{0, 2}, {3, 5}, {6, 8}})
	return ffmpeg, ffprobe, master
}

// AC-2: the output duration is the sum of the kept intervals, within the crossfades.
func TestRenderDurationAndRate(t *testing.T) {
	ffmpeg, ffprobe, master := renderFixture(t)
	kept := ivs([2]float64{0, 2}, [2]float64{3, 5}, [2]float64{6, 8})
	out := filepath.Join(t.TempDir(), "out.wav")
	if err := Render(context.Background(), ffmpeg, master, out, kept, testRender); err != nil {
		t.Fatal(err)
	}
	info, err := Probe(context.Background(), ffprobe, out)
	if err != nil {
		t.Fatal(err)
	}
	const joins, d = 2, 0.02
	sum := sumKept(kept)
	if got := info.Duration.Seconds(); !near(got, sum, joins*d+0.02) {
		t.Errorf("duration = %v, want %v within %v", got, sum, joins*d+0.02)
	}
	// Each crossfade shortens the result by its own length.
	if got := info.Duration.Seconds(); !near(got, sum-joins*d, 0.03) {
		t.Errorf("duration = %v, want about %v", got, sum-joins*d)
	}
	// The number that the page shows is the real length of the file.
	if got, want := info.Duration.Seconds(), RenderedSeconds(kept, testRender); !near(got, want, 0.01) {
		t.Errorf("duration = %v, RenderedSeconds = %v", got, want)
	}
	if info.SampleRate != 48000 || info.Channels != 1 {
		t.Errorf("format = %d Hz, %d channels; want 48000 Hz, 1 channel", info.SampleRate, info.Channels)
	}
}

func TestRenderShortPieceAndSingleInterval(t *testing.T) {
	ffmpeg, ffprobe, master := renderFixture(t)
	tests := []struct {
		name string
		kept []edl.Interval
	}{
		{"one interval", ivs([2]float64{1, 4})},
		{"short piece", ivs([2]float64{0, 1}, [2]float64{1.5, 1.53}, [2]float64{3.2, 4.5})},
		{"short first piece", ivs([2]float64{0, 0.03}, [2]float64{3, 5})},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.wav")
			if err := Render(context.Background(), ffmpeg, master, out, tc.kept, testRender); err != nil {
				t.Fatal(err)
			}
			info, err := Probe(context.Background(), ffprobe, out)
			if err != nil {
				t.Fatal(err)
			}
			_, joins, _ := FilterGraph(tc.kept, testRender)
			if got, sum := info.Duration.Seconds(), sumKept(tc.kept); !near(got, sum, float64(joins)*0.02+0.02) {
				t.Errorf("duration = %v, want %v", got, sum)
			}
		})
	}
}

var integratedRe = regexp.MustCompile(`I:\s+(-?[0-9.]+) LUFS`)

// The loudness of the result is near the target.
func TestRenderLoudness(t *testing.T) {
	ffmpeg, _, master := renderFixture(t)
	out := filepath.Join(t.TempDir(), "out.wav")
	s := RenderSettings{CrossfadeMS: 20, TargetLUFS: -20}
	if err := Render(context.Background(), ffmpeg, master, out, ivs([2]float64{0, 2}, [2]float64{3, 5}), s); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ffmpeg, "-nostdin", "-hide_banner", "-i", out, "-af", "ebur128", "-f", "null", "-")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("measure: %v\n%s", err, errb.String())
	}
	all := integratedRe.FindAllStringSubmatch(errb.String(), -1)
	if len(all) == 0 {
		t.Fatalf("no loudness in output:\n%s", errb.String())
	}
	got, _ := strconv.ParseFloat(all[len(all)-1][1], 64)
	if !near(got, -20, 2) {
		t.Errorf("integrated loudness = %v LUFS, want about -20", got)
	}
}

func TestRenderLeavesMasterUnchanged(t *testing.T) {
	ffmpeg, _, master := renderFixture(t)
	before, _ := os.ReadFile(master)
	out := filepath.Join(t.TempDir(), "out.wav")
	if err := Render(context.Background(), ffmpeg, master, out, ivs([2]float64{0, 2}, [2]float64{3, 5}), testRender); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(master)
	if sha256.Sum256(before) != sha256.Sum256(after) {
		t.Error("the render changed the master file")
	}
	// The filter script does not stay next to the output.
	entries, _ := os.ReadDir(filepath.Dir(out))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "filter-") {
			t.Errorf("left %s behind", e.Name())
		}
	}
}

func TestRenderColonInPath(t *testing.T) {
	ffmpeg, ffprobe, master := renderFixture(t)
	dir := filepath.Join(t.TempDir(), "a:b")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out:1.wav")
	if err := Render(context.Background(), ffmpeg, master, out, ivs([2]float64{0, 2}), testRender); err != nil {
		t.Fatal(err)
	}
	if _, err := Probe(context.Background(), ffprobe, out); err != nil {
		t.Fatal(err)
	}
}

func TestRenderErrors(t *testing.T) {
	ffmpeg, _, master := renderFixture(t)
	out := filepath.Join(t.TempDir(), "out.wav")
	if err := Render(context.Background(), ffmpeg, master, out, nil, testRender); err == nil {
		t.Error("want an error for no kept interval")
	}
	if err := Render(context.Background(), ffmpeg, filepath.Join(t.TempDir(), "absent.wav"), out, ivs([2]float64{0, 1}), testRender); err == nil {
		t.Error("want an error for a missing master file")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Render(ctx, ffmpeg, master, out, ivs([2]float64{0, 1}), testRender); err == nil {
		t.Error("want an error for a canceled context")
	}
}

func hasEncoder(t *testing.T, ffmpeg, name string) bool {
	t.Helper()
	out, err := exec.Command(ffmpeg, "-hide_banner", "-encoders").Output()
	return err == nil && bytes.Contains(out, []byte(name))
}

func TestEncodeMP3(t *testing.T) {
	ffmpeg, ffprobe, master := renderFixture(t)
	if !hasEncoder(t, ffmpeg, "libmp3lame") {
		t.Skip("ffmpeg has no libmp3lame")
	}
	dir := t.TempDir()
	wav, mp3 := filepath.Join(dir, "a.wav"), filepath.Join(dir, "a.mp3")
	if err := Render(context.Background(), ffmpeg, master, wav, ivs([2]float64{0, 2}, [2]float64{3, 5}), testRender); err != nil {
		t.Fatal(err)
	}
	if err := EncodeMP3(context.Background(), ffmpeg, wav, mp3); err != nil {
		t.Fatal(err)
	}
	info, err := Probe(context.Background(), ffprobe, mp3)
	if err != nil {
		t.Fatal(err)
	}
	want := 4 - 0.02
	if got := info.Duration.Seconds(); !near(got, want, 0.2) {
		t.Errorf("mp3 duration = %v, want about %v", got, want)
	}
	b, _ := os.ReadFile(mp3)
	if !(bytes.HasPrefix(b, []byte("ID3")) || (len(b) > 1 && b[0] == 0xFF)) {
		t.Error("the file does not look like an MP3 file")
	}
}

// A new ffmpeg may drop -filter_complex_script. Render then retries with -/filter_complex.
func TestRenderFlagFallback(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	fake := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\n" +
		"echo \"$@\" >> " + log + "\n" +
		"for a in \"$@\"; do\n" +
		"  if [ \"$a\" = \"-filter_complex_script\" ]; then echo \"Unrecognized option 'filter_complex_script'.\" >&2; exit 1; fi\n" +
		"  last=\"$a\"\n" +
		"done\n" +
		": > \"${last#file:}\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.wav")
	if err := Render(context.Background(), fake, "in.wav", out, ivs([2]float64{0, 1}), testRender); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "-filter_complex_script") || !strings.Contains(lines[1], "-/filter_complex") || strings.Contains(lines[1], "-filter_complex_script") {
		t.Errorf("calls = %q", lines)
	}
	if _, err := os.Stat(out); err != nil {
		t.Errorf("no output: %v", err)
	}
	// Another failure is not retried.
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho x >> "+log+"\necho 'Invalid data' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Remove(log)
	if err := Render(context.Background(), fake, "in.wav", out, ivs([2]float64{0, 1}), testRender); err == nil {
		t.Error("want an error")
	}
	calls, _ = os.ReadFile(log)
	if n := strings.Count(string(calls), "x\n"); n != 1 {
		t.Errorf("ffmpeg ran %d times, want 1", n)
	}
}

// A fake ffmpeg that has no libmp3lame gives the clear error. Another failure
// does not, even when ffmpeg prints the name libmp3lame in its stream map line.
func TestEncodeMP3NoEncoder(t *testing.T) {
	const streamMap = "Stream #0:0 -> #0:0 (pcm_s16le (native) -> mp3 (libmp3lame))"
	tests := []struct {
		name   string
		stderr string
		want   bool
	}{
		{"unknown encoder", "Unknown encoder 'libmp3lame'", true},
		{"encoder not found", "Encoder (codec mp3) not found for output stream #0:0", true},
		{"disk full", streamMap + "\nError writing trailer: No space left on device", false},
		{"write error", streamMap + "\nav_interleaved_write_frame(): Input/output error", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := filepath.Join(t.TempDir(), "ffmpeg")
			script := "#!/bin/sh\ncat >&2 <<'EOF'\n" + tc.stderr + "\nEOF\nexit 1\n"
			if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			err := EncodeMP3(context.Background(), fake, "in.wav", "out.mp3")
			if err == nil {
				t.Fatal("want an error")
			}
			if got := errors.Is(err, ErrNoMP3Encoder); got != tc.want {
				t.Errorf("errors.Is(ErrNoMP3Encoder) = %v, want %v (err: %v)", got, tc.want, err)
			}
		})
	}
}
