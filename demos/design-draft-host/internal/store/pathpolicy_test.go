package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPathPolicy(t *testing.T) {
	base := t.TempDir() // on macOS this folder sits behind a symbolic link
	repo := filepath.Join(base, "repo")
	worktrees := filepath.Join(repo, ".worktrees")
	outside := filepath.Join(base, "outside")
	data := filepath.Join(repo, "demos", "ddh", "data")
	for _, d := range []string{repo, worktrees, outside, data, filepath.Join(worktrees, "issue-1")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(repo, "ok.html"), "x")
	outsideData := filepath.Join(repo, "docs")
	write(t, filepath.Join(outsideData, "a.html"), "x")
	write(t, filepath.Join(outside, "secret.html"), "x")
	write(t, filepath.Join(data, "draft.json"), "{}")
	write(t, filepath.Join(worktrees, "issue-1", "a.html"), "x")
	// A sibling whose name starts like the repo root.
	sibling := repo + "-other"
	write(t, filepath.Join(sibling, "a.html"), "x")

	p, err := NewPathPolicy(DefaultRoots(repo), data)
	if err != nil {
		t.Fatal(err)
	}

	allowed := []string{
		filepath.Join(repo, "ok.html"),
		outsideData,
		filepath.Join(worktrees, "issue-1", "a.html"),
		filepath.Join(repo, "demos", "..", "ok.html"),
	}
	for _, path := range allowed {
		if _, err := p.Check(path); err != nil {
			t.Errorf("Check(%q): %v", path, err)
		}
	}

	refused := map[string]string{
		"outside":             filepath.Join(outside, "secret.html"),
		"sibling prefix":      filepath.Join(sibling, "a.html"),
		"parent of root":      base,
		"data folder":         data,
		"root holds data":     repo,
		"folder holds data":   filepath.Join(repo, "demos", "ddh"),
		"file in data folder": filepath.Join(data, "draft.json"),
		"missing path":        filepath.Join(repo, "nope.html"),
		"dot dot escape":      filepath.Join(repo, "..", "outside", "secret.html"),
	}
	for label, path := range refused {
		if _, err := p.Check(path); err == nil {
			t.Errorf("%s: Check(%q) allowed", label, path)
		}
	}
}

func TestPathPolicyRefusesLinksOutOfRoot(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	data := filepath.Join(repo, "data")
	for _, d := range []string{repo, outside, data} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(outside, "secret.html"), "x")
	write(t, filepath.Join(data, "draft.json"), "{}")
	write(t, filepath.Join(repo, "real.html"), "x")

	links := map[string]string{
		"file link out":   filepath.Join(outside, "secret.html"),
		"folder link out": outside,
		"link to data":    data,
	}
	i := 0
	for label, target := range links {
		l := filepath.Join(repo, "link"+string(rune('a'+i)))
		i++
		if err := os.Symlink(target, l); err != nil {
			t.Skip("no symbolic links:", err)
		}
		p, err := NewPathPolicy([]string{repo}, data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Check(l); err == nil {
			t.Errorf("%s: link allowed", label)
		}
	}
	// A path through a folder link is refused too.
	p, _ := NewPathPolicy([]string{repo}, data)
	if _, err := p.Check(filepath.Join(repo, "linkb", "secret.html")); err == nil {
		t.Error("path through a folder link allowed")
	}

	// A link inside the root that stays inside is fine, and Check returns the
	// real path.
	in := filepath.Join(repo, "in")
	if err := os.Symlink(filepath.Join(repo, "real.html"), in); err != nil {
		t.Fatal(err)
	}
	got, err := p.Check(in)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(filepath.Join(repo, "real.html"))
	if got != want {
		t.Errorf("real path = %q, want %q", got, want)
	}
}

func TestPathPolicyDataFolderMayBeMissing(t *testing.T) {
	repo := t.TempDir()
	data := filepath.Join(repo, "demo", "data") // does not exist yet
	write(t, filepath.Join(repo, "a.html"), "x")
	p, err := NewPathPolicy([]string{repo, filepath.Join(repo, "missing-root")}, data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Check(filepath.Join(repo, "a.html")); err != nil {
		t.Error(err)
	}
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Check(data); err == nil {
		t.Error("data folder allowed after it was created")
	}
}
