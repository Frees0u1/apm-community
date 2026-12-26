package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"voiceover-studio/internal/provider"
)

// AC-2: the vendored htmx must be a real build, not a placeholder.
func TestVendoredHTMX(t *testing.T) {
	e := newEnv(t)
	get := func(name string) *httptest.ResponseRecorder {
		t.Helper()
		rec := e.get("/static/vendor/htmx/" + name)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", name, rec.Code)
		}
		if rec.Body.Len() == 0 {
			t.Fatalf("%s is empty", name)
		}
		return rec
	}
	version := strings.TrimSpace(get("VERSION").Body.String())
	if version == "" {
		t.Fatal("VERSION is empty")
	}
	get("LICENSE")
	js := get("htmx.min.js").Body.String()
	if len(js) < 10<<10 {
		t.Errorf("htmx.min.js has %d bytes, want more than 10 KB", len(js))
	}
	if !strings.Contains(js, `version:"`+version+`"`) {
		t.Errorf("htmx.min.js does not contain version %q", version)
	}
}

func TestPagesLoadVendoredHTMX(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "A")
	for _, path := range []string{"/", "/projects/" + id} {
		body := e.get(path).Body.String()
		if !strings.Contains(body, `src="/static/vendor/htmx/htmx.min.js"`) {
			t.Errorf("%s does not load the vendored htmx", path)
		}
		if strings.Contains(body, "http://") || strings.Contains(body, "https://") {
			t.Errorf("%s loads a file from the network", path)
		}
	}
}

// AC-3: the forms post without JavaScript.
func TestFormsPostWithoutJavaScript(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "A")
	body := e.get("/projects/" + id).Body.String()
	want := `<form method="post" action="/projects/` + id + `/script"`
	if !strings.Contains(body, want) {
		t.Errorf("script form lacks method and action")
	}
}

// AC-4: a plain post is redirected, an htmx post gets the fragment.
func TestSaveScriptRedirectsWithoutHTMX(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "A")
	rec := e.postForm("/projects/"+id+"/script", url.Values{"script": {"Plain text."}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/projects/"+id {
		t.Errorf("location = %q", loc)
	}
	if p, err := e.st.Get(id); err != nil || p.Script != "Plain text." {
		t.Errorf("project = %+v, %v", p, err)
	}
	rec = e.postHTMX("/projects/"+id+"/script", url.Values{"script": {"Htmx text."}})
	if rec.Code != http.StatusOK || rec.Body.String() != "已保存" {
		t.Errorf("htmx reply = %d %q", rec.Code, rec.Body)
	}
}

// An htmx 2 page swaps a 4xx reply into #script-status only when polish.js
// allows it. The reply must also carry a message the page can show.
func TestSaveScriptErrorIsShownByHTMX(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "A")
	big := strings.Repeat("a", maxScript+1)
	rec := e.postHTMX("/projects/"+id+"/script", url.Values{"script": {big}})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.TrimSpace(rec.Body.String()) == "" {
		t.Error("error reply has no body")
	}
	js := e.get("/static/polish.js").Body.String()
	if !strings.Contains(js, `"script-status"`) || !strings.Contains(js, "shouldSwap") {
		t.Error("polish.js does not swap error replies into #script-status")
	}
}

func TestPolishAcceptRedirectsWithoutHTMX(t *testing.T) {
	e, id := polishEnv(t, &provider.FakeLLM{}, "Original text.")
	rec := e.postForm("/projects/"+id+"/polish/accept", url.Values{"script": {"Polished text."}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/projects/"+id {
		t.Errorf("location = %q", loc)
	}
	if got := storedScript(t, e, id); got != "Polished text." {
		t.Errorf("stored script = %q", got)
	}
	rec = e.postHTMX("/projects/"+id+"/polish/accept", url.Values{"script": {"Again."}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "data-polish-accepted") {
		t.Errorf("htmx reply = %d %q", rec.Code, rec.Body)
	}
}
