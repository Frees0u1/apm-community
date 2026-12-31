package mcpserver_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"design-draft-host/internal/admin"
	"design-draft-host/internal/mcpserver"
	"design-draft-host/internal/store"
)

type env struct {
	t       *testing.T
	st      *store.Store
	root    string // the allowed root
	dataDir string
	srv     *httptest.Server
	cs      *mcp.ClientSession
}

const viewBase = "http://127.0.0.1:8792"

func newEnv(t *testing.T) *env {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	dataDir := filepath.Join(base, "data")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dataDir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := store.NewPathPolicy([]string{root}, st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	// The admin handler needs the port of the test server. Start the server
	// first and set the handler after.
	var h http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	h = admin.New(st, "secret-token", u.Port(), quiet, mcpserver.New(st, policy, viewBase, quiet))

	e := &env{t: t, st: st, root: root, dataDir: dataDir, srv: srv}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	// No token header: an agent has none.
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	e.cs = cs
	return e
}

// call runs a tool. A protocol error fails the test.
func (e *env) call(name string, args any) *mcp.CallToolResult {
	e.t.Helper()
	res, err := e.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		e.t.Fatalf("%s: protocol error: %v", name, err)
	}
	return res
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// ok runs a tool, wants success and decodes the structured result into out.
func (e *env) ok(name string, args any, out any) {
	e.t.Helper()
	res := e.call(name, args)
	if res.IsError {
		e.t.Fatalf("%s: tool error: %s", name, text(res))
	}
	if out == nil {
		return
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		e.t.Fatalf("%s: decode %s: %v", name, raw, err)
	}
}

// fails runs a tool, wants a tool error (not a protocol error) and returns its
// text.
func (e *env) fails(name string, args any) string {
	e.t.Helper()
	res := e.call(name, args)
	if !res.IsError {
		e.t.Fatalf("%s: want a tool error, got %s", name, text(res))
	}
	return text(res)
}

type args = map[string]any

func (e *env) write(rel, content string) string {
	e.t.Helper()
	p := filepath.Join(e.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
	return p
}

type pushed struct {
	Reference string         `json:"reference"`
	URL       string         `json:"url"`
	Revision  store.Revision `json:"revision"`
}

// AC-1: every tool works through the full admin handler with no token.
func TestAllToolsThroughAdminHandler(t *testing.T) {
	e := newEnv(t)

	var d store.Draft
	e.ok("create_draft", args{"pr": 7, "title": "First"}, &d)
	if d.Slug != "pr-7" || d.PR != 7 || d.Title != "First" || d.Status != store.StatusActive {
		t.Fatalf("create_draft: %+v", d)
	}
	e.ok("update_draft", args{"slug": "pr-7", "title": "Second", "issue": 3}, &d)
	if d.Title != "Second" || d.Issue != 3 {
		t.Fatalf("update_draft: %+v", d)
	}
	var list struct{ Drafts []store.Draft }
	e.ok("list_drafts", args{"pr": 7}, &list)
	if len(list.Drafts) != 1 {
		t.Fatalf("list_drafts: %+v", list)
	}
	e.ok("list_drafts", args{"status": "archived"}, &list)
	if len(list.Drafts) != 0 {
		t.Fatalf("list_drafts archived: %+v", list)
	}
	e.ok("get_draft", args{"slug": "pr-7"}, &d)
	if d.Slug != "pr-7" || len(d.Revisions) != 0 {
		t.Fatalf("get_draft: %+v", d)
	}

	var p pushed
	e.ok("push_revision", args{"slug": "pr-7", "files": []args{
		{"name": "index.html", "text": "<h1>hi</h1>"},
	}, "note": "n1"}, &p)
	if p.Reference != "pr-7/r1" || p.Revision.Note != "n1" {
		t.Fatalf("push_revision: %+v", p)
	}

	var rev struct {
		Reference string
		Files     []struct {
			Path  string
			Bytes int64
		}
	}
	e.ok("get_revision", args{"slug": "pr-7", "revision": 1}, &rev)
	if rev.Reference != "pr-7/r1" || len(rev.Files) != 1 || rev.Files[0].Path != "index.html" {
		t.Fatalf("get_revision: %+v", rev)
	}
	var rf struct{ Text string }
	e.ok("read_file", args{"slug": "pr-7", "revision": 1, "path": "index.html"}, &rf)
	if rf.Text != "<h1>hi</h1>" {
		t.Fatalf("read_file: %+v", rf)
	}

	e.ok("delete_revision", args{"slug": "pr-7", "revision": 1, "confirm": true}, nil)
	e.ok("get_draft", args{"slug": "pr-7"}, &d)
	if len(d.Revisions) != 0 {
		t.Fatalf("revision stays after delete_revision: %+v", d)
	}
	e.ok("delete_draft", args{"slug": "pr-7", "confirm": true}, nil)
	if _, err := e.st.GetDraft("pr-7"); err == nil {
		t.Fatal("draft stays after delete_draft")
	}
}

// AC-3: inline files, one text and one base64.
func TestPushRevisionInlineFiles(t *testing.T) {
	e := newEnv(t)
	e.ok("create_draft", args{"slug": "inline"}, nil)
	png := []byte{0x89, 'P', 'N', 'G', 0, 1, 2}
	var p pushed
	e.ok("push_revision", args{"slug": "inline", "files": []args{
		{"name": "index.html", "text": "<p>x</p>"},
		{"name": "img/a.png", "base64": base64.StdEncoding.EncodeToString(png)},
	}}, &p)
	if p.Reference != "inline/r1" {
		t.Fatalf("reference %q", p.Reference)
	}
	if p.URL != viewBase+"/p/inline/r1/" {
		t.Fatalf("url %q", p.URL)
	}
	if p.Revision.Files != 2 {
		t.Fatalf("files %d", p.Revision.Files)
	}
	dir, err := e.st.RevisionDir("inline", 1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "img", "a.png"))
	if err != nil || !bytes.Equal(got, png) {
		t.Fatalf("png content %v %v", got, err)
	}
}

// An inline revision above the 4 MiB default of the SDK body limit works.
func TestPushRevisionLargeInline(t *testing.T) {
	e := newEnv(t)
	e.ok("create_draft", args{"slug": "big"}, nil)
	data := bytes.Repeat([]byte{0x89, 'P', 'N', 'G'}, 1<<20) // 4 MiB, 5.6 MiB as base64
	var p pushed
	e.ok("push_revision", args{"slug": "big", "files": []args{
		{"name": "a.png", "base64": base64.StdEncoding.EncodeToString(data)},
	}}, &p)
	if p.Reference != "big/r1" || p.Revision.Bytes != int64(len(data)) {
		t.Fatalf("%+v", p)
	}
}

// AC-2: the path policy.
func TestPushRevisionPath(t *testing.T) {
	e := newEnv(t)
	e.ok("create_draft", args{"slug": "p"}, nil)

	// Accepted: a folder, a zip archive and one file inside the root.
	e.write("proto/index.html", "<h1>dir</h1>")
	e.write("proto/app.css", "body{}")
	var p pushed
	e.ok("push_revision", args{"slug": "p", "path": filepath.Join(e.root, "proto")}, &p)
	if p.Reference != "p/r1" || p.Revision.Files != 2 {
		t.Fatalf("folder: %+v", p)
	}

	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w, _ := zw.Create("index.html")
	w.Write([]byte("<h1>zip</h1>"))
	zw.Close()
	zipPath := e.write("out.zip", zbuf.String())
	e.ok("push_revision", args{"slug": "p", "path": zipPath}, &p)
	if p.Reference != "p/r2" {
		t.Fatalf("zip: %+v", p)
	}
	one := e.write("single.html", "<h1>one</h1>")
	e.ok("push_revision", args{"slug": "p", "path": one}, &p)
	if p.Reference != "p/r3" {
		t.Fatalf("file: %+v", p)
	}

	// Refused: outside the roots.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "index.html"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if msg := e.fails("push_revision", args{"slug": "p", "path": outside}); !strings.Contains(msg, "path not allowed") {
		t.Fatalf("outside: %q", msg)
	}

	// Refused: a link inside the root that leaves it.
	link := filepath.Join(e.root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if msg := e.fails("push_revision", args{"slug": "p", "path": link}); !strings.Contains(msg, "path not allowed") {
		t.Fatalf("link: %q", msg)
	}

	// Refused: the data folder, also when it lies under a root.
	if msg := e.fails("push_revision", args{"slug": "p", "path": e.dataDir}); !strings.Contains(msg, "path not allowed") {
		t.Fatalf("data folder: %q", msg)
	}
	if msg := e.fails("push_revision", args{"slug": "p", "path": filepath.Dir(e.dataDir)}); !strings.Contains(msg, "path not allowed") {
		t.Fatalf("folder that holds the data folder: %q", msg)
	}

	// Refused: a relative path.
	if msg := e.fails("push_revision", args{"slug": "p", "path": "proto"}); !strings.Contains(msg, "absolute") {
		t.Fatalf("relative: %q", msg)
	}

	d, _ := e.st.GetDraft("p")
	if len(d.Revisions) != 3 {
		t.Fatalf("a refused push stored a revision: %d", len(d.Revisions))
	}
}

// AC-4: delete tools need confirm.
func TestDeleteNeedsConfirm(t *testing.T) {
	e := newEnv(t)
	e.ok("create_draft", args{"slug": "keep"}, nil)
	e.ok("push_revision", args{"slug": "keep", "files": []args{{"name": "index.html", "text": "x"}}}, nil)

	for _, a := range []args{
		{"slug": "keep", "revision": 1},
		{"slug": "keep", "revision": 1, "confirm": false},
	} {
		if msg := e.fails("delete_revision", a); !strings.Contains(msg, "confirm") {
			t.Fatalf("delete_revision: %q", msg)
		}
	}
	for _, a := range []args{{"slug": "keep"}, {"slug": "keep", "confirm": false}} {
		if msg := e.fails("delete_draft", a); !strings.Contains(msg, "confirm") {
			t.Fatalf("delete_draft: %q", msg)
		}
	}
	d, err := e.st.GetDraft("keep")
	if err != nil || len(d.Revisions) != 1 {
		t.Fatalf("draft changed: %+v %v", d, err)
	}
	dir, _ := e.st.RevisionDir("keep", 1)
	if _, err := os.Stat(filepath.Join(dir, "index.html")); err != nil {
		t.Fatalf("revision files changed: %v", err)
	}
}

// AC-5: the hints.
func TestToolAnnotations(t *testing.T) {
	e := newEnv(t)
	res, err := e.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		tools[tool.Name] = tool
	}
	if len(tools) != 9 {
		t.Fatalf("want 9 tools, got %d", len(tools))
	}
	for _, n := range []string{"list_drafts", "get_draft", "get_revision", "read_file"} {
		a := tools[n].Annotations
		if a == nil || !a.ReadOnlyHint {
			t.Errorf("%s: want ReadOnlyHint", n)
		}
	}
	for _, n := range []string{"delete_revision", "delete_draft"} {
		a := tools[n].Annotations
		if a == nil || a.DestructiveHint == nil || !*a.DestructiveHint {
			t.Errorf("%s: want DestructiveHint", n)
		}
	}
	for _, n := range []string{"create_draft", "update_draft", "push_revision"} {
		a := tools[n].Annotations
		if a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
			t.Errorf("%s: want DestructiveHint false", n)
		}
	}
}

