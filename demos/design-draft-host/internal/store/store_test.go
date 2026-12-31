package store

import (
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

// newStore opens a store in a temporary folder. No test uses the data folder
// of the demo.
func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "data"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func page(body string) Source {
	return FromFiles([]File{{Name: "index.html", Data: []byte(body)}})
}

func TestDraftLifecycle(t *testing.T) {
	s := newStore(t)
	if _, err := s.CreateDraft("Bad Slug", "t", 0, 0); err == nil {
		t.Error("bad slug accepted")
	}
	for _, slug := range []string{"", "-a", "A", "a_b", "../x", "a/b", string(make([]byte, 65))} {
		if _, err := s.CreateDraft(slug, "t", 0, 0); err == nil {
			t.Errorf("slug %q accepted", slug)
		}
	}
	d, err := s.CreateDraft("home-page", "Home", 12, 7)
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != StatusActive || d.NextRevision != 1 || d.PR != 12 || d.Issue != 7 {
		t.Errorf("draft = %+v", d)
	}
	if _, err := s.CreateDraft("home-page", "again", 0, 0); err == nil {
		t.Error("duplicate slug accepted")
	}
	title, status := "New", StatusArchived
	d, err = s.UpdateDraft("home-page", DraftUpdate{Title: &title, Status: &status})
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "New" || d.Status != StatusArchived || d.PR != 12 {
		t.Errorf("updated = %+v", d)
	}
	bad := "weird"
	if _, err := s.UpdateDraft("home-page", DraftUpdate{Status: &bad}); err == nil {
		t.Error("bad status accepted")
	}
	if got := s.ListDrafts(); len(got) != 1 || got[0].Slug != "home-page" {
		t.Errorf("list = %+v", got)
	}
	if err := s.DeleteDraft("home-page"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetDraft("home-page"); err == nil {
		t.Error("deleted draft found")
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), "drafts", "home-page")); !os.IsNotExist(err) {
		t.Errorf("draft folder remains: %v", err)
	}
}

