package view

import (
	"archive/zip"
	"bytes"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"design-draft-host/internal/admin"
	"design-draft-host/internal/store"
)

const testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type env struct {
	t     *testing.T
	st    *store.Store
	view  http.Handler
	admin http.Handler
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "data"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// The token file sits in the data folder, next to the drafts.
	if err := os.WriteFile(filepath.Join(st.Dir(), "token"), []byte(testToken), 0o600); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, st: st, view: New(st, quiet), admin: admin.New(st, testToken, "8791", quiet, nil)}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

// upload sends a zip through the admin handler.
func (e *env) upload(slug string, files map[string]string) {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("files", "p.zip")
	fw.Write(zipOf(e.t, files))
	mw.WriteField("note", "a note")
	mw.Close()
	req := httptest.NewRequest("POST", "/api/drafts/"+slug+"/revisions", &body)
	req.Host = "127.0.0.1:8791"
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set(admin.TokenHeader, testToken)
	rec := httptest.NewRecorder()
	e.admin.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
}

func (e *env) draft(slug string, pr, issue int) {
	e.t.Helper()
	if _, err := e.st.CreateDraft(slug, "Title "+slug, pr, issue); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) do(method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	e.view.ServeHTTP(rec, req)
	return rec
}

func (e *env) get(target string) *httptest.ResponseRecorder { return e.do("GET", target) }

func TestWritesRefused(t *testing.T) {
	e := newEnv(t)
	e.draft("a", 0, 0)
	e.upload("a", map[string]string{"index.html": "<p>x</p>"})
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		for _, p := range []string{"/", "/d/a/", "/d/a/r1/index.html", "/api/drafts"} {
			if c := e.do(m, p).Code; c != 404 && c != 405 {
				t.Errorf("%s %s = %d, want 404 or 405", m, p, c)
			}
		}
	}
	if d, _ := e.st.GetDraft("a"); len(d.Revisions) != 1 {
		t.Fatal("a write changed the store")
	}
}

func TestTraversalGets404Directly(t *testing.T) {
	e := newEnv(t)
	e.draft("a", 0, 0)
	e.upload("a", map[string]string{"index.html": "SECRET-ENTRY", "x.txt": "x"})
	e.upload("a", map[string]string{"index.html": "SECOND", "other.txt": "SIBLING-FILE"})
	paths := []string{
		"/d/a/r1/../r2/other.txt", "/d/a/r1/%2e%2e/r2/other.txt", "/d/a/r1/%2E%2E/r2/other.txt",
		"/d/a/r1/.%2e/r2/other.txt", "/d/a/r1/%2e./r2/other.txt", "/d/a/r1/..%2fr2/other.txt",
		"/d/a/r1/..%2Fr2/other.txt", "/d/a/r1/%2fetc/passwd", "/d/a/r1/..%5cdraft.json",
		"/d/a/r1/a%00b", "/d/a/r1/a\\b", "/d/a/r1/./x.txt", "/d/a//r1/x.txt", "/d/a/r1/../../draft.json",
		"/d/a/r1/../../../token", "/d/a/r1/%2e%2e/%2e%2e/%2e%2e/token", "/d/a/r1/..",
	}
	for _, p := range paths {
		rec := e.get(p)
		if rec.Code != 404 {
			t.Errorf("GET %s = %d, want 404 (Location %q)", p, rec.Code, rec.Header().Get("Location"))
		}
		body := rec.Body.String()
		for _, secret := range []string{"SIBLING-FILE", "SECRET-ENTRY", testToken, `"slug"`} {
			if strings.Contains(body, secret) {
				t.Errorf("GET %s leaked %q", p, secret)
			}
		}
	}
	// The plain path still works.
	if rec := e.get("/d/a/r1/x.txt"); rec.Code != 200 || rec.Body.String() != "x" {
		t.Fatalf("plain file: %d %q", rec.Code, rec.Body.String())
	}
}

