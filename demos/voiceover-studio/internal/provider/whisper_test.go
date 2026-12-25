package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// AC-1: stored whisper.cpp output becomes timed words.
func TestParseWhisperJSON(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "whisper_en.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseWhisperJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	want := []Word{
		{"Um", 0.42, 0.9},
		{"welcome", 0.9, 1.35},
		{"to", 1.35, 1.6},
		{"the", 1.8, 2.3},
		{"demo.", 2.3, 2.9},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

func TestParseWhisperJSONErrors(t *testing.T) {
	tests := map[string]string{
		"not json":         `{"transcription": [`,
		"empty":            ``,
		"no transcription": `{"result": {}}`,
		"wrong type":       `{"transcription": "x"}`,
		"end before start": `{"transcription":[{"offsets":{"from":900,"to":100},"text":" a"}]}`,
		"negative start":   `{"transcription":[{"offsets":{"from":-5,"to":100},"text":" a"}]}`,
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			if w, err := parseWhisperJSON([]byte(in)); err == nil {
				t.Fatalf("want error, got %v", w)
			}
		})
	}
	if w, err := parseWhisperJSON([]byte(`{"transcription": []}`)); err != nil || len(w) != 0 {
		t.Errorf("empty transcription gave %v, %v", w, err)
	}
}

func TestNewASRWhisperNeedsModel(t *testing.T) {
	if _, err := NewASR(ASROptions{Name: NameWhisperCPP}); err == nil {
		t.Fatal("want error without a model")
	}
	p, err := NewASR(ASROptions{Name: NameWhisperCPP, Model: "m.bin"})
	if err != nil {
		t.Fatal(err)
	}
	w := p.(*whisperCPP)
	if w.binary != "whisper-cli" || w.ffmpeg != "ffmpeg" || w.language != "auto" {
		t.Errorf("defaults = %+v", w)
	}
}

// AC-6: the ffmpeg input has the file: prefix and the file-only whitelist.
func TestFFmpegArgs(t *testing.T) {
	args := ffmpegArgs("/in/master.wav", "/tmp/x/input.wav")
	joined := " " + strings.Join(args, " ") + " "
	for _, want := range []string{" -nostdin ", " -protocol_whitelist file ", " -i file:/in/master.wav ", " -ar 16000 ", " -ac 1 ", " file:/tmp/x/input.wav "} {
		if !strings.Contains(joined, want) {
			t.Errorf("args lack %q: %v", want, args)
		}
	}
	// A path that starts with "-" cannot pass as an option.
	if a := ffmpegArgs("-evil.wav", "o.wav"); !strings.Contains(strings.Join(a, " "), "-i file:-evil.wav") {
		t.Errorf("args = %v", a)
	}
}

func TestWhisperArgs(t *testing.T) {
	w := &whisperCPP{model: "m.bin", language: "zh", prompt: "Grab; rm -rf"}
	args := w.whisperArgs("in.wav", "/tmp/x/out")
	if !reflect.DeepEqual(args[:4], []string{"-m", "m.bin", "-f", "in.wav"}) {
		t.Errorf("args = %v", args)
	}
	if args[len(args)-2] != "--prompt" || args[len(args)-1] != "Grab; rm -rf" {
		t.Errorf("the prompt is not one argument: %v", args)
	}
	w.prompt = ""
	for _, a := range w.whisperArgs("in.wav", "o") {
		if a == "--prompt" {
			t.Error("empty prompt must add no option")
		}
	}
}

// stubTools writes a fake ffmpeg and a fake whisper.cpp, and returns their paths.
// The fake whisper.cpp copies the stored JSON to the "-of" prefix and records
// its working folder in logFile.
func stubTools(t *testing.T, whisperBody string) (ffmpeg, whisper, logFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs need a POSIX shell")
	}
	dir := t.TempDir()
	logFile = filepath.Join(dir, "log")
	ffmpeg = filepath.Join(dir, "ffmpeg")
	whisper = filepath.Join(dir, "whisper")
	ff := "#!/bin/sh\nfor last; do :; done\nout=${last#file:}\necho \"$out\" >> '" + logFile + "'\n: > \"$out\"\n"
	if err := os.WriteFile(ffmpeg, []byte(ff), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(whisper, []byte("#!/bin/sh\n"+whisperBody), 0o755); err != nil {
		t.Fatal(err)
	}
	return ffmpeg, whisper, logFile
}

func TestTranscribeRunsBothToolsAndCleansUp(t *testing.T) {
	src, err := filepath.Abs(filepath.Join("testdata", "whisper_en.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Find the value after -of and write the stored JSON there.
	body := "while [ $# -gt 0 ]; do if [ \"$1\" = -of ]; then p=$2; fi; shift; done\ncp '" + src + "' \"$p.json\"\n"
	ffmpeg, whisper, logFile := stubTools(t, body)
	p, err := NewASR(ASROptions{Name: NameWhisperCPP, Binary: whisper, Model: "m.bin", FFmpeg: ffmpeg})
	if err != nil {
		t.Fatal(err)
	}
	words, err := p.Transcribe(context.Background(), "master.wav")
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 5 || words[0].Text != "Um" {
		t.Errorf("words = %v", words)
	}
	log, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	wav := strings.TrimSpace(string(log))
	if wav == "" {
		t.Fatal("ffmpeg stub did not run")
	}
	if _, err := os.Stat(filepath.Dir(wav)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temporary folder %s was not removed: %v", filepath.Dir(wav), err)
	}
}

func TestTranscribeFailureCleansUp(t *testing.T) {
	ffmpeg, whisper, logFile := stubTools(t, "echo boom >&2\nexit 3\n")
	p, err := NewASR(ASROptions{Name: NameWhisperCPP, Binary: whisper, Model: "m.bin", FFmpeg: ffmpeg})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Transcribe(context.Background(), "master.wav")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	log, _ := os.ReadFile(logFile)
	if dir := filepath.Dir(strings.TrimSpace(string(log))); dir != "." {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("temporary folder %s was not removed", dir)
		}
	}
}

func TestTranscribeMissingOutput(t *testing.T) {
	ffmpeg, whisper, _ := stubTools(t, "exit 0\n")
	p, _ := NewASR(ASROptions{Name: NameWhisperCPP, Binary: whisper, Model: "m.bin", FFmpeg: ffmpeg})
	if _, err := p.Transcribe(context.Background(), "master.wav"); err == nil {
		t.Fatal("want error when whisper.cpp writes no file")
	}
}

func TestTranscribeMissingBinary(t *testing.T) {
	p, _ := NewASR(ASROptions{Name: NameWhisperCPP, Binary: "/nonexistent/whisper", Model: "m.bin", FFmpeg: "/nonexistent/ffmpeg"})
	if _, err := p.Transcribe(context.Background(), "master.wav"); err == nil {
		t.Fatal("want error")
	}
}
