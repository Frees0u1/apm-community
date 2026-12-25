package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func newOpenAI(t *testing.T, base string, timeout time.Duration, models map[string]string) LLM {
	t.Helper()
	l, err := NewLLM(LLMOptions{Name: NameOpenAICompatible, BaseURL: base, Model: "default-model", Timeout: timeout, Models: models})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestOpenAIRequest(t *testing.T) {
	var gotModels []string
	var last map[string]any
	var method, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		last = nil
		if err := json.NewDecoder(r.Body).Decode(&last); err != nil {
			t.Error(err)
		}
		gotModels = append(gotModels, last["model"].(string))
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"{\"ok\":true}"}}]}`))
	}))
	defer srv.Close()

	llm := newOpenAI(t, srv.URL+"/v1", time.Second, map[string]string{"polish": "polish-model"})
	schema := json.RawMessage(`{"type":"object","required":["ok"]}`)

	out, err := llm.Complete(context.Background(), Request{Task: "polish", System: "sys", User: "usr", Schema: schema})
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"ok":true}` {
		t.Errorf("out = %q", out)
	}
	if method != http.MethodPost || path != "/v1/chat/completions" {
		t.Errorf("got %s %s", method, path)
	}
	msgs := last["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %v", msgs)
	}
	if m := msgs[0].(map[string]any); m["role"] != "system" || m["content"] != "sys" {
		t.Errorf("system message = %v", m)
	}
	if m := msgs[1].(map[string]any); m["role"] != "user" || m["content"] != "usr" {
		t.Errorf("user message = %v", m)
	}
	rf := last["response_format"].(map[string]any)
	if rf["type"] != "json_schema" {
		t.Errorf("response_format = %v", rf)
	}
	js := rf["json_schema"].(map[string]any)
	var wantSchema any
	if err := json.Unmarshal(schema, &wantSchema); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(js["schema"], wantSchema) {
		t.Errorf("schema = %v, want %v", js["schema"], wantSchema)
	}

	// A task with no entry in the models table uses the default model.
	if _, err := llm.Complete(context.Background(), Request{Task: "other", User: "u"}); err != nil {
		t.Fatal(err)
	}
	if gotModels[0] != "polish-model" || gotModels[1] != "default-model" {
		t.Errorf("models = %v", gotModels)
	}
}

func TestOpenAIStrictAndSchemaName(t *testing.T) {
	var last map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = nil
		_ = json.NewDecoder(r.Body).Decode(&last)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"}}]}`))
	}))
	defer srv.Close()
	llm := newOpenAI(t, srv.URL+"/v1", time.Second, nil)
	schema := json.RawMessage(`{"type":"object"}`)

	tests := []struct {
		name       string
		req        Request
		wantStrict bool
		wantName   string
	}{
		{"default is not strict", Request{Task: "polish", Schema: schema}, false, "polish"},
		{"strict on request", Request{Task: "polish", Schema: schema, Strict: true}, true, "polish"},
		{"task with a space", Request{Task: "polish script", Schema: schema}, false, "polish_script"},
		{"empty task", Request{Schema: schema}, false, "answer"},
		{"long task", Request{Task: strings.Repeat("a", 100), Schema: schema}, false, strings.Repeat("a", 64)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := llm.Complete(context.Background(), tc.req); err != nil {
				t.Fatal(err)
			}
			js := last["response_format"].(map[string]any)["json_schema"].(map[string]any)
			_, hasStrict := js["strict"]
			if hasStrict != tc.wantStrict {
				t.Errorf("strict present = %v, want %v", hasStrict, tc.wantStrict)
			}
			if js["name"] != tc.wantName {
				t.Errorf("name = %v, want %q", js["name"], tc.wantName)
			}
		})
	}
}

func TestOpenAIErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{"http error", 500, `{}`},
		{"no choices", 200, `{"choices":[]}`},
		{"bad json", 200, `nope`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			if _, err := newOpenAI(t, srv.URL+"/v1", time.Second, nil).Complete(context.Background(), Request{}); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestOpenAITimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	defer close(release)

	llm := newOpenAI(t, srv.URL+"/v1", 200*time.Millisecond, nil)
	start := time.Now()
	if _, err := llm.Complete(context.Background(), Request{}); err == nil {
		t.Fatal("chat: want timeout error")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("chat took %v, the timeout is 200ms", d)
	}
	// Models tries /api/tags and then /models. One timeout covers both.
	start = time.Now()
	if _, err := llm.(ModelLister).Models(context.Background()); err == nil {
		t.Fatal("models: want timeout error")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("models took %v, the timeout is 200ms", d)
	}
}

func TestOpenAIModels(t *testing.T) {
	const tags = `{"models":[{"name":"llama3"},{"name":"qwen"}]}`
	const list = `{"data":[{"id":"m1"}]}`
	tests := []struct {
		name     string
		base     string // suffix of the server URL
		tagsCode int
		want     []string
	}{
		{"tags with /v1", "/v1", 200, []string{"llama3", "qwen"}},
		{"tags with /v1/", "/v1/", 200, []string{"llama3", "qwen"}},
		{"fallback to /models", "/v1", 404, []string{"m1"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				switch r.URL.Path {
				case "/api/tags":
					w.WriteHeader(tc.tagsCode)
					if tc.tagsCode == 200 {
						_, _ = w.Write([]byte(tags))
					}
				case "/v1/models":
					_, _ = w.Write([]byte(list))
				default:
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			got, err := newOpenAI(t, srv.URL+tc.base, time.Second, nil).(ModelLister).Models(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("got %v, want %v (paths %v)", got, tc.want, paths)
			}
			if paths[0] != "/api/tags" {
				t.Errorf("first path = %q", paths[0])
			}
		})
	}
}

func TestOpenAIModelsBothFail(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, err := newOpenAI(t, srv.URL+"/v1", time.Second, nil).(ModelLister).Models(context.Background()); err == nil {
		t.Fatal("want error")
	}
}