func TestSymlinkOutOfRevisionRefused(t *testing.T) {
	e := newEnv(t)
	e.draft("a", 0, 0)
	e.upload("a", map[string]string{"index.html": "ok"})
	dir, _ := e.st.RevisionDir("a", 1)
	if err := os.Symlink(filepath.Join(e.st.Dir(), "token"), filepath.Join(dir, "leak.txt")); err != nil {
		t.Skip("no symlinks:", err)
	}
	rec := e.get("/d/a/r1/leak.txt")
	if rec.Code != 404 || strings.Contains(rec.Body.String(), testToken) {
		t.Fatalf("symlink: %d %q", rec.Code, rec.Body.String())
	}
}

func TestLatestAndRevisionEntry(t *testing.T) {
	e := newEnv(t)
	e.draft("a", 0, 0)
	e.upload("a", map[string]string{"index.html": "FIRST"})
	rec := e.get("/d/a/")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/d/a/r1/" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("latest: %d %v", rec.Code, rec.Header())
	}
	if rec := e.get("/d/a/r1/"); rec.Code != 200 || rec.Body.String() != "FIRST" {
		t.Fatalf("r1: %d %q", rec.Code, rec.Body.String())
	}
	e.upload("a", map[string]string{"index.html": "SECOND"})
	if loc := e.get("/d/a/").Header().Get("Location"); loc != "/d/a/r2/" {
		t.Fatalf("latest after second upload = %q", loc)
	}
	if rec := e.get("/d/a/r2/"); rec.Body.String() != "SECOND" {
		t.Fatalf("r2 = %q", rec.Body.String())
	}
	if rec := e.get("/d/a/r1/"); rec.Body.String() != "FIRST" {
		t.Fatal("r1 changed")
	}
	for _, p := range []string{"/d/a/r3/", "/d/a/r01/", "/d/a/x1/", "/d/none/", "/d/none/r1/", "/d/A/r1/"} {
		if c := e.get(p).Code; c != 404 {
			t.Errorf("GET %s = %d, want 404", p, c)
		}
	}
	e.draft("empty", 0, 0)
	if c := e.get("/d/empty/").Code; c != 404 {
		t.Errorf("draft without revision = %d", c)
	}
}

func TestContentTypesAndNoListing(t *testing.T) {
	e := newEnv(t)
	e.draft("a", 0, 0)
	e.upload("a", map[string]string{
		"index.html": "<p>x</p>", "css/s.css": "a{}", "js/a.js": "1", "img/p.png": "PNG", "sub/f.txt": "t",
	})
	want := map[string]string{
		"/d/a/r1/index.html": "text/html; charset=utf-8", "/d/a/r1/css/s.css": "text/css; charset=utf-8",
		"/d/a/r1/js/a.js": "text/javascript; charset=utf-8", "/d/a/r1/img/p.png": "image/png",
	}
	for p, ct := range want {
		rec := e.get(p)
		if rec.Code != 200 || rec.Header().Get("Content-Type") != ct {
			t.Errorf("GET %s = %d %q, want %q", p, rec.Code, rec.Header().Get("Content-Type"), ct)
		}
	}
	for _, p := range []string{"/d/a/r1/css/", "/d/a/r1/css", "/d/a/r1/sub/", "/d/a/r1/img/", "/d/a/r1/missing.html"} {
		rec := e.get(p)
		if rec.Code == 200 || strings.Contains(rec.Body.String(), "s.css") {
			t.Errorf("GET %s = %d %q, want no listing", p, rec.Code, rec.Body.String())
		}
	}
	// HEAD works and sends no body.
	if rec := e.do("HEAD", "/d/a/r1/index.html"); rec.Code != 200 || rec.Body.Len() != 0 {
		t.Errorf("HEAD = %d, %d bytes", rec.Code, rec.Body.Len())
	}
	// The file response puts the prototype in an opaque origin.
	if csp := e.get("/d/a/r1/index.html").Header().Get("Content-Security-Policy"); !strings.HasPrefix(csp, "sandbox") || strings.Contains(csp, "allow-same-origin") {
		t.Errorf("file CSP = %q", csp)
	}
}

