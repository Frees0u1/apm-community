package admin

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"design-draft-host/internal/store"
)

const testPort = "8791"

// lockedBuffer is a log sink that is safe for concurrent use.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type env struct {
	t       *testing.T
	h       http.Handler
	st      *store.Store
	token   string
	logs    *lockedBuffer
	dataDir string
	bodies  []string // every response body, to search for the token
}

func newEnv(t *testing.T, maxUpload int64) *env {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	token, err := LoadOrCreateToken(st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var h http.Handler
	if maxUpload > 0 {
		h = newServer(st, token, testPort, logger, maxUpload, nil)
	} else {
		h = New(st, token, testPort, logger, nil)
	}
	return &env{t: t, h: h, st: st, token: token, logs: logs, dataDir: dir}
}

type reqOpt func(*http.Request)

func withToken(tok string) reqOpt { return func(r *http.Request) { r.Header.Set(TokenHeader, tok) } }
func withHost(host string) reqOpt { return func(r *http.Request) { r.Host = host } }
func withHeader(k, v string) reqOpt {
	return func(r *http.Request) { r.Header.Set(k, v) }
}

// do sends a request with a valid Host header unless an option changes it.
func (e *env) do(method, path string, body io.Reader, opts ...reqOpt) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.Host = "127.0.0.1:" + testPort
	for _, o := range opts {
		o(req)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	e.bodies = append(e.bodies, rec.Body.String())
	return rec
}

func (e *env) json(method, path string, v any, opts ...reqOpt) *httptest.ResponseRecorder {
	e.t.Helper()
	raw, _ := json.Marshal(v)
	opts = append([]reqOpt{withHeader("Content-Type", "application/json")}, opts...)
	return e.do(method, path, bytes.NewReader(raw), opts...)
}

func (e *env) write(method, path string, v any) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.json(method, path, v, withToken(e.token))
}

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status %d, want %d, body %s", rec.Code, want, rec.Body.String())
	}
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

type part struct{ field, name, content string }

func multipartBody(t *testing.T, fields map[string]string, parts []part) (io.Reader, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range parts {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", `form-data; name="`+p.field+`"; filename="`+p.name+`"`)
		h.Set("Content-Type", "application/octet-stream")
		pw, err := w.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		pw.Write([]byte(p.content))
	}
	w.Close()
	return &buf, w.FormDataContentType()
}

func (e *env) upload(slug string, fields map[string]string, parts []part, opts ...reqOpt) *httptest.ResponseRecorder {
	e.t.Helper()
	body, ct := multipartBody(e.t, fields, parts)
	opts = append([]reqOpt{withHeader("Content-Type", ct), withToken(e.token)}, opts...)
	return e.do("POST", "/api/drafts/"+slug+"/revisions", body, opts...)
}

func (e *env) createDraft(slug string) {
	e.t.Helper()
	wantStatus(e.t, e.write("POST", "/api/drafts", map[string]any{"slug": slug, "title": "T"}), 201)
}

const indexHTML = "<!doctype html><title>x</title><p>hello</p>"

func zipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(data))
	}
	zw.Close()
	return buf.Bytes()
}

func tarGzBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(data))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestListGetCreateUpdateDeleteDraft(t *testing.T) {
	e := newEnv(t, 0)

	rec := e.do("GET", "/api/drafts", nil)
	wantStatus(t, rec, 200)
	if got := decode[[]store.Draft](t, rec); len(got) != 0 {
		t.Fatalf("list = %v, want empty", got)
	}

	rec = e.write("POST", "/api/drafts", map[string]any{"slug": "alpha", "title": "Alpha", "pr": 5, "issue": 6})
	wantStatus(t, rec, 201)
	d := decode[store.Draft](t, rec)
	if d.Slug != "alpha" || d.Title != "Alpha" || d.PR != 5 || d.Issue != 6 || d.Status != store.StatusActive {
		t.Fatalf("created = %+v", d)
	}
	wantStatus(t, e.write("POST", "/api/drafts", map[string]any{"slug": "alpha"}), 409)
	wantStatus(t, e.write("POST", "/api/drafts", map[string]any{"slug": "Bad Slug"}), 400)
	wantStatus(t, e.json("POST", "/api/drafts", map[string]any{"nope": 1}, withToken(e.token)), 400)

	e.createDraft("beta")
	rec = e.do("GET", "/api/drafts", nil)
	wantStatus(t, rec, 200)
	if got := decode[[]store.Draft](t, rec); len(got) != 2 || got[0].Slug != "alpha" || got[1].Slug != "beta" {
		t.Fatalf("list = %+v", got)
	}

	rec = e.do("GET", "/api/drafts/alpha", nil)
	wantStatus(t, rec, 200)
	if got := decode[store.Draft](t, rec); got.Title != "Alpha" {
		t.Fatalf("get = %+v", got)
	}
	wantStatus(t, e.do("GET", "/api/drafts/missing", nil), 404)

	rec = e.write("PATCH", "/api/drafts/alpha", map[string]any{"title": "Renamed", "status": "archived", "pr": 9})
	wantStatus(t, rec, 200)
	d = decode[store.Draft](t, rec)
	if d.Title != "Renamed" || d.Status != "archived" || d.PR != 9 || d.Issue != 6 {
		t.Fatalf("updated = %+v", d)
	}
	wantStatus(t, e.write("PATCH", "/api/drafts/alpha", map[string]any{"status": "bogus"}), 400)
	wantStatus(t, e.write("PATCH", "/api/drafts/missing", map[string]any{"title": "x"}), 404)

	wantStatus(t, e.do("DELETE", "/api/drafts/alpha", nil, withToken(e.token)), 204)
	wantStatus(t, e.do("GET", "/api/drafts/alpha", nil), 404)
	wantStatus(t, e.do("DELETE", "/api/drafts/alpha", nil, withToken(e.token)), 404)
}

func TestUploadKinds(t *testing.T) {
	site := map[string]string{"index.html": indexHTML, "css/site.css": "p{color:red}"}
	tests := []struct {
		name      string
		parts     []part
		wantFiles int
		wantEntry string
	}{
		{"zip", []part{{"files", "site.zip", string(zipBytes(t, site))}}, 2, "index.html"},
		{"tar.gz", []part{{"files", "site.tar.gz", string(tarGzBytes(t, site))}}, 2, "index.html"},
		{"tgz", []part{{"files", "site.tgz", string(tarGzBytes(t, site))}}, 2, "index.html"},
		{"one file", []part{{"files", "page.html", indexHTML}}, 1, "page.html"},
		{"folder with relative names", []part{
			{"files", "site/index.html", indexHTML},
			{"files", "site/css/site.css", "p{color:red}"},
		}, 2, "index.html"},
		{"several plain names", []part{
			{"files", "index.html", indexHTML},
			{"files", "site.css", "p{color:red}"},
		}, 2, "index.html"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, 0)
			e.createDraft("d")
			rec := e.upload("d", map[string]string{"note": "first", "commit": "abc123"}, tc.parts)
			wantStatus(t, rec, 201)
			rev := decode[store.Revision](t, rec)
			if rev.N != 1 || rev.Files != tc.wantFiles || rev.Entry != tc.wantEntry || rev.Note != "first" || rev.Commit != "abc123" {
				t.Fatalf("revision = %+v", rev)
			}
			dir, err := e.st.RevisionDir("d", 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, tc.wantEntry)); err != nil {
				t.Fatalf("entry not stored: %v", err)
			}
			d := decode[store.Draft](t, e.do("GET", "/api/drafts/d", nil))
			if len(d.Revisions) != 1 {
				t.Fatalf("draft = %+v", d)
			}
		})
	}
}

