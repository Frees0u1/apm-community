package pipeline

import (
	"context"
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

func TestToMasterBadInput(t *testing.T) {
	ffmpeg, _ := tools(t)
	dir := t.TempDir()
	if err := ToMaster(context.Background(), ffmpeg, filepath.Join(dir, "missing.webm"), filepath.Join(dir, "m.wav")); err == nil {
		t.Fatal("want error")
	}
}
