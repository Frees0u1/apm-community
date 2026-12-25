package provider

import (
	"context"
	"errors"
	"testing"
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
			p, err := NewASR(tc.name)
			if (err != nil) != tc.wantErr {
				t.Fatalf("factory err = %v", err)
			}
			if err != nil {
				return
			}
			w, err := p.Transcribe(ctx, "x.wav")
			if errors.Is(err, ErrNotConfigured) != tc.wantNC {
				t.Fatalf("transcribe err = %v", err)
			}
			if !tc.wantNC && (err != nil || len(w) == 0) {
				t.Fatalf("fake gave %v, %v", w, err)
			}
		})
	}
}

func TestNewLLM(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		wantErr bool
		wantNC  bool
	}{
		{NameNone, false, true},
		{NameFake, false, false},
		{"bogus", true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := NewLLM(tc.name)
			if (err != nil) != tc.wantErr {
				t.Fatalf("factory err = %v", err)
			}
			if err != nil {
				return
			}
			out, err := p.Complete(ctx, "hi")
			if errors.Is(err, ErrNotConfigured) != tc.wantNC {
				t.Fatalf("complete err = %v", err)
			}
			if !tc.wantNC && (err != nil || out == "") {
				t.Fatalf("fake gave %q, %v", out, err)
			}
		})
	}
}