func TestUploadErrors(t *testing.T) {
	e := newEnv(t, 0)
	e.createDraft("d")

	wantStatus(t, e.upload("missing", nil, []part{{"files", "a.html", indexHTML}}), 404)
	wantStatus(t, e.upload("d", nil, nil), 400)
	wantStatus(t, e.upload("d", nil, []part{{"other", "a.html", indexHTML}}), 400)
	wantStatus(t, e.upload("d", nil, []part{{"files", "bad.zip", "not a zip"}}), 400)
	wantStatus(t, e.upload("d", nil, []part{{"files", "../evil.html", indexHTML}, {"files", "b.html", indexHTML}}), 400)
	wantStatus(t, e.upload("d", nil, []part{{"files", "run.exe", "MZ"}}), 400)
	wantStatus(t, e.do("POST", "/api/drafts/d/revisions", strings.NewReader("plain"),
		withToken(e.token), withHeader("Content-Type", "text/plain")), 400)
	wantStatus(t, e.do("POST", "/api/drafts/d/revisions", strings.NewReader("x"),
		withToken(e.token), withHeader("Content-Type", "multipart/form-data; boundary=zz")), 400)
	if d, _ := e.st.GetDraft("d"); len(d.Revisions) != 0 {
		t.Fatalf("a failed upload left revisions: %+v", d.Revisions)
	}
}

func TestUploadBodyLimit(t *testing.T) {
	e := newEnv(t, 4096)
	e.createDraft("d")
	big := strings.Repeat("a", 64<<10)
	rec := e.upload("d", nil, []part{{"files", "big.html", big}})
	wantStatus(t, rec, 413)
	// A small upload still works.
	wantStatus(t, e.upload("d", nil, []part{{"files", "a.html", "<p>x</p>"}}), 201)
}

func TestDeleteRevision(t *testing.T) {
	e := newEnv(t, 0)
	e.createDraft("d")
	wantStatus(t, e.upload("d", nil, []part{{"files", "a.html", indexHTML}}), 201)
	wantStatus(t, e.upload("d", nil, []part{{"files", "a.html", indexHTML}}), 201)

	wantStatus(t, e.do("DELETE", "/api/drafts/d/revisions/1", nil, withToken(e.token)), 204)
	d := decode[store.Draft](t, e.do("GET", "/api/drafts/d", nil))
	if len(d.Revisions) != 1 || d.Revisions[0].N != 2 {
		t.Fatalf("draft = %+v", d)
	}
	wantStatus(t, e.do("DELETE", "/api/drafts/d/revisions/1", nil, withToken(e.token)), 404)
	wantStatus(t, e.do("DELETE", "/api/drafts/d/revisions/x", nil, withToken(e.token)), 400)
	wantStatus(t, e.do("DELETE", "/api/drafts/zz/revisions/1", nil, withToken(e.token)), 404)
}

// writeRoutes lists each route that changes data.
var writeRoutes = []struct{ method, path string }{
	{"POST", "/api/drafts"},
	{"PATCH", "/api/drafts/d"},
	{"DELETE", "/api/drafts/d"},
	{"POST", "/api/drafts/d/revisions"},
	{"DELETE", "/api/drafts/d/revisions/1"},
}

func TestWriteNeedsToken(t *testing.T) {
	e := newEnv(t, 0)
	e.createDraft("d")
	wantStatus(t, e.upload("d", nil, []part{{"files", "a.html", indexHTML}}), 201)
	for _, rt := range writeRoutes {
		for name, opts := range map[string][]reqOpt{
			"no token":     nil,
			"empty token":  {withToken("")},
			"wrong token":  {withToken("wrong")},
			"prefix token": {withToken(e.token[:len(e.token)-1])},
			"longer token": {withToken(e.token + "0")},
			"other header": {withHeader("x-ddh-token-x", e.token)},
		} {
			rec := e.do(rt.method, rt.path, strings.NewReader("{}"), opts...)
			if rec.Code != 403 {
				t.Errorf("%s %s with %s: status %d, want 403", rt.method, rt.path, name, rec.Code)
			}
		}
	}
	// Nothing changed.
	d, err := e.st.GetDraft("d")
	if err != nil || len(d.Revisions) != 1 {
		t.Fatalf("draft after refused writes = %+v, %v", d, err)
	}
	// Reads need no token.
	wantStatus(t, e.do("GET", "/api/drafts", nil), 200)
}

