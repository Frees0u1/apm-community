package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func newProject(t *testing.T) (*Store, string) {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Create("demo")
	if err != nil {
		t.Fatal(err)
	}
	if p.Glossary == nil || len(p.Glossary) != 0 {
		t.Fatalf("a new project has glossary %#v", p.Glossary)
	}
	return s, p.ID
}

func gp(ps ...string) []GlossaryPair {
	out := []GlossaryPair{}
	for i := 0; i+1 < len(ps); i += 2 {
		out = append(out, GlossaryPair{ps[i], ps[i+1]})
	}
	return out
}

// AC-1: the rules of AddGlossary.
func TestAddGlossary(t *testing.T) {
	s, id := newProject(t)
	steps := []struct {
		name     string
		old, new string
		want     []GlossaryPair
	}{
		{"first pair", "哈尔", "冰城", gp("哈尔", "冰城")},
		{"exact duplicate is skipped", "哈尔", "冰城", gp("哈尔", "冰城")},
		{"trimmed duplicate is skipped", " 哈尔 ", " 冰城\n", gp("哈尔", "冰城")},
		{"second pair is appended", "a", "b", gp("哈尔", "冰城", "a", "b")},
		{"same old text replaces in place", "哈尔", "北方", gp("哈尔", "北方", "a", "b")},
		{"empty old is not stored", "  ", "x", gp("哈尔", "北方", "a", "b")},
		{"empty new is not stored", "x", "", gp("哈尔", "北方", "a", "b")},
		{"old equal to new is not stored", "q", " q ", gp("哈尔", "北方", "a", "b")},
	}
	for _, st := range steps {
		p, err := s.AddGlossary(id, st.old, st.new)
		if err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if !reflect.DeepEqual(p.Glossary, st.want) {
			t.Fatalf("%s: returned %v, want %v", st.name, p.Glossary, st.want)
		}
		got, err := s.Get(id)
		if err != nil || !reflect.DeepEqual(got.Glossary, st.want) {
			t.Fatalf("%s: stored %v (%v), want %v", st.name, got.Glossary, err, st.want)
		}
	}
	if _, err := s.AddGlossary("0000000000000000", "a", "b"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown project: %v", err)
	}
	if _, err := s.AddGlossary("bad", "a", "b"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bad id: %v", err)
	}
}

func TestRemoveGlossary(t *testing.T) {
	s, id := newProject(t)
	for _, g := range [][2]string{{"a", "b"}, {"c", "d"}, {"e", "f"}} {
		if _, err := s.AddGlossary(id, g[0], g[1]); err != nil {
			t.Fatal(err)
		}
	}
	// The pair must match on both texts.
	p, err := s.RemoveGlossary(id, "c", "x")
	if err != nil || !reflect.DeepEqual(p.Glossary, gp("a", "b", "c", "d", "e", "f")) {
		t.Fatalf("a half match removed something: %v, %v", p.Glossary, err)
	}
	p, err = s.RemoveGlossary(id, "c", "d")
	if err != nil || !reflect.DeepEqual(p.Glossary, gp("a", "b", "e", "f")) {
		t.Fatalf("remove = %v, %v", p.Glossary, err)
	}
	// Removal is idempotent.
	p, err = s.RemoveGlossary(id, "c", "d")
	if err != nil || !reflect.DeepEqual(p.Glossary, gp("a", "b", "e", "f")) {
		t.Fatalf("second remove = %v, %v", p.Glossary, err)
	}
	for _, g := range [][2]string{{"a", "b"}, {"e", "f"}} {
		p, err = s.RemoveGlossary(id, g[0], g[1])
		if err != nil {
			t.Fatal(err)
		}
	}
	if p.Glossary == nil || len(p.Glossary) != 0 {
		t.Errorf("empty glossary = %#v", p.Glossary)
	}
	if _, err := s.RemoveGlossary("0000000000000000", "a", "b"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown project: %v", err)
	}
}

// AC-2: an old project file has no "glossary" key and loads with an empty,
// non-nil list.
func TestOldProjectFileLoadsEmptyGlossary(t *testing.T) {
	s, id := newProject(t)
	old := `{"id":"` + id + `","name":"old","script":"","created":"2026-01-01T00:00:00Z","recordings":[]}`
	if err := os.WriteFile(filepath.Join(s.projectDir(id), "project.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if p.Glossary == nil || len(p.Glossary) != 0 {
		t.Fatalf("glossary = %#v", p.Glossary)
	}
	// The first add works on such a file.
	if p, err = s.AddGlossary(id, "a", "b"); err != nil || !reflect.DeepEqual(p.Glossary, gp("a", "b")) {
		t.Fatalf("add = %v, %v", p.Glossary, err)
	}
	b, _ := os.ReadFile(filepath.Join(s.projectDir(id), "project.json"))
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["glossary"]; !ok {
		t.Errorf("project.json has no glossary key: %s", b)
	}
}

// Parallel adds and removes keep every pair: each change holds the lock for its
// whole read-modify-write.
func TestGlossaryConcurrent(t *testing.T) {
	s, id := newProject(t)
	var wg sync.WaitGroup
	const n = 20
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.AddGlossary(id, fmt.Sprintf("old%d", i), "new"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	p, err := s.Get(id)
	if err != nil || len(p.Glossary) != n {
		t.Fatalf("glossary has %d pairs (%v), want %d", len(p.Glossary), err, n)
	}
	for i := 0; i < n; i += 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.RemoveGlossary(id, fmt.Sprintf("old%d", i), "new"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if p, _ = s.Get(id); len(p.Glossary) != n/2 {
		t.Fatalf("glossary has %d pairs after the removals, want %d", len(p.Glossary), n/2)
	}
}
