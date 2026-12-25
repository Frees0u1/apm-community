// Package provider defines the speech-to-text (ASR) and language model (LLM)
// interfaces, a "none" and a "fake" implementation of each, and a factory.
package provider

import (
	"context"
	"errors"
	"fmt"
)

// ErrNotConfigured is returned by the "none" providers.
var ErrNotConfigured = errors.New("provider not configured")

// Word is one recognized word with its time span in seconds.
type Word struct {
	Text  string
	Start float64
	End   float64
}

// ASR turns audio into timed words.
type ASR interface {
	Transcribe(ctx context.Context, audioPath string) ([]Word, error)
}

// LLM completes a prompt.
type LLM interface {
	Complete(ctx context.Context, prompt string) (string, error)
}

// Names of the built-in implementations.
const (
	NameNone = "none"
	NameFake = "fake"
)

// NewASR returns the ASR implementation for name.
func NewASR(name string) (ASR, error) {
	switch name {
	case NameNone:
		return noneASR{}, nil
	case NameFake:
		return FakeASR{}, nil
	}
	return nil, fmt.Errorf("unknown asr provider %q", name)
}

// NewLLM returns the LLM implementation for name.
func NewLLM(name string) (LLM, error) {
	switch name {
	case NameNone:
		return noneLLM{}, nil
	case NameFake:
		return FakeLLM{}, nil
	}
	return nil, fmt.Errorf("unknown llm provider %q", name)
}

type noneASR struct{}

func (noneASR) Transcribe(context.Context, string) ([]Word, error) {
	return nil, fmt.Errorf("asr: %w", ErrNotConfigured)
}

type noneLLM struct{}

func (noneLLM) Complete(context.Context, string) (string, error) {
	return "", fmt.Errorf("llm: %w", ErrNotConfigured)
}

// FakeASR returns fixed output. It is for tests.
type FakeASR struct{}

// Transcribe returns two fixed words.
func (FakeASR) Transcribe(context.Context, string) ([]Word, error) {
	return []Word{{"hello", 0, 0.5}, {"world", 0.6, 1.0}}, nil
}

// FakeLLM returns fixed output. It is for tests.
type FakeLLM struct{}

// Complete returns a fixed string.
func (FakeLLM) Complete(context.Context, string) (string, error) {
	return "fake completion", nil
}