// AC-6: a Host header that is not a loopback name is refused, for every method
// the SDK client uses.
func TestHostCheck(t *testing.T) {
	e := newEnv(t)
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		req, _ := http.NewRequest(method, e.srv.URL+"/mcp", strings.NewReader(`{}`))
		req.Host = "evil.example"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: status %d", method, resp.StatusCode)
		}
	}
	// A cross-site browser write is refused too.
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site: status %d", resp.StatusCode)
	}
}

// AC-7: caller errors are tool results with IsError, not protocol errors.
func TestCallerErrorsAreToolErrors(t *testing.T) {
	e := newEnv(t)
	e.ok("create_draft", args{"slug": "d"}, nil)
	e.ok("push_revision", args{"slug": "d", "files": []args{{"name": "big.txt", "text": strings.Repeat("a", 100)}}}, nil)

	cases := []struct {
		name string
		tool string
		args args
		want string
	}{
		{"unknown slug", "get_draft", args{"slug": "nope"}, "not found"},
		{"invalid slug", "get_draft", args{"slug": "Bad Slug!"}, "invalid slug"},
		{"missing source", "push_revision", args{"slug": "d"}, "path or files"},
		{"both sources", "push_revision", args{"slug": "d", "path": "/x", "files": []args{{"name": "a.txt", "text": "x"}}}, "not both"},
		{"no slug no pr", "create_draft", args{}, "slug"},
		{"duplicate draft", "create_draft", args{"slug": "d"}, "already exists"},
		{"bad status", "update_draft", args{"slug": "d", "status": "weird"}, "invalid status"},
		{"bad filter status", "list_drafts", args{"status": "weird"}, "status"},
		{"unknown revision", "get_revision", args{"slug": "d", "revision": 9}, "not found"},
		{"over-limit read", "read_file", args{"slug": "d", "revision": 1, "path": "big.txt", "max_bytes": 10}, "over the limit"},
		{"binary read", "read_file", args{"slug": "d", "revision": 1, "path": "a.png"}, "text files"},
		{"missing file", "read_file", args{"slug": "d", "revision": 1, "path": "none.txt"}, "not found"},
		{"escaping read", "read_file", args{"slug": "d", "revision": 1, "path": "../../draft.json"}, "not found"},
		{"bad base64", "push_revision", args{"slug": "d", "files": []args{{"name": "a.png", "base64": "!!"}}}, "base64"},
		{"unsafe name", "push_revision", args{"slug": "d", "files": []args{{"name": "../x.txt", "text": "x"}}}, "unsafe path"},
		{"bad file type", "push_revision", args{"slug": "d", "files": []args{{"name": "run.exe", "text": "x"}}}, "file type not allowed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			msg := e.fails(c.tool, c.args)
			if !strings.Contains(msg, c.want) {
				t.Fatalf("want %q in %q", c.want, msg)
			}
		})
	}
}

