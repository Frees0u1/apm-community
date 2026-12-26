package store

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestCreateGetList(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Create("  Demo ")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Demo" || !ValidID(p.ID) {
		t.Fatalf("project = %+v", p)
	}
	got, err := s.Get(p.ID)
	if err != nil || got.Name != "Demo" {
		t.Fatalf("get = %+v, %v", got, err)
	}
	list, err := s.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
}

func TestCreateEmptyName(t *testing.T) {
	s, _ := New(t.TempDir())
	if _, err := s.Create("   "); err == nil {
		t.Fatal("want error")
	}
}

func TestBadIDs(t *testing.T) {
	s, _ := New(t.TempDir())
	for _, id := range []string{"", "..", "../x", "ABCDEF0123456789", "0123456789abcde", "0123456789abcdef0"} {
		if _, err := s.Get(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) = %v", id, err)
		}
		if _, err := s.SaveScript(id, "x"); !errors.Is(err, ErrNotFound) {
			t.Errorf("SaveScript(%q) = %v", id, err)
		}
	}
	if _, err := s.Get("0123456789abcdef"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id = %v", err)
	}
}

func TestSaveScriptAndRecording(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(dir)
	p, _ := s.Create("A")
	if _, err := s.SaveScript(p.ID, "Hello"); err != nil {
		t.Fatal(err)
	}
	rid, rdir, err := s.NewRecordingID(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "projects", p.ID, "recordings", rid); rdir != want {
		t.Fatalf("dir = %s, want %s", rdir, want)
	}
	if _, err := s.AddRecording(p.ID, Recording{ID: rid, Original: "original.webm"}); err != nil {
		t.Fatal(err)
	}
	// A new Store on the same folder sees the saved data.
	s2, _ := New(dir)
	got, err := s2.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Script != "Hello" || len(got.Recordings) != 1 || got.Recordings[0].ID != rid {
		t.Fatalf("project = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "projects", p.ID, "project.json")); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentScriptSaves(t *testing.T) {
	s, _ := New(t.TempDir())
	p, _ := s.Create("A")
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.SaveScript(p.ID, "x"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if _, err := s.Get(p.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRecordingDirRejectsBadIDs(t *testing.T) {
	s, _ := New(t.TempDir())
	if _, err := s.RecordingDir("0123456789abcdef", "../../etc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSaveLoadEDL(t *testing.T) {
	s, _ := New(t.TempDir())
	p, _ := s.Create("A")
	rid, dir, err := s.NewRecordingID(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	master := filepath.Join(dir, "master.wav")
	if err := os.WriteFile(master, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadEDL(p.ID, rid); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before save: %v", err)
	}
	if err := s.SaveEDL(p.ID, rid, []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEDL(p.ID, rid, []byte(`{"a":2}`)); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadEDL(p.ID, rid)
	if err != nil || string(got) != `{"a":2}` {
		t.Fatalf("got %q, %v", got, err)
	}
	if b, _ := os.ReadFile(master); string(b) != "audio" {
		t.Errorf("master changed: %q", b)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("want master.wav and edl.json only, got %v", entries)
	}
}

func TestEDLRejectsBadIDsAndMissingRecording(t *testing.T) {
	s, _ := New(t.TempDir())
	p, _ := s.Create("A")
	for _, rid := range []string{"../../etc", "zzzz", "0123456789abcdef"} {
		if err := s.SaveEDL(p.ID, rid, []byte("x")); !errors.Is(err, ErrNotFound) {
			t.Errorf("SaveEDL(%q) = %v", rid, err)
		}
		if _, err := s.LoadEDL(p.ID, rid); !errors.Is(err, ErrNotFound) {
			t.Errorf("LoadEDL(%q) = %v", rid, err)
		}
	}
}

// AC-1: a transcript is stored next to the EDL, a new one replaces it, and the
// master file and the original keep their bytes.
func TestTranscriptSaveLoadRemove(t *testing.T) {
	s, _ := New(t.TempDir())
	p, _ := s.Create("A")
	rid, dir, err := s.NewRecordingID(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	master := filepath.Join(dir, "master.wav")
	original := filepath.Join(dir, "original.webm")
	for _, f := range []string{master, original} {
		if err := os.WriteFile(f, []byte("audio"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.LoadTranscript(p.ID, rid); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before save: %v", err)
	}
	if err := s.SaveTranscript(p.ID, rid, []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveTranscript(p.ID, rid, []byte(`{"a":2}`)); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadTranscript(p.ID, rid)
	if err != nil || string(got) != `{"a":2}` {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, f := range []string{master, original} {
		if b, _ := os.ReadFile(f); string(b) != "audio" {
			t.Errorf("%s changed: %q", filepath.Base(f), b)
		}
	}
	if err := s.RemoveTranscript(p.ID, rid); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveTranscript(p.ID, rid); err != nil {
		t.Errorf("second remove: %v", err)
	}
	if _, err := s.LoadTranscript(p.ID, rid); !errors.Is(err, ErrNotFound) {
		t.Errorf("after remove: %v", err)
	}
}

func TestTranscriptRejectsBadIDs(t *testing.T) {
	s, _ := New(t.TempDir())
	p, _ := s.Create("A")
	for _, rid := range []string{"../../etc", "zzzz", "0123456789abcdef"} {
		if err := s.SaveTranscript(p.ID, rid, []byte("x")); !errors.Is(err, ErrNotFound) {
			t.Errorf("SaveTranscript(%q) = %v", rid, err)
		}
		if _, err := s.LoadTranscript(p.ID, rid); !errors.Is(err, ErrNotFound) {
			t.Errorf("LoadTranscript(%q) = %v", rid, err)
		}
	}
	if err := s.RemoveTranscript(p.ID, "../../etc"); !errors.Is(err, ErrNotFound) {
		t.Errorf("RemoveTranscript = %v", err)
	}
}
