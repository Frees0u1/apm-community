package api

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"voiceover-studio/internal/provider"
	"voiceover-studio/web"
)

func newHandler(t *testing.T) http.Handler {
	t.Helper()
	s, err := New(web.FS, "none", "fake", &provider.FakeLLM{})
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler()
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func TestIndex(t *testing.T) {
	rec := get(t, newHandler(t), "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<title>Voiceover Studio</title>") {
		t.Errorf("title missing: %s", body)
	}
	if !strings.Contains(body, "<code>fake</code>") {
		t.Errorf("provider name missing: %s", body)
	}
	if !strings.Contains(body, `href="/settings"`) {
		t.Errorf("settings link missing: %s", body)
	}
}

func TestStatic(t *testing.T) {
	if rec := get(t, newHandler(t), "/static/style.css"); rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestUnknownPath(t *testing.T) {
	if rec := get(t, newHandler(t), "/nope"); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
}

// deadListenerURL returns a base URL where nothing listens.
func deadListenerURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return "http://" + addr + "/v1"
}

func TestNoServerStartAndSettings(t *testing.T) {
	llm, err := provider.NewLLM(provider.LLMOptions{
		Name: provider.NameOpenAICompatible, BaseURL: deadListenerURL(t), Model: "m", Timeout: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(web.FS, "none", "openai_compatible", llm)
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()

	if rec := get(t, h, "/"); rec.Code != http.StatusOK {
		t.Fatalf("start page status = %d", rec.Code)
	}

	rec := get(t, h, "/settings")
	if rec.Code != http.StatusOK {
		t.Fatalf("settings status = %d", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "not available") || strings.Contains(body, ">available<") {
		t.Errorf("want not available: %s", body)
	}
	if d := s.probe(httptest.NewRequest("GET", "/settings", nil)); d.LLMAvailable {
		t.Errorf("LLMAvailable = true, want false")
	}
}

func TestSettingsNoneProvider(t *testing.T) {
	llm, err := provider.NewLLM(provider.LLMOptions{Name: provider.NameNone})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(web.FS, "none", "none", llm)
	if err != nil {
		t.Fatal(err)
	}
	rec := get(t, s.Handler(), "/settings")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "not available") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSettingsListsModels(t *testing.T) {
	fake := &provider.FakeLLM{ModelList: []string{"llama3", "qwen"}}
	s, err := New(web.FS, "none", "fake", fake)
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	rec := get(t, h, "/settings")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "<code>llama3</code>") || !strings.Contains(body, "<code>qwen</code>") {
		t.Fatalf("status %d: %s", rec.Code, body)
	}
	if strings.Contains(body, "not available") {
		t.Errorf("must not say not available: %s", body)
	}
	if d := s.probe(httptest.NewRequest("GET", "/settings", nil)); !d.LLMAvailable || len(d.Models) != 2 {
		t.Errorf("data = %+v", d)
	}
}

func TestSettingsModelsError(t *testing.T) {
	fake := &provider.FakeLLM{ModelsErr: errors.New("down")}
	s, err := New(web.FS, "none", "fake", fake)
	if err != nil {
		t.Fatal(err)
	}
	if rec := get(t, s.Handler(), "/settings"); !strings.Contains(rec.Body.String(), "not available") {
		t.Errorf("body: %s", rec.Body.String())
	}
}

func TestSettingsFallsBackToModelsEndpoint(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"fallback-model"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer up.Close()
	llm, err := provider.NewLLM(provider.LLMOptions{
		Name: provider.NameOpenAICompatible, BaseURL: up.URL + "/v1", Model: "m", Timeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(web.FS, "none", "openai_compatible", llm)
	if err != nil {
		t.Fatal(err)
	}
	if body := get(t, s.Handler(), "/settings").Body.String(); !strings.Contains(body, "fallback-model") {
		t.Errorf("body: %s", body)
	}
}