// AC-8: with /mcp mounted, only /mcp skips the token. Every other write route
// still needs it, and /mcp keeps the Host check.
func TestMCPMountSkipsTokenOnlyForMCP(t *testing.T) {
	e := newEnv(t, 0)
	e.createDraft("d")
	wantStatus(t, e.upload("d", nil, []part{{"files", "a.html", indexHTML}}), 201)
	stub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) })
	e.h = New(e.st, e.token, testPort, slog.New(slog.NewTextHandler(io.Discard, nil)), stub)

	for _, method := range []string{"POST", "GET", "DELETE"} {
		wantStatus(t, e.do(method, "/mcp", strings.NewReader("{}")), http.StatusTeapot)
	}
	wantStatus(t, e.do("POST", "/mcp", strings.NewReader("{}"), withHost("evil.example")), 403)
	for _, rt := range writeRoutes {
		if rec := e.do(rt.method, rt.path, strings.NewReader("{}")); rec.Code != 403 {
			t.Errorf("%s %s without token: status %d, want 403", rt.method, rt.path, rec.Code)
		}
	}
	// A path under /mcp/ is not the endpoint and keeps the token check.
	if rec := e.do("POST", "/mcp/x", strings.NewReader("{}")); rec.Code != 403 {
		t.Errorf("POST /mcp/x: status %d, want 403", rec.Code)
	}
	d, err := e.st.GetDraft("d")
	if err != nil || len(d.Revisions) != 1 {
		t.Fatalf("draft after refused writes = %+v, %v", d, err)
	}
}

// A streamed response must flush through the request log, with both ways to
// flush.
func TestFlushReachesClient(t *testing.T) {
	e := newEnv(t, 0)
	for name, flush := range map[string]func(http.ResponseWriter){
		"Flusher":            func(w http.ResponseWriter) { w.(http.Flusher).Flush() },
		"ResponseController": func(w http.ResponseWriter) { http.NewResponseController(w).Flush() },
	} {
		stub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { flush(w) })
		h := New(e.st, e.token, testPort, slog.New(slog.NewTextHandler(io.Discard, nil)), stub)
		req := httptest.NewRequest("GET", "/mcp", nil)
		req.Host = "127.0.0.1:" + testPort
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if !rec.Flushed {
			t.Errorf("%s: the flush did not reach the response writer", name)
		}
	}
}

func TestTokenMatches(t *testing.T) {
	if !tokenMatches("abc", "abc") || tokenMatches("abc", "abd") || tokenMatches("abc", "") || tokenMatches("abc", "abcd") {
		t.Fatal("tokenMatches gives a wrong answer")
	}
}

func TestCrossOriginRefused(t *testing.T) {
	e := newEnv(t, 0)
	e.createDraft("d")
	for name, opts := range map[string][]reqOpt{
		"other origin":        {withHeader("Origin", "http://evil.example")},
		"other loopback port": {withHeader("Origin", "http://127.0.0.1:9999")},
		"cross-site fetch":    {withHeader("Sec-Fetch-Site", "cross-site")},
		"same-site fetch":     {withHeader("Sec-Fetch-Site", "same-site")},
	} {
		opts = append([]reqOpt{withToken(e.token)}, opts...)
		rec := e.json("POST", "/api/drafts", map[string]any{"slug": "x"}, opts...)
		if rec.Code != 403 {
			t.Errorf("%s: status %d, want 403", name, rec.Code)
		}
		rec = e.do("DELETE", "/api/drafts/d", nil, opts...)
		if rec.Code != 403 {
			t.Errorf("%s DELETE: status %d, want 403", name, rec.Code)
		}
	}
	if _, err := e.st.GetDraft("x"); err == nil {
		t.Fatal("a cross-origin POST created a draft")
	}
	if _, err := e.st.GetDraft("d"); err != nil {
		t.Fatal("a cross-origin DELETE removed a draft")
	}
	// The same origin passes.
	rec := e.json("POST", "/api/drafts", map[string]any{"slug": "x"},
		withToken(e.token), withHeader("Origin", "http://127.0.0.1:"+testPort), withHeader("Sec-Fetch-Site", "same-origin"))
	wantStatus(t, rec, 201)
}

