package provider

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewASR(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		wantErr bool // from the factory
		wantNC  bool // ErrNotConfigured from Transcribe
	}{
		{NameNone, false, true},
		{NameFake, false, false},
		{"bogus", true, false},
		{"", true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := NewASR(ASROptions{Name: tc.name})
			if (err != nil) != tc.wantErr {
				t.Fatalf("factory err = %v", err)
			}
			if err != nil {
				return
			}
			w, err := p.Transcribe(ctx, "x.wav", TranscribeOptions{})
			if errors.Is(err, ErrNotConfigured) != tc.wantNC {
				t.Fatalf("transcribe err = %v", err)
			}
			if !tc.wantNC && (err != nil || len(w) == 0) {
				t.Fatalf("fake gave %v, %v", w, err)
			}
		})
	}
}

func TestFakeASRWords(t *testing.T) {
	ctx := context.Background()
	p, err := NewASR(ASROptions{Name: NameFake})
	if err != nil {
		t.Fatal(err)
	}
	w, err := p.Transcribe(ctx, "x.wav", TranscribeOptions{})
	if err != nil || len(w) != 2 || w[0].Text != "hello" || w[1].Text != "world" {
		t.Fatalf("NewASR(fake) gave %v, %v", w, err)
	}

	words, err := LoadWords(strings.NewReader(`[{"text":"hi","start":0.1,"end":0.4},{"text":"there","start":0.5,"end":0.9}]`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := FakeASR{Words: words}.Transcribe(ctx, "x.wav", TranscribeOptions{})
	if err != nil || len(got) != 2 || got[0] != (Word{"hi", 0.1, 0.4}) || got[1].Text != "there" {
		t.Fatalf("FakeASR with words gave %v, %v", got, err)
	}
	// An empty, non-nil list is a real answer: no words.
	got, err = FakeASR{Words: []Word{}}.Transcribe(ctx, "x.wav", TranscribeOptions{})
	if err != nil || len(got) != 0 {
		t.Fatalf("FakeASR with an empty list gave %v, %v", got, err)
	}
	// The recorder keeps the hints of each call, also across value copies.
	rec := &Recorder{}
	f := FakeASR{Calls: rec}
	h := []string{"a", "b"}
	if _, err := f.Transcribe(ctx, "x.wav", TranscribeOptions{Hints: h}); err != nil {
		t.Fatal(err)
	}
	h[0] = "changed"
	if _, err := f.Transcribe(ctx, "x.wav", TranscribeOptions{}); err != nil {
		t.Fatal(err)
	}
	calls := rec.All()
	if len(calls) != 2 || len(calls[0].Hints) != 2 || calls[0].Hints[0] != "a" || len(calls[1].Hints) != 0 {
		t.Fatalf("recorded calls = %+v", calls)
	}
	if _, err := LoadWords(strings.NewReader(`{"text":"x"}`)); err == nil {
		t.Fatal("LoadWords accepted an object")
	}
}

func TestNewLLM(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		opts    LLMOptions
		wantErr bool
		wantNC  bool
	}{
		{"none", LLMOptions{Name: NameNone}, false, true},
		{"fake", LLMOptions{Name: NameFake}, false, false},
		{"bogus", LLMOptions{Name: "bogus"}, true, false},
		{"openai bad url", LLMOptions{Name: NameOpenAICompatible, BaseURL: "nope", Timeout: time.Second}, true, false},
		{"openai no timeout", LLMOptions{Name: NameOpenAICompatible, BaseURL: "http://127.0.0.1:1/v1"}, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := NewLLM(tc.opts)
			if (err != nil) != tc.wantErr {
				t.Fatalf("factory err = %v", err)
			}
			if err != nil {
				return
			}
			out, err := p.Complete(ctx, Request{User: "hi"})
			if errors.Is(err, ErrNotConfigured) != tc.wantNC {
				t.Fatalf("complete err = %v", err)
			}
			if !tc.wantNC && (err != nil || out == "") {
				t.Fatalf("fake gave %q, %v", out, err)
			}
		})
	}
}

func TestNewLLMOpenAIMakesNoCall(t *testing.T) {
	// Port 1 does not answer. Building the provider must still succeed.
	_, err := NewLLM(LLMOptions{Name: NameOpenAICompatible, BaseURL: "http://127.0.0.1:1/v1", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFakeLLMScript(t *testing.T) {
	boom := errors.New("boom")
	f := NewScriptedLLM(Reply{Text: "a"}, Reply{Err: boom})
	ctx := context.Background()
	if out, err := f.Complete(ctx, Request{Task: "t1"}); out != "a" || err != nil {
		t.Fatalf("first = %q, %v", out, err)
	}
	if _, err := f.Complete(ctx, Request{Task: "t2"}); !errors.Is(err, boom) {
		t.Fatalf("second err = %v", err)
	}
	if _, err := f.Complete(ctx, Request{}); err == nil {
		t.Fatal("want error when the script is empty")
	}
	if got := f.Requests(); len(got) != 3 || got[0].Task != "t1" || got[1].Task != "t2" {
		t.Fatalf("requests = %+v", got)
	}
}
