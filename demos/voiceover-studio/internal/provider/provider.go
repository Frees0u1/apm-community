// Package provider defines the speech-to-text (ASR) and language model (LLM)
// interfaces, a "none" and a "fake" implementation of each, and a factory.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// ErrNotConfigured is returned by the "none" providers.
var ErrNotConfigured = errors.New("provider not configured")

// Word is one recognized word with its time span in seconds.
type Word struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// LoadWords reads stored ASR output: a JSON array of objects with the keys
// "text", "start" and "end" (seconds).
func LoadWords(r io.Reader) ([]Word, error) {
	var words []Word
	if err := json.NewDecoder(r).Decode(&words); err != nil {
		return nil, fmt.Errorf("asr words: %w", err)
	}
	return words, nil
}

// TranscribeOptions holds the settings of one Transcribe call.
type TranscribeOptions struct {
	// Hints are texts that the speaker is likely to say, for example the new
	// texts of the project glossary. A recognizer can use them to spell rare
	// words. An implementation can ignore them or use only some of them.
	Hints []string
}

// ASR turns audio into timed words.
type ASR interface {
	Transcribe(ctx context.Context, audioPath string, opts TranscribeOptions) ([]Word, error)
}

// Request is one LLM call.
//
// Task names the job (for example "polish"). A provider can use Task to pick a
// model. The openai_compatible provider also uses Task as the schema name. It
// replaces each character outside [a-zA-Z0-9_-] with "_" and cuts the name to
// 64 characters.
//
// Schema is a JSON schema that the answer must match. CompleteJSON also checks
// the top-level "required" list of the schema.
//
// Strict asks the server to enforce Schema (the "strict" flag of the OpenAI
// json_schema response format). Set it only for a server that supports it,
// for example OpenAI. A strict server answers HTTP 400, and CompleteJSON does
// not retry, unless Schema follows these rules: every object has
// "additionalProperties": false, and every property of an object is in its
// "required" list. Ollama and most local servers do not need Strict.
type Request struct {
	Task   string
	System string
	User   string
	Schema json.RawMessage
	Strict bool
}

// LLM completes a request and returns the text of the answer.
type LLM interface {
	Complete(ctx context.Context, req Request) (string, error)
}

// ModelLister is an optional interface of an LLM. Models returns the names of
// the models that the server offers. It also shows that the server answers.
type ModelLister interface {
	Models(ctx context.Context) ([]string, error)
}

// Names of the built-in implementations.
const (
	NameNone             = "none"
	NameFake             = "fake"
	NameOpenAICompatible = "openai_compatible"
	NameWhisperCPP       = "whisper_cpp"
)

// LLMOptions holds the settings that NewLLM needs.
type LLMOptions struct {
	Name    string
	BaseURL string
	Model   string
	Timeout time.Duration
	// Models maps a task to a model. A task that is not in the map uses Model.
	Models map[string]string
}

// ASROptions holds the settings that NewASR needs.
type ASROptions struct {
	Name string
	// Binary is the whisper.cpp command. Empty selects "whisper-cli".
	Binary string
	// Model is the whisper.cpp model file. whisper_cpp requires it.
	Model string
	// Language is a language code. Empty selects automatic detection.
	Language string
	// Prompt is an optional text that guides the recognizer.
	Prompt string
	// FFmpeg is the ffmpeg command. Empty selects "ffmpeg".
	FFmpeg string
}

// NewASR returns the ASR implementation for opts.Name. It starts no subprocess.
func NewASR(opts ASROptions) (ASR, error) {
	switch opts.Name {
	case NameNone:
		return noneASR{}, nil
	case NameFake:
		return FakeASR{}, nil
	case NameWhisperCPP:
		return newWhisperCPP(opts)
	}
	return nil, fmt.Errorf("unknown asr provider %q", opts.Name)
}

// NewLLM returns the LLM implementation for opts.Name. It makes no network call.
func NewLLM(opts LLMOptions) (LLM, error) {
	switch opts.Name {
	case NameNone:
		return noneLLM{}, nil
	case NameFake:
		return &FakeLLM{}, nil
	case NameOpenAICompatible:
		return newOpenAICompatible(opts)
	}
	return nil, fmt.Errorf("unknown llm provider %q", opts.Name)
}

type noneASR struct{}

func (noneASR) Transcribe(context.Context, string, TranscribeOptions) ([]Word, error) {
	return nil, fmt.Errorf("asr: %w", ErrNotConfigured)
}

type noneLLM struct{}

func (noneLLM) Complete(context.Context, Request) (string, error) {
	return "", fmt.Errorf("llm: %w", ErrNotConfigured)
}

// FakeASR returns fixed output. It is for tests.
type FakeASR struct {
	// Words is the result of Transcribe. With a nil Words, Transcribe returns
	// two fixed words.
	Words []Word
	// Calls, when not nil, records the options of each Transcribe call. Share
	// one Recorder between copies of the FakeASR value.
	Calls *Recorder
}

// Recorder records TranscribeOptions. It is safe for concurrent use.
type Recorder struct {
	mu    sync.Mutex
	calls []TranscribeOptions
}

func (r *Recorder) add(o TranscribeOptions) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o.Hints = append([]string(nil), o.Hints...)
	r.calls = append(r.calls, o)
}

// All returns a copy of the recorded options, oldest first.
func (r *Recorder) All() []TranscribeOptions {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]TranscribeOptions(nil), r.calls...)
}

// Transcribe returns Words, or two fixed words when Words is nil. It records
// opts when Calls is set.
func (f FakeASR) Transcribe(_ context.Context, _ string, opts TranscribeOptions) ([]Word, error) {
	if f.Calls != nil {
		f.Calls.add(opts)
	}
	if f.Words != nil {
		return append([]Word(nil), f.Words...), nil
	}
	return []Word{{"hello", 0, 0.5}, {"world", 0.6, 1.0}}, nil
}

// Reply is one scripted answer of FakeLLM. A non-nil Err wins over Text.
type Reply struct {
	Text string
	Err  error
}

// FakeLLM returns scripted output and records the requests that it gets. It is
// for tests. With an empty script it returns the fixed text "fake completion".
// When the script has run out, Complete returns an error.
type FakeLLM struct {
	mu       sync.Mutex
	script   []Reply
	scripted bool
	requests []Request

	// ModelList and ModelsErr are the result of Models.
	ModelList []string
	ModelsErr error
}

// NewScriptedLLM returns a FakeLLM that answers with replies, in order.
func NewScriptedLLM(replies ...Reply) *FakeLLM {
	return &FakeLLM{script: replies, scripted: true}
}

// Complete returns the next scripted reply.
func (f *FakeLLM) Complete(_ context.Context, req Request) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	if !f.scripted {
		return "fake completion", nil
	}
	if len(f.script) == 0 {
		return "", errors.New("fake llm: script is empty")
	}
	r := f.script[0]
	f.script = f.script[1:]
	if r.Err != nil {
		return "", r.Err
	}
	return r.Text, nil
}

// Requests returns a copy of the requests received so far.
func (f *FakeLLM) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.requests...)
}

// Models returns ModelList and ModelsErr.
func (f *FakeLLM) Models(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ModelsErr != nil {
		return nil, f.ModelsErr
	}
	return append([]string(nil), f.ModelList...), nil
}