// Only a font, script or style load gets CORS. A fetch() from another site
// must not read a draft file.
func TestCORSOnlyForSubresourceLoads(t *testing.T) {
	e := newEnv(t)
	e.draft("a", 0, 0)
	e.upload("a", map[string]string{"index.html": "<p>x</p>", "data.json": "{}", "f.js": "1"})
	for dest, want := range map[string]string{
		"": "", "empty": "", "document": "", "iframe": "", "image": "",
		"font": "*", "script": "*", "style": "*",
	} {
		for _, p := range []string{"/d/a/r1/index.html", "/d/a/r1/data.json", "/d/a/r1/f.js"} {
			req := httptest.NewRequest("GET", p, nil)
			if dest != "" {
				req.Header.Set("Sec-Fetch-Dest", dest)
			}
			rec := httptest.NewRecorder()
			e.view.ServeHTTP(rec, req)
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != want {
				t.Errorf("GET %s with dest %q: ACAO = %q, want %q", p, dest, got, want)
			}
		}
	}
}

func TestNosniffOnEveryResponse(t *testing.T) {
	e := newEnv(t)
	e.draft("a", 1, 0)
	e.upload("a", map[string]string{"index.html": "x"})
	for _, p := range allRoutes() {
		rec := e.get(p)
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s: no nosniff", p)
		}
		if rec.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("GET %s: no Referrer-Policy", p)
		}
	}
	if rec := e.do("POST", "/"); rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("405 has no nosniff")
	}
}

func allRoutes() []string {
	return []string{
		"/", "/assets/app.js", "/assets/app.css", "/assets/frame.js", "/assets/nope.js", "/api/drafts",
		"/d/a/", "/d/a/r1/", "/d/a/r1/index.html", "/d/a/r1/missing", "/d/a/r9/", "/d/none/",
		"/p/a/r1/", "/p/a/r9/", "/compare/a/", "/compare/a/?a=1&b=1", "/compare/a/?a=x", "/compare/none/",
		"/d/a/r1/../x", "/nothing",
	}
}

func TestNoTokenInAnyResponse(t *testing.T) {
	e := newEnv(t)
	e.draft("a", 1, 0)
	e.upload("a", map[string]string{"index.html": "x"})
	e.upload("a", map[string]string{"index.html": "y"})
	targets := append(allRoutes(), "/d/a/r1/token", "/d/a/token", "/token", "/d/a/draft.json", "/d/a/r1/draft.json")
	for _, p := range targets {
		for _, m := range []string{"GET", "HEAD", "POST", "DELETE"} {
			rec := e.do(m, p)
			if strings.Contains(rec.Body.String(), testToken) {
				t.Errorf("%s %s: body holds the token", m, p)
			}
			for k, v := range rec.Header() {
				if strings.Contains(strings.Join(v, ","), testToken) || strings.Contains(strings.ToLower(k), "ddh-token") {
					t.Errorf("%s %s: header %s holds the token", m, p, k)
				}
			}
		}
	}
}

func TestAnyHostAccepted(t *testing.T) {
	e := newEnv(t)
	e.draft("a", 0, 0)
	e.upload("a", map[string]string{"index.html": "x"})
	for _, host := range []string{"design.tailnet-name.ts.net", "design.tailnet-name.ts.net:8792", "localhost:1", "127.0.0.1:8792"} {
		req := httptest.NewRequest("GET", "/d/a/r1/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		e.view.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Errorf("Host %q = %d", host, rec.Code)
		}
	}
}

