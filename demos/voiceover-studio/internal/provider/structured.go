package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ErrInvalidAnswer means that the LLM answered twice and neither answer matched
// the schema or the type.
var ErrInvalidAnswer = errors.New("llm answer is not valid")

// Validator is an optional interface of the result type. CompleteJSON calls
// Validate after it decodes an answer. An error means that the answer is invalid.
type Validator interface {
	Validate() error
}

// CompleteJSON asks the LLM and decodes the answer into T. It rejects unknown
// fields. It also rejects an answer that lacks a key in the "required" list of
// req.Schema, or that fails T.Validate. On an invalid answer it asks once more.
// If the second answer is also invalid, it returns an error that wraps
// ErrInvalidAnswer. A transport error is returned at once, with no retry.
func CompleteJSON[T any](ctx context.Context, llm LLM, req Request) (T, error) {
	var zero T
	required := requiredKeys(req.Schema)
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		text, err := llm.Complete(ctx, req)
		if err != nil {
			return zero, err
		}
		v, err := decodeAnswer[T](text, required)
		if err == nil {
			return v, nil
		}
		lastErr = err
	}
	return zero, fmt.Errorf("%w: %v", ErrInvalidAnswer, lastErr)
}

func decodeAnswer[T any](text string, required []string) (T, error) {
	var zero T
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &keys); err != nil {
		return zero, fmt.Errorf("not a JSON object: %w", err)
	}
	for _, k := range required {
		if _, ok := keys[k]; !ok {
			return zero, fmt.Errorf("missing required field %q", k)
		}
	}
	var v T
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return zero, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return zero, errors.New("trailing data after the JSON value")
	}
	if val, ok := any(&v).(Validator); ok {
		if err := val.Validate(); err != nil {
			return zero, err
		}
	}
	return v, nil
}

// requiredKeys reads the top-level "required" list of a JSON schema.
func requiredKeys(schema json.RawMessage) []string {
	if len(schema) == 0 {
		return nil
	}
	var s struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(schema, &s); err != nil {
		return nil
	}
	return s.Required
}
