package provider

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// TestOpenAIIntegration calls a real server. CI skips it. To run it, set
// VOICEOVER_STUDIO_LLM_BASE_URL and VOICEOVER_STUDIO_LLM_MODEL.
func TestOpenAIIntegration(t *testing.T) {
	base := os.Getenv("VOICEOVER_STUDIO_LLM_BASE_URL")
	if base == "" {
		t.Skip("VOICEOVER_STUDIO_LLM_BASE_URL is not set")
	}
	llm, err := NewLLM(LLMOptions{
		Name:    NameOpenAICompatible,
		BaseURL: base,
		Model:   os.Getenv("VOICEOVER_STUDIO_LLM_MODEL"),
		Timeout: 2 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		Word string `json:"word"`
	}
	got, err := CompleteJSON[answer](context.Background(), llm, Request{
		Task:   "integration",
		System: "Answer with JSON only.",
		User:   `Return {"word":"hello"}.`,
		Schema: json.RawMessage(`{"type":"object","required":["word"],"properties":{"word":{"type":"string"}},"additionalProperties":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Word == "" {
		t.Errorf("got %+v", got)
	}
}
