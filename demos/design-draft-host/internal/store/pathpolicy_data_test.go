package store

import (
	"os"
	"path/filepath"
	"testing"
)

// A path with another letter case names the data folder on a case-insensitive
// file system (the macOS default). The path comparison misses it, so the
// policy compares file identity.
func TestPathPolicyRefusesCaseVariantOfDataFolder(t *testing.T) {
	repo := t.TempDir()
	data := filepath.Join(repo, "demos", "ddh", "data")
	write(t, filepath.Join(data, "drafts", "x", "r1", "index.html"), "x")
	upper := filepath.Join(repo, "demos", "ddh", "DATA")
	if _, err := os.Stat(upper); err != nil {
		t.Skip("file system is case-sensitive")
	}
	p, err := NewPathPolicy([]string{repo}, data)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{upper, filepath.Join(upper, "drafts", "x", "r1"), filepath.Join(upper, "drafts", "x", "r1", "index.html")} {
		if _, err := p.Check(path); err == nil {
			t.Errorf("Check(%q) allowed a case variant of the data folder", path)
		}
	}
	// A folder that holds the data folder, named with another case.
	if _, err := p.Check(filepath.Join(repo, "DEMOS", "ddh")); err == nil {
		t.Error("a case variant of a folder that holds the data folder was allowed")
	}
}

// A source folder that holds the data folder would copy the stored drafts.
func TestPathPolicyRefusesFolderThatHoldsData(t *testing.T) {
	repo := t.TempDir()
	site := filepath.Join(repo, "site")
	data := filepath.Join(site, "data")
	write(t, filepath.Join(site, "index.html"), "x")
	write(t, filepath.Join(data, "drafts", "x", "draft.json"), "{}")
	write(t, filepath.Join(repo, "other", "index.html"), "x")
	p, err := NewPathPolicy([]string{repo}, data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Check(site); err == nil {
		t.Error("a folder that holds the data folder was allowed")
	}
	if _, err := p.Check(filepath.Join(site, "index.html")); err != nil {
		t.Errorf("a file next to the data folder: %v", err)
	}
	if _, err := p.Check(filepath.Join(repo, "other")); err != nil {
		t.Errorf("an unrelated folder: %v", err)
	}
	// The data folder does not exist yet.
	p, err = NewPathPolicy([]string{repo}, filepath.Join(repo, "later", "data"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Check(filepath.Join(repo, "later")); err == nil {
		t.Error("a folder that will hold the data folder was allowed")
	}
}

func TestOpenRegular(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	write(t, file, "hello")
	want, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	f, size, err := openRegular(file, want)
	if err != nil || size != 5 {
		t.Fatalf("regular file: size %d, err %v", size, err)
	}
	f.Close()

	// The file is replaced by a link after the folder walk.
	secret := filepath.Join(t.TempDir(), "secret.txt")
	write(t, secret, "token")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, file); err != nil {
		t.Skip("no symbolic links:", err)
	}
	if _, _, err := openRegular(file, want); err == nil {
		t.Error("a link was opened")
	}

	// The file is replaced by another regular file after the folder walk.
	// Create it first, so it gets a different inode number.
	other := filepath.Join(dir, "b.txt")
	write(t, other, "other")
	if err := os.Rename(other, file); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openRegular(file, want); err == nil {
		t.Error("a replaced file was opened")
	}
}