func TestReadFileLimit(t *testing.T) {
	e := newEnv(t)
	e.ok("create_draft", args{"slug": "d"}, nil)
	e.ok("push_revision", args{"slug": "d", "files": []args{{"name": "a.txt", "text": "0123456789"}}}, nil)
	var rf struct {
		Bytes int
		Text  string
	}
	e.ok("read_file", args{"slug": "d", "revision": 1, "path": "a.txt", "max_bytes": 10}, &rf)
	if rf.Bytes != 10 || rf.Text != "0123456789" {
		t.Fatalf("%+v", rf)
	}
	// A max_bytes above the hard limit does not raise the limit.
	big := strings.Repeat("a", mcpserver.DefaultReadBytes+1)
	e.ok("push_revision", args{"slug": "d", "files": []args{{"name": "big.txt", "text": big}}}, nil)
	msg := e.fails("read_file", args{"slug": "d", "revision": 2, "path": "big.txt", "max_bytes": 10 * mcpserver.DefaultReadBytes})
	if !strings.Contains(msg, "over the limit") {
		t.Fatalf("%q", msg)
	}
}

// A store failure that is not a client error gives a fixed text.
func TestInternalErrorHidesDetail(t *testing.T) {
	e := newEnv(t)
	e.ok("create_draft", args{"slug": "d"}, nil)
	// Break the tmp folder, so that the staging step of AddRevision fails with
	// an error that holds a path.
	if err := os.RemoveAll(filepath.Join(e.st.Dir(), "tmp")); err != nil {
		t.Fatal(err)
	}
	msg := e.fails("push_revision", args{"slug": "d", "files": []args{{"name": "a.txt", "text": "x"}}})
	if msg != "internal error" {
		t.Fatalf("%q", msg)
	}
}
