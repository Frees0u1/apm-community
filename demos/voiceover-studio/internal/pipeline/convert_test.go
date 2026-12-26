package pipeline

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func tools(t *testing.T) (string, string) {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	fp, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not on PATH")
	}
	return ff, fp
}

// makeSample writes a 1.5 s stereo 44.1 kHz sine tone with the given encoder.
func makeSample(t *testing.T, ffmpeg, path string, codec string) {
	t.Helper()
	out, err := exec.Command(ffmpeg, "-nostdin", "-y", "-f", "lavfi",
		"-i", "sine=frequency=440:duration=1.5:sample_rate=44100",
		"-ac", "2", "-c:a", codec, path).CombinedOutput()
	if err != nil {
		t.Fatalf("make sample: %v\n%s", err, out)
	}
}

func TestToMaster(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	cases := []struct{ name, file, codec string }{
		{"webm-opus", "in.webm", "libopus"},
		{"mp4-aac", "in.mp4", "aac"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, c.file)
			dst := filepath.Join(dir, "master.wav")
			makeSample(t, ffmpeg, src, c.codec)
			want, err := Probe(context.Background(), ffprobe, src)
			if err != nil {
				t.Fatal(err)
			}
			if err := ToMaster(context.Background(), ffmpeg, src, dst); err != nil {
				t.Fatal(err)
			}
			got, err := Probe(context.Background(), ffprobe, dst)
			if err != nil {
				t.Fatal(err)
			}
			if got.SampleRate != 48000 || got.Channels != 1 {
				t.Errorf("master = %+v", got)
			}
			diff := got.Duration - want.Duration
			if diff < 0 {
				diff = -diff
			}
			if diff > 100*time.Millisecond {
				t.Errorf("duration %v, source %v", got.Duration, want.Duration)
			}
		})
	}
}

// A text file that names another file must not be read as a playlist.
func TestToMasterRejectsDisguisedInput(t *testing.T) {
	ffmpeg, _ := tools(t)
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.wav")
	makeSample(t, ffmpeg, secret, "pcm_s16le")
	src := filepath.Join(dir, "original.webm")
	if err := os.WriteFile(src, []byte("ffconcat version 1.0\nfile '"+secret+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "master.wav")
	if err := ToMaster(context.Background(), ffmpeg, src, dst); err == nil {
		t.Fatal("want error for a concat file named .webm")
	}
}

// A colon in a folder name must not read as a protocol name.
func TestToMasterColonInPath(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	dir := filepath.Join(t.TempDir(), "takes:2026")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "original.webm")
	dst := filepath.Join(dir, "master.wav")
	makeSample(t, ffmpeg, src, "libopus")
	if err := ToMaster(context.Background(), ffmpeg, src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := Probe(context.Background(), ffprobe, dst); err != nil {
		t.Fatal(err)
	}
}

// The master file is cut at the length limit.
func TestToMasterLengthLimit(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	old := maxSeconds
	maxSeconds = 1
	defer func() { maxSeconds = old }()
	dir := t.TempDir()
	src := filepath.Join(dir, "original.webm")
	dst := filepath.Join(dir, "master.wav")
	makeSample(t, ffmpeg, src, "libopus") // 1.5 s
	if err := ToMaster(context.Background(), ffmpeg, src, dst); err != nil {
		t.Fatal(err)
	}
	got, err := Probe(context.Background(), ffprobe, dst)
	if err != nil {
		t.Fatal(err)
	}
	if got.Duration > 1100*time.Millisecond {
		t.Errorf("duration = %v, want at most 1 s", got.Duration)
	}
}

func TestToMasterUnknownExtension(t *testing.T) {
	ffmpeg, _ := tools(t)
	if err := ToMaster(context.Background(), ffmpeg, "x.txt", "y.wav"); err == nil {
		t.Fatal("want error")
	}
}

func TestToMasterBadInput(t *testing.T) {
	ffmpeg, _ := tools(t)
	dir := t.TempDir()
	if err := ToMaster(context.Background(), ffmpeg, filepath.Join(dir, "missing.webm"), filepath.Join(dir, "m.wav")); err == nil {
		t.Fatal("want error")
	}
}

// pcm decodes a file to raw 16-bit samples with ffmpeg.
func pcm(t *testing.T, ffmpeg, file string) []byte {
	t.Helper()
	out, err := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-i", file, "-f", "s16le", "-").Output()
	if err != nil {
		t.Fatalf("decode %s: %v", file, err)
	}
	return out
}

// The preview has the same format and the same samples as the master file.
func TestToPreviewSampleExact(t *testing.T) {
	ffmpeg, ffprobe := tools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "in.webm")
	master := filepath.Join(dir, "master.wav")
	preview := filepath.Join(dir, "preview.flac")
	makeSample(t, ffmpeg, src, "libopus")
	if err := ToMaster(context.Background(), ffmpeg, src, master); err != nil {
		t.Fatal(err)
	}
	if err := ToPreview(context.Background(), ffmpeg, master, preview); err != nil {
		t.Fatal(err)
	}
	want, err := Probe(context.Background(), ffprobe, master)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Probe(context.Background(), ffprobe, preview)
	if err != nil {
		t.Fatal(err)
	}
	if got.SampleRate != want.SampleRate || got.Channels != want.Channels {
		t.Errorf("preview = %+v, master = %+v", got, want)
	}
	a, b := pcm(t, ffmpeg, master), pcm(t, ffmpeg, preview)
	if len(a) == 0 || !bytes.Equal(a, b) {
		t.Errorf("samples differ: master %d bytes, preview %d bytes", len(a), len(b))
	}
}

func TestToPreviewBadInput(t *testing.T) {
	ffmpeg, _ := tools(t)
	dir := t.TempDir()
	if err := ToPreview(context.Background(), ffmpeg, filepath.Join(dir, "missing.wav"), filepath.Join(dir, "p.flac")); err == nil {
		t.Fatal("want error")
	}
}
