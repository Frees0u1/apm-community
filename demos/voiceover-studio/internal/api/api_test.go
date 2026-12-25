package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"voiceover-studio/web"
)

func newHandler(t *testing.T) http.Handler {
	t.Helper()
	s, err := New(web.FS, "none", "fake")
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler()
}

func TestIndex(t *testing.T) {
	rec := httptest.NewRecorder()
	newHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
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
}

func TestStatic(t *testing.T) {
	rec := httptest.NewRecorder()
	newHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/static/style.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestUnknownPath(t *testing.T) {
	rec := httptest.NewRecorder()
	newHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
}