func TestWrongHostRefused(t *testing.T) {
	e := newEnv(t, 0)
	e.createDraft("d")
	for _, host := range []string{
		"evil.example", "evil.example:" + testPort, "127.0.0.1", "127.0.0.1:9999", "localhost",
		"localhost:9999", "[::1]:" + testPort, "127.0.0.2:" + testPort, "", "127.0.0.1:" + testPort + ".evil.example",
	} {
		for _, rt := range []struct{ method, path string }{
			{"GET", "/"}, {"GET", "/app.js"}, {"GET", "/api/drafts"}, {"GET", "/api/drafts/d"},
			{"POST", "/api/drafts"}, {"DELETE", "/api/drafts/d"},
		} {
			rec := e.do(rt.method, rt.path, strings.NewReader("{}"), withHost(host), withToken(e.token))
			if rec.Code != 403 {
				t.Errorf("Host %q %s %s: status %d, want 403", host, rt.method, rt.path, rec.Code)
			}
			if strings.Contains(rec.Body.String(), e.token) {
				t.Errorf("Host %q %s %s: the response holds the token", host, rt.method, rt.path)
			}
		}
	}
	for _, host := range []string{"127.0.0.1:" + testPort, "localhost:" + testPort} {
		wantStatus(t, e.do("GET", "/", nil, withHost(host)), 200)
		wantStatus(t, e.do("GET", "/api/drafts", nil, withHost(host)), 200)
	}
}

// A browser sends no port in the Host header when the listener uses port 80.
func TestHostWithoutPortOnPort80(t *testing.T) {
	e := newEnv(t, 0)
	logger := slog.New(slog.NewTextHandler(e.logs, nil))
	h80 := New(e.st, e.token, "80", logger, nil)
	get := func(h http.Handler, host string) int {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for _, host := range []string{"127.0.0.1", "localhost", "127.0.0.1:80", "localhost:80"} {
		if code := get(h80, host); code != 200 {
			t.Errorf("port 80, Host %q: status %d, want 200", host, code)
		}
	}
	for _, host := range []string{"evil.example", "evil.example:80", "127.0.0.1:8080", "", "127.0.0.2"} {
		if code := get(h80, host); code != 403 {
			t.Errorf("port 80, Host %q: status %d, want 403", host, code)
		}
	}
	// Another port still needs the port in the Host header.
	if code := get(e.h, "127.0.0.1"); code != 403 {
		t.Errorf("port %s, Host without port: status %d, want 403", testPort, code)
	}
}

func TestPageHoldsTokenOnlyInMeta(t *testing.T) {
	e := newEnv(t, 0)
	rec := e.do("GET", "/", nil)
	wantStatus(t, rec, 200)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type %q", ct)
	}
	meta := `<meta name="ddh-token" content="` + e.token + `">`
	if !strings.Contains(rec.Body.String(), meta) {
		t.Fatal("the page has no token meta tag")
	}
	if strings.Count(rec.Body.String(), e.token) != 1 {
		t.Fatal("the page holds the token more than once")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("the page can be cached")
	}
	for _, p := range []string{"/app.js", "/app.css"} {
		r := e.do("GET", p, nil)
		wantStatus(t, r, 200)
		if strings.Contains(r.Body.String(), e.token) {
			t.Fatalf("%s holds the token", p)
		}
	}
	wantStatus(t, e.do("GET", "/nope", nil), 404)
	wantStatus(t, e.do("GET", "/index.html", nil), 404)
}

