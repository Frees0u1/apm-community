package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newRenderProject(t *testing.T) (*Store, string) {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Create("A")
	if err != nil {
		t.Fatal(err)
	}
	return s, p.ID
}

func TestSaveLoadRender(t *testing.T) {
	s, pid := newRenderProject(t)
	tmp, err := s.NewRenderTemp(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, RenderWAV), []byte("wav"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := Render{ID: "0123456789abcdef", Recording: "fedcba9876543210", CrossfadeMS: 20, TargetLUFS: -16,
		SourceSeconds: 10, OutputSeconds: 7.5, Created: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	if err := s.SaveRender(pid, want, tmp); err != nil {
		t.Fatal(err)
	}
	got, dir, err := s.LoadRender(pid, want.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if b, err := os.ReadFile(filepath.Join(dir, RenderWAV)); err != nil || string(b) != "wav" {
		t.Errorf("wav = %q, %v", b, err)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temporary folder is still there: %v", err)
	}
}

func TestSaveRenderKeepsStoredRender(t *testing.T) {
	s, pid := newRenderProject(t)
	save := func(body string) {
		t.Helper()
		tmp, err := s.NewRenderTemp(pid)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, RenderWAV), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveRender(pid, Render{ID: "0123456789abcdef"}, tmp); err != nil {
			t.Fatal(err)
		}
	}
	save("first")
	save("second")
	_, dir, err := s.LoadRender(pid, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, RenderWAV)); string(b) != "first" {
		t.Errorf("wav = %q, want the first render to stay", b)
	}
	entries, _ := os.ReadDir(filepath.Dir(dir))
	if len(entries) != 1 {
		t.Errorf("renders folder holds %d entries, want 1", len(entries))
	}
}

func TestRenderIDsAndMissing(t *testing.T) {
	s, pid := newRenderProject(t)
	for _, id := range []string{"", "..", "../x", "0123456789ABCDEF", "short", ".tmp-123", "0123456789abcdef0"} {
		if _, err := s.RenderDir(pid, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("RenderDir(%q) err = %v, want ErrNotFound", id, err)
		}
		if _, _, err := s.LoadRender(pid, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("LoadRender(%q) err = %v, want ErrNotFound", id, err)
		}
	}
	if _, err := s.RenderDir("../etc", "0123456789abcdef"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bad project id err = %v", err)
	}
	if _, _, err := s.LoadRender(pid, "0123456789abcdef"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing render err = %v", err)
	}
	if _, err := s.NewRenderTemp("0123456789abcdef"); !errors.Is(err, ErrNotFound) {
		t.Errorf("NewRenderTemp for a missing project err = %v", err)
	}
	if err := s.SaveRender(pid, Render{ID: "bad"}, t.TempDir()); !errors.Is(err, ErrNotFound) {
		t.Errorf("SaveRender with a bad ID err = %v", err)
	}
}

// A render folder without render.json (a crash after the rename cannot make
// one, but a person can) is not a stored render.
func TestLoadRenderWithoutMeta(t *testing.T) {
	s, pid := newRenderProject(t)
	dir, _ := s.RenderDir(pid, "0123456789abcdef")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LoadRender(pid, "0123456789abcdef"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}
