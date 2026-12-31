package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"design-draft-host/internal/store"
)

func tcp(t *testing.T) listener {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return listener{newServer(http.NotFoundHandler()), ln}
}

func reachable(addr string) bool {
	c, err := net.DialTimeout("tcp4", addr, 200*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func within(t *testing.T, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("serveAll did not return")
		return nil
	}
}

// A cancelled context stops both servers.
func TestServeAllStopsBothOnCancel(t *testing.T) {
	a, v := tcp(t), tcp(t)
	aAddr, vAddr := a.ln.Addr().String(), v.ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveAll(ctx, []listener{a, v}) }()
	deadline := time.Now().Add(5 * time.Second)
	for !(reachable(aAddr) && reachable(vAddr)) {
		if time.Now().After(deadline) {
			t.Fatal("servers did not start")
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serveAll = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serveAll did not return")
	}
	if reachable(aAddr) || reachable(vAddr) {
		t.Fatal("a listener stays open after the stop")
	}
}

// A failure of one Serve stops the other server and gives the error.
func TestServeAllStopsBothOnError(t *testing.T) {
	a, v := tcp(t), tcp(t)
	vAddr := v.ln.Addr().String()
	a.ln.Close() // Serve on a closed listener fails at once.
	err := within(t, func() error { return serveAll(context.Background(), []listener{a, v}) })
	if err == nil {
		t.Fatal("serveAll hid the error")
	}
	if errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("err = %v", err)
	}
	if reachable(vAddr) {
		t.Fatal("the second listener stays open after the first failed")
	}
}

func TestParseLoopbackAccepts(t *testing.T) {
	got, err := parseLoopback("127.0.0.1:8791")
	if err != nil || got != "127.0.0.1:8791" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestParseLoopbackRefuses(t *testing.T) {
	for _, addr := range []string{
		"", "8791", ":8791", "0.0.0.0:8791", "[::1]:8791", "::1", "[::]:8791", "localhost:8791",
		"10.0.0.5:8791", "192.168.1.2:8791", "127.0.0.2:8791", "127.0.0.1", "127.0.0.1:", "127.0.0.1:0",
		"127.0.0.1:70000", "127.0.0.1:abc", "[::ffff:127.0.0.1]:8791", "example.com:8791", "127.0.0.1:8791:1",
	} {
		if got, err := parseLoopback(addr); err == nil {
			t.Errorf("parseLoopback(%q) = %q, want an error", addr, got)
		}
	}
}

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadConfigDefaults(t *testing.T) {
	c, err := loadConfig(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "data" || c.AdminAddr != "127.0.0.1:8791" || c.ViewAddr != "127.0.0.1:8792" {
		t.Fatalf("defaults = %+v", c)
	}
}

func TestLoadConfigReadsEnvironment(t *testing.T) {
	c, err := loadConfig(env(map[string]string{
		"DDH_DATA_DIR": "/somewhere", "DDH_ADMIN_ADDR": "127.0.0.1:9001", "DDH_VIEW_ADDR": "127.0.0.1:9002",
	}))
	if err != nil || c.DataDir != "/somewhere" || c.AdminAddr != "127.0.0.1:9001" || c.ViewAddr != "127.0.0.1:9002" {
		t.Fatalf("config = %+v, %v", c, err)
	}
}

func TestLoadConfigRefusesNonLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8791", "[::1]:8791", "10.1.2.3:8791", "localhost:8791", ":8791"} {
		_, err := loadConfig(env(map[string]string{"DDH_ADMIN_ADDR": addr}))
		if err == nil || !strings.Contains(err.Error(), "DDH_ADMIN_ADDR") {
			t.Errorf("admin %q: err = %v, want a refusal that names DDH_ADMIN_ADDR", addr, err)
		}
		_, err = loadConfig(env(map[string]string{"DDH_VIEW_ADDR": addr}))
		if err == nil || !strings.Contains(err.Error(), "DDH_VIEW_ADDR") {
			t.Errorf("view %q: err = %v, want a refusal that names DDH_VIEW_ADDR", addr, err)
		}
	}
	if _, err := loadConfig(env(map[string]string{"DDH_ADMIN_ADDR": "127.0.0.1:9000", "DDH_VIEW_ADDR": "127.0.0.1:9000"})); err == nil {
		t.Error("equal admin and view addresses were accepted")
	}
}