func TestPageHasDragAndDropActions(t *testing.T) {
	e := newEnv(t, 0)
	js := e.do("GET", "/app.js", nil).Body.String()
	for _, want := range []string{
		"ondrop", "ondragover", "webkitGetAsEntry", "webkitdirectory", // drag-and-drop and folders
		`"/api/drafts"`, `"PATCH"`, `"DELETE"`, "/revisions", "X-DDH-Token", // each API action
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}

func TestTokenNeverInResponsesOrLogs(t *testing.T) {
	e := newEnv(t, 0)
	e.createDraft("d")
	good := withToken(e.token)

	// Success and failure paths, with the real token and with a wrong one.
	e.write("PATCH", "/api/drafts/d", map[string]any{"status": "bogus"})
	e.write("POST", "/api/drafts", map[string]any{"slug": "d"})
	e.json("POST", "/api/drafts", map[string]any{"slug": "z"})
	e.json("POST", "/api/drafts", map[string]any{"slug": "z"}, withToken("wrong"))
	e.do("POST", "/api/drafts", strings.NewReader("{not json"), good)
	e.do("POST", "/api/drafts", strings.NewReader(`{"slug":"Bad-`+e.token+`"}`), good)
	e.upload("d", nil, []part{{"files", "bad.zip", "nope"}})
	e.upload("d", nil, []part{{"files", "a.html", indexHTML}})
	e.upload("zz", nil, []part{{"files", "a.html", indexHTML}})
	e.do("DELETE", "/api/drafts/d/revisions/7", nil, good)
	e.do("GET", "/api/drafts?token="+e.token, nil)
	e.do("GET", "/api/drafts/d", nil, good)
	e.do("GET", "/api/drafts", nil, withHost("evil.example"), good)
	e.do("POST", "/api/drafts", strings.NewReader("{}"), good, withHeader("Origin", "http://evil.example"))
	e.do("GET", "/missing", nil, good)

	for i, b := range e.bodies {
		if strings.Contains(b, e.token) {
			// The only request that may echo a token is the one that sent the
			// token as a slug: its error names the invalid slug.
			if !strings.Contains(b, "invalid slug") {
				t.Errorf("response %d holds the token: %s", i, b)
			}
		}
	}
	if strings.Contains(e.logs.String(), e.token) {
		t.Fatalf("the log holds the token:\n%s", e.logs.String())
	}
	if e.logs.String() == "" {
		t.Fatal("the test captured no log lines")
	}
	// The token file is the one place that holds it.
	raw, err := os.ReadFile(filepath.Join(e.dataDir, "token"))
	if err != nil || !strings.Contains(string(raw), e.token) {
		t.Fatalf("token file: %q, %v", raw, err)
	}
}

func TestInternalErrorHidesDetails(t *testing.T) {
	e := newEnv(t, 0)
	e.createDraft("d")
	// Break the store: remove the data folder so that a write fails with an
	// operating system error that names a path.
	if err := os.RemoveAll(filepath.Join(e.dataDir, "tmp")); err != nil {
		t.Fatal(err)
	}
	rec := e.upload("d", nil, []part{{"files", "a.html", indexHTML}})
	wantStatus(t, rec, 500)
	if strings.Contains(rec.Body.String(), e.dataDir) || strings.Contains(rec.Body.String(), "no such file") {
		t.Fatalf("the error response names a path: %s", rec.Body.String())
	}
	if !strings.Contains(e.logs.String(), "request failed") {
		t.Fatal("the failure is not in the log")
	}
}

func TestPanicIsRecovered(t *testing.T) {
	e := newEnv(t, 0)
	s := &server{log: slog.New(slog.NewTextHandler(e.logs, nil))}
	h := s.logRequests(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(e.token) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	wantStatus(t, rec, 500)
	if strings.Contains(e.logs.String(), e.token) || strings.Contains(rec.Body.String(), e.token) {
		t.Fatal("a panic value reached the log or the response")
	}
}