func TestGalleryData(t *testing.T) {
	e := newEnv(t)
	e.draft("one", 7, 0)
	e.draft("two", 0, 5)
	e.draft("three", 0, 0)
	e.upload("one", map[string]string{"index.html": "x"})
	e.upload("one", map[string]string{"index.html": "y"})
	archived := store.StatusArchived
	if _, err := e.st.UpdateDraft("three", store.DraftUpdate{Status: &archived}); err != nil {
		t.Fatal(err)
	}
	rec := e.get("/api/drafts")
	body := rec.Body.String()
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("api: %d %v", rec.Code, rec.Header())
	}
	for _, want := range []string{`"slug":"one"`, `"pr":7`, `"issue":5`, `"status":"archived"`, `"note":"a note"`, `"entry":"index.html"`, `"files":1`, `"bytes":1`} {
		if !strings.Contains(body, want) {
			t.Errorf("api body lacks %s: %s", want, body)
		}
	}
	if strings.Contains(body, e.st.Dir()) {
		t.Error("api body holds the data folder path")
	}
	// An empty draft encodes revisions as [].
	if !strings.Contains(body, `"slug":"three"`) || strings.Contains(body, "null") {
		t.Errorf("api body: %s", body)
	}
	page := e.get("/").Body.String()
	for _, want := range []string{`id="status-filter"`, `value="active"`, `value="archived"`, `value="all"`, `/assets/app.js`} {
		if !strings.Contains(page, want) {
			t.Errorf("gallery page lacks %s", want)
		}
	}
	js := e.get("/assets/app.js").Body.String()
	for _, want := range []string{`"PR #"`, `"Issue #"`, `"No PR or issue"`, "Compare with", "/p/"} {
		if !strings.Contains(js, want) {
			t.Errorf("gallery script lacks %s", want)
		}
	}
	if csp := e.get("/").Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") ||
		!strings.Contains(csp, "base-uri 'none'") || !strings.Contains(csp, "form-action 'none'") {
		t.Errorf("gallery CSP = %q", csp)
	}
}

func TestPreviewAndCompareMarkup(t *testing.T) {
	e := newEnv(t)
	e.draft("a", 0, 0)
	e.upload("a", map[string]string{"index.html": "x"})
	e.upload("a", map[string]string{"index.html": "y"})

	rec := e.get("/p/a/r2/")
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("preview: %d", rec.Code)
	}
	for _, want := range []string{`data-width="1280"`, `data-width="390"`, `sandbox="allow-scripts"`, `src="/d/a/r2/"`} {
		if !strings.Contains(body, want) {
			t.Errorf("preview lacks %s", want)
		}
	}
	if strings.Contains(body, "allow-same-origin") {
		t.Error("preview frame allows same origin")
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("preview CSP = %q", csp)
	}

	rec = e.get("/compare/a/")
	body = rec.Body.String()
	if rec.Code != 200 || strings.Count(body, "<iframe") != 2 || strings.Count(body, `sandbox="allow-scripts"`) != 2 {
		t.Fatalf("compare: %d\n%s", rec.Code, body)
	}
	if !strings.Contains(body, `src="/d/a/r1/"`) || !strings.Contains(body, `src="/d/a/r2/"`) || strings.Contains(body, "allow-same-origin") {
		t.Errorf("compare frames wrong:\n%s", body)
	}
	if !strings.Contains(body, `data-width="390"`) {
		t.Error("compare has no width switch")
	}
	// Explicit selection.
	body = e.get("/compare/a/?a=2&b=2").Body.String()
	if strings.Count(body, `src="/d/a/r2/"`) != 2 {
		t.Errorf("a=2&b=2:\n%s", body)
	}
	for _, p := range []string{"/compare/a/?a=9", "/compare/a/?b=x", "/p/a/r9/", "/p/a/r01/"} {
		if c := e.get(p).Code; c != 404 {
			t.Errorf("GET %s = %d, want 404", p, c)
		}
	}
}

// A text from a draft never reaches a page as markup.
func TestTemplatesEscape(t *testing.T) {
	e := newEnv(t)
	if _, err := e.st.CreateDraft("a", "<script>alert(1)</script>", 0, 0); err != nil {
		t.Fatal(err)
	}
	e.upload("a", map[string]string{"index.html": "x"})
	for _, p := range []string{"/p/a/r1/", "/compare/a/"} {
		if strings.Contains(e.get(p).Body.String(), "<script>alert") {
			t.Errorf("%s does not escape the title", p)
		}
	}
}