func TestLoadConfigRoots(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	list := a + string(os.PathListSeparator) + string(os.PathListSeparator) + b
	c, err := loadConfig(env(map[string]string{"DDH_ROOTS": list}))
	if err != nil || len(c.Roots) != 2 || c.Roots[0] != a || c.Roots[1] != b {
		t.Fatalf("roots = %+v, %v", c.Roots, err)
	}
	c, err = loadConfig(env(nil))
	if err != nil || len(c.Roots) != 0 {
		t.Fatalf("default roots = %+v, %v", c.Roots, err)
	}
	_, err = loadConfig(env(map[string]string{"DDH_ROOTS": "relative/dir"}))
	if err == nil || !strings.Contains(err.Error(), "DDH_ROOTS") {
		t.Fatalf("relative root: err = %v", err)
	}
}

// The default roots are the repository root and its .worktrees folder, found
// by a walk up from the working folder.
func TestDefaultRoots(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(repo+"/.git", []byte("gitdir: elsewhere"), 0o644); err != nil {
		t.Fatal(err)
	}
	deep := repo + "/demos/design-draft-host"
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	got := defaultRoots(deep)
	if len(got) != 2 || got[0] != repo || got[1] != repo+"/.worktrees" {
		t.Fatalf("roots = %v", got)
	}
	// No .git entry on the way up: no root. Skip when the test folder has a
	// repository above it.
	plain := t.TempDir()
	if got := defaultRoots(plain); got != nil {
		t.Skipf("a repository holds the temp folder: %v", got)
	}
}

func TestLoadConfigAllowLogins(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"", nil},
		{" , ,", nil},
		{"a@x.test", []string{"a@x.test"}},
		{" a@x.test , b@x.test ,, c@x.test,", []string{"a@x.test", "b@x.test", "c@x.test"}},
	} {
		got, err := loadConfig(env(map[string]string{"DDH_ALLOW_LOGINS": c.in}))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(got.AllowLogins, "|") != strings.Join(c.want, "|") || len(got.AllowLogins) != len(c.want) {
			t.Errorf("DDH_ALLOW_LOGINS=%q: got %q, want %q", c.in, got.AllowLogins, c.want)
		}
	}
}

// viewHandler wraps the view handler with the allowlist.
func TestViewHandlerAppliesAllowList(t *testing.T) {
	st, err := store.Open(t.TempDir(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	get := func(cfg config) int {
		r := httptest.NewRequest(http.MethodGet, "/api/drafts", nil)
		r.Host = "host.tailnet.test"
		w := httptest.NewRecorder()
		viewHandler(cfg, st, logger).ServeHTTP(w, r)
		return w.Code
	}
	if got := get(config{}); got != 200 {
		t.Errorf("no allowlist: status = %d, want 200", got)
	}
	if got := get(config{AllowLogins: []string{"a@x.test"}}); got != 403 {
		t.Errorf("allowlist, no login: status = %d, want 403", got)
	}
}

// In a linked worktree, .git is a file. The roots follow it to the main
// repository, and also hold the worktree itself.
func TestDefaultRootsLinkedWorktree(t *testing.T) {
	base := t.TempDir()
	main := base + "/main"
	wt := base + "/elsewhere/wt"
	gitdir := main + "/.git/worktrees/wt"
	for _, d := range []string{gitdir, wt + "/demos/x"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(gitdir+"/commondir", []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wt+"/.git", []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := defaultRoots(wt + "/demos/x")
	want := []string{main, main + "/.worktrees", wt}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("roots = %v, want %v", got, want)
	}
	// A .git file with another form falls back to the worktree itself.
	if err := os.WriteFile(wt+"/.git", []byte("nonsense"), 0o644); err != nil {
		t.Fatal(err)
	}
	got = defaultRoots(wt)
	if len(got) != 2 || got[0] != wt {
		t.Fatalf("fallback roots = %v", got)
	}
}

// A refused address stops run before it opens the data folder or listens.
func TestRunRefusesBeforeTouchingData(t *testing.T) {
	dir := t.TempDir() + "/data"
	t.Setenv("DDH_DATA_DIR", dir)
	t.Setenv("DDH_ADMIN_ADDR", "0.0.0.0:8791")
	if err := run(nil); err == nil {
		t.Fatal("run accepted 0.0.0.0")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("run created the data folder before it refused the address")
	}
}
