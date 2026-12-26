package provider

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// TestWhisperIntegration runs the real whisper.cpp on a short speech file. CI
// skips it: it needs a model and a speech sample on the local machine.
//
//	VOICEOVER_STUDIO_ASR_MODEL=<model file> VOICEOVER_STUDIO_ASR_SAMPLE=<audio file> \
//	  go test ./internal/provider -run TestWhisperIntegration -v
//
// VOICEOVER_STUDIO_ASR_BINARY and VOICEOVER_STUDIO_ASR_LANGUAGE are optional.
func TestWhisperIntegration(t *testing.T) {
	model := os.Getenv("VOICEOVER_STUDIO_ASR_MODEL")
	if model == "" {
		t.Skip("VOICEOVER_STUDIO_ASR_MODEL is not set")
	}
	sample := os.Getenv("VOICEOVER_STUDIO_ASR_SAMPLE")
	if sample == "" {
		t.Skip("VOICEOVER_STUDIO_ASR_SAMPLE is not set")
	}
	binary := os.Getenv("VOICEOVER_STUDIO_ASR_BINARY")
	if binary == "" {
		binary = defaultWhisperBinary
	}
	for _, tool := range []string{binary, defaultFFmpeg} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	p, err := NewASR(ASROptions{
		Name: NameWhisperCPP, Binary: binary, Model: model,
		Language: os.Getenv("VOICEOVER_STUDIO_ASR_LANGUAGE"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	words, err := p.Transcribe(ctx, sample, TranscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(words) == 0 {
		t.Fatal("no words")
	}
	prev := 0.0
	for _, w := range words {
		if w.Text == "" || w.End < w.Start || w.Start < prev-0.5 {
			t.Fatalf("bad word %+v after %.2f", w, prev)
		}
		prev = w.Start
	}
	t.Logf("%d words, first %+v", len(words), words[0])
}
