package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxBody limits how much of a response the client reads.
const maxBody = 8 << 20

// openAICompatible calls an OpenAI-compatible chat API. It connects on the
// first request, never when it is built.
type openAICompatible struct {
	baseURL string // without a trailing slash
	model   string
	models  map[string]string
	timeout time.Duration
	client  *http.Client
}

func newOpenAICompatible(opts LLMOptions) (*openAICompatible, error) {
	u, err := url.Parse(opts.BaseURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("llm base_url %q is not a valid URL", opts.BaseURL)
	}
	if opts.Timeout <= 0 {
		return nil, errors.New("llm timeout must be positive")
	}
	return &openAICompatible{
		baseURL: strings.TrimRight(opts.BaseURL, "/"),
		model:   opts.Model,
		models:  opts.Models,
		timeout: opts.Timeout,
		client:  &http.Client{Timeout: opts.Timeout},
	}, nil
}

// BaseURL returns the base URL of the API.
func (o *openAICompatible) BaseURL() string { return o.baseURL }

func (o *openAICompatible) modelFor(task string) string {
	if m, ok := o.models[task]; ok && m != "" {
		return m
	}
	return o.model
}

// schemaName turns a task into a schema name that matches ^[a-zA-Z0-9_-]{1,64}$.
func schemaName(task string) string {
	var b strings.Builder
	for _, r := range task {
		if b.Len() >= 64 {
			break
		}
		if r < 128 && (r == '_' || r == '-' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "answer"
	}
	return b.String()
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model          string        `json:"model"`
	Messages       []chatMessage `json:"messages"`
	ResponseFormat any           `json:"response_format,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
}

// Complete sends POST {base_url}/chat/completions and returns the text of the
// first choice.
func (o *openAICompatible) Complete(ctx context.Context, req Request) (string, error) {
	body := chatRequest{
		Model: o.modelFor(req.Task),
		Messages: []chatMessage{
			{Role: "system", Content: req.System},
			{Role: "user", Content: req.User},
		},
	}
	if len(req.Schema) > 0 {
		js := map[string]any{
			"name":   schemaName(req.Task),
			"schema": req.Schema,
		}
		if req.Strict {
			js["strict"] = true
		}
		body.ResponseFormat = map[string]any{"type": "json_schema", "json_schema": js}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("llm: encode request: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("llm: %w", err)
	}
	hr.Header.Set("Content-Type", "application/json")
	raw, err := o.do(hr)
	if err != nil {
		return "", fmt.Errorf("llm: %w", err)
	}
	var resp chatResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", fmt.Errorf("llm: decode response: %w", err)
	}
	if len(resp.Choices) == 0 {
		return "", errors.New("llm: response has no choices")
	}
	return resp.Choices[0].Message.Content, nil
}

// Models lists the models of the server. It asks GET {root}/api/tags first,
// where root is base_url without its /v1 ending. If that fails, it asks
// GET {base_url}/models.
func (o *openAICompatible) Models(ctx context.Context) ([]string, error) {
	// One deadline covers both calls, so a server that hangs holds the
	// settings page for the timeout once, not twice.
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	tagsURL := strings.TrimSuffix(o.baseURL, "/v1") + "/api/tags"
	names, tagsErr := o.listModels(ctx, tagsURL, func(raw []byte) ([]string, error) {
		var r struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		out := make([]string, 0, len(r.Models))
		for _, m := range r.Models {
			out = append(out, m.Name)
		}
		return out, nil
	})
	if tagsErr == nil {
		return names, nil
	}
	names, err := o.listModels(ctx, o.baseURL+"/models", func(raw []byte) ([]string, error) {
		var r struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		out := make([]string, 0, len(r.Data))
		for _, m := range r.Data {
			out = append(out, m.ID)
		}
		return out, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list models: %w", errors.Join(tagsErr, err))
	}
	return names, nil
}

func (o *openAICompatible) listModels(ctx context.Context, u string, parse func([]byte) ([]string, error)) ([]string, error) {
	hr, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	raw, err := o.do(hr)
	if err != nil {
		return nil, err
	}
	names, err := parse(raw)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", hr.URL.Path, err)
	}
	return names, nil
}

func (o *openAICompatible) do(hr *http.Request) ([]byte, error) {
	resp, err := o.client.Do(hr)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("%s %s: status %d", hr.Method, hr.URL.Path, resp.StatusCode)
	}
	return raw, nil
}