func TestAddRevisionWritesFiles(t *testing.T) {
	s := newStore(t)
	if _, err := s.CreateDraft("a", "A", 0, 0); err != nil {
		t.Fatal(err)
	}
	rev, err := s.AddRevision("a", FromFiles([]File{
		{Name: "site/index.html", Data: []byte("<html>")},
		{Name: "site/css/app.css", Data: []byte("b{}")},
	}), RevisionMeta{Note: "first", Commit: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	if rev.N != 1 || rev.Entry != "index.html" || rev.Files != 2 || rev.Bytes != 9 || rev.Note != "first" || rev.Commit != "abc123" {
		t.Errorf("revision = %+v", rev)
	}
	dir, err := s.RevisionDir("a", 1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "css", "app.css"))
	if err != nil || string(got) != "b{}" {
		t.Errorf("file = %q, %v", got, err)
	}
	// The staging folder is gone.
	entries, _ := os.ReadDir(filepath.Join(s.Dir(), "tmp"))
	if len(entries) != 0 {
		t.Errorf("tmp holds %d entries", len(entries))
	}
	// A refused upload leaves no revision and no staging folder.
	if _, err := s.AddRevision("a", FromFiles([]File{{Name: "../x.html", Data: []byte("x")}}), RevisionMeta{}); err == nil {
		t.Error("unsafe upload accepted")
	}
	d, _ := s.GetDraft("a")
	if len(d.Revisions) != 1 || d.NextRevision != 2 {
		t.Errorf("draft after refusal = %+v", d)
	}
	if _, err := s.AddRevision("missing", page("x"), RevisionMeta{}); err == nil {
		t.Error("upload to a missing draft accepted")
	}
	if _, err := s.RevisionDir("a", 9); err == nil {
		t.Error("missing revision found")
	}
}

func TestDeletedRevisionNumberIsNotReused(t *testing.T) {
	s := newStore(t)
	if _, err := s.CreateDraft("a", "A", 0, 0); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := s.AddRevision("a", page("v"), RevisionMeta{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteRevision("a", 3); err != nil {
		t.Fatal(err)
	}
	rev, err := s.AddRevision("a", page("v"), RevisionMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if rev.N != 4 {
		t.Errorf("new revision = %d, want 4", rev.N)
	}
	if err := s.DeleteRevision("a", 3); err == nil {
		t.Error("deleted revision deleted again")
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), "drafts", "a", "r3")); !os.IsNotExist(err) {
		t.Errorf("r3 remains: %v", err)
	}
	// The counter survives a reopen.
	s2, err := Open(s.Dir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	rev, err = s2.AddRevision("a", page("v"), RevisionMeta{})
	if err != nil || rev.N != 5 {
		t.Errorf("after reopen: %+v, %v", rev, err)
	}
}

func TestOrphanRevisionFolderIsNotReused(t *testing.T) {
	s := newStore(t)
	if _, err := s.CreateDraft("a", "A", 0, 0); err != nil {
		t.Fatal(err)
	}
	// A crash after the rename and before draft.json leaves r1 unlisted.
	if err := os.MkdirAll(filepath.Join(s.Dir(), "drafts", "a", "r1"), 0o755); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(s.Dir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s2.AddRevision("a", page("v"), RevisionMeta{})
	if err != nil || rev.N != 2 {
		t.Errorf("revision = %+v, %v", rev, err)
	}
}

func TestConcurrentUploadsGetDistinctNumbers(t *testing.T) {
	s := newStore(t)
	if _, err := s.CreateDraft("a", "A", 0, 0); err != nil {
		t.Fatal(err)
	}
	const n = 20
	var wg sync.WaitGroup
	nums := make(chan int, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rev, err := s.AddRevision("a", page("v"), RevisionMeta{})
			if err != nil {
				errs <- err
				return
			}
			nums <- rev.N
		}()
	}
	wg.Wait()
	close(nums)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for num := range nums {
		if seen[num] {
			t.Errorf("revision %d given twice", num)
		}
		seen[num] = true
	}
	if len(seen) != n {
		t.Errorf("got %d numbers, want %d", len(seen), n)
	}
	for i := 1; i <= n; i++ {
		if !seen[i] {
			t.Errorf("revision %d missing", i)
		}
		if _, err := s.RevisionDir("a", i); err != nil {
			t.Error(err)
		}
	}
}

func TestReopenReadsSameDrafts(t *testing.T) {
	s := newStore(t)
	for _, slug := range []string{"b", "a"} {
		if _, err := s.CreateDraft(slug, "T "+slug, 3, 4); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddRevision(slug, page("v"), RevisionMeta{Note: "n", Commit: "c"}); err != nil {
			t.Fatal(err)
		}
	}
	before := s.ListDrafts()

	// Leftover staging data from a crash.
	leftover := filepath.Join(s.Dir(), "tmp", "rev-crash")
	if err := os.MkdirAll(leftover, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leftover, "index.html"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(s.Dir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	after := s2.ListDrafts()
	if !reflect.DeepEqual(before, after) {
		t.Errorf("drafts differ after reopen:\nbefore %+v\nafter  %+v", before, after)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Errorf("tmp was not emptied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), "tmp")); err != nil {
		t.Errorf("tmp folder missing: %v", err)
	}
}

// A crash or a failed removal can leave a slug folder with no draft.json. The
// store must still open, and it reports the folder.
func TestOpenSkipsFolderWithoutDraftFile(t *testing.T) {
	s := newStore(t)
	if _, err := s.CreateDraft("good", "G", 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s.Dir(), "drafts", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s.Dir(), "drafts", "half", "r1"), 0o755); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(s.Dir(), Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := s2.ListDrafts(); len(got) != 1 || got[0].Slug != "good" {
		t.Errorf("drafts = %+v", got)
	}
	if got := s2.Skipped(); !reflect.DeepEqual(got, []string{"empty", "half"}) {
		t.Errorf("skipped = %v", got)
	}
	// The slug of a skipped folder can be used again when the folder is empty.
	if _, err := s2.CreateDraft("empty", "E", 0, 0); err != nil {
		t.Errorf("CreateDraft on an empty leftover folder: %v", err)
	}
}

// CreateDraft and DeleteDraft move whole folders, so no step leaves a slug
// folder without draft.json, and no staging folder remains.
func TestCreateAndDeleteDraftLeaveNoJunk(t *testing.T) {
	s := newStore(t)
	if _, err := s.CreateDraft("a", "A", 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), "drafts", "a", draftFile)); err != nil {
		t.Errorf("draft.json missing right after create: %v", err)
	}
	if _, err := s.AddRevision("a", page("v"), RevisionMeta{}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDraft("a"); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"tmp", "drafts"} {
		entries, err := os.ReadDir(filepath.Join(s.Dir(), dir))
		if err != nil || len(entries) != 0 {
			t.Errorf("%s holds %d entries after create and delete (%v)", dir, len(entries), err)
		}
	}
	if err := s.DeleteDraft("a"); err == nil {
		t.Error("deleted draft deleted again")
	}
	if _, err := Open(s.Dir(), Options{}); err != nil {
		t.Errorf("reopen: %v", err)
	}
}

func TestOpenRefusesMismatchedDraftFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDraft("a", "A", 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "drafts", "a"), filepath.Join(dir, "drafts", "b")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, Options{}); err == nil {
		t.Error("slug mismatch accepted")
	}
}

func TestReturnedDraftsAreCopies(t *testing.T) {
	s := newStore(t)
	if _, err := s.CreateDraft("a", "A", 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRevision("a", page("v"), RevisionMeta{Note: "keep"}); err != nil {
		t.Fatal(err)
	}
	d, _ := s.GetDraft("a")
	d.Revisions[0].Note = "changed"
	d2, _ := s.GetDraft("a")
	if d2.Revisions[0].Note != "keep" {
		t.Error("caller changed the stored draft")
	}
}

func TestOptionsReachUpload(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data"), Options{MaxFileBytes: 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDraft("a", "A", 0, 0); err != nil {
		t.Fatal(err)
	}
	_, err = s.AddRevision("a", page("12345"), RevisionMeta{})
	wantErr(t, "limit", err, ErrFileTooLarge)
}

// AC-11: no test uses the data folder of the demo.
func TestNoTestUsesDemoDataFolder(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "..", "data")); !os.IsNotExist(err) {
		t.Errorf("demo data folder exists or cannot be checked: %v", err)
	}
}
