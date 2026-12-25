package provider

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

type polished struct {
	Text  string `json:"text"`
	Score int    `json:"score"`
}

type checked struct {
	N int `json:"n"`
}

func (c checked) Validate() error {
	if c.N < 1 {
		return errors.New("n must be positive")
	}
	return nil
}

var polishedSchema = json.RawMessage(`{"type":"object","required":["text","score"],"properties":{"text":{"type":"string"},"score":{"type":"integer"}}}`)

func TestCompleteJSONValid(t *testing.T) {
	f := NewScriptedLLM(Reply{Text: `{"text":"hi","score":3}`})
	got, err := CompleteJSON[polished](context.Background(), f, Request{Schema: polishedSchema})
	if err != nil {
		t.Fatal(err)
	}
	if got != (polished{"hi", 3}) {
		t.Errorf("got %+v", got)
	}
	if n := len(f.Requests()); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}

func TestCompleteJSONRetryAfterInvalid(t *testing.T) {
	const ok = `{"text":"hi","score":3}`
	tests := []struct {
		name, bad string
	}{
		{"unknown field", `{"text":"hi","score":3,"extra":1}`},
		{"missing required field", `{"text":"hi"}`},
		{"not JSON", `Sure! Here is your answer.`},
		{"trailing data", ok + ` more`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := NewScriptedLLM(Reply{Text: tc.bad}, Reply{Text: ok})
			got, err := CompleteJSON[polished](context.Background(), f, Request{Schema: polishedSchema})
			if err != nil {
				t.Fatal(err)
			}
			if got.Text != "hi" {
				t.Errorf("got %+v", got)
			}
			if n := len(f.Requests()); n != 2 {
				t.Errorf("requests = %d, want 2", n)
			}
		})
	}
}

func TestCompleteJSONTwoInvalid(t *testing.T) {
	f := NewScriptedLLM(Reply{Text: `nope`}, Reply{Text: `{"text":"x"}`}, Reply{Text: `{"text":"x","score":1}`})
	_, err := CompleteJSON[polished](context.Background(), f, Request{Schema: polishedSchema})
	if !errors.Is(err, ErrInvalidAnswer) {
		t.Fatalf("err = %v, want ErrInvalidAnswer", err)
	}
	if n := len(f.Requests()); n != 2 {
		t.Errorf("requests = %d, want exactly 2", n)
	}
}

func TestCompleteJSONTransportErrorNoRetry(t *testing.T) {
	boom := errors.New("down")
	f := NewScriptedLLM(Reply{Err: boom}, Reply{Text: `{"text":"x","score":1}`})
	_, err := CompleteJSON[polished](context.Background(), f, Request{})
	if !errors.Is(err, boom) || errors.Is(err, ErrInvalidAnswer) {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.Requests()); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}

func TestCompleteJSONValidator(t *testing.T) {
	f := NewScriptedLLM(Reply{Text: `{"n":0}`}, Reply{Text: `{"n":2}`})
	got, err := CompleteJSON[checked](context.Background(), f, Request{})
	if err != nil || got.N != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if n := len(f.Requests()); n != 2 {
		t.Errorf("requests = %d, want 2", n)
	}
}
