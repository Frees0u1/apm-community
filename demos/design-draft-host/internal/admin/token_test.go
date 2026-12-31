package admin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenFileCreatedWith0600AndReused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data") // LoadOrCreateToken makes the folder
	tok, err := LoadOrCreateToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) < 32 {
		t.Fatalf("token %q is short", tok)
	}
	info, err := os.Stat(filepath.Join(dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode %v, want 0600", info.Mode().Perm())
	}
	again, err := LoadOrCreateToken(dir)
	if err != nil || again != tok {
		t.Fatalf("second start gave %q, %v; want the first token", again, err)
	}
	other, err := LoadOrCreateToken(t.TempDir())
	if err != nil || other == tok {
		t.Fatalf("another data folder gave the same token: %q, %v", other, err)
	}
}

func TestTokenFileRefusals(t *testing.T) {
	write := func(t *testing.T, mode os.FileMode, content string) string {
		dir := t.TempDir()
		p := filepath.Join(dir, "token")
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	if _, err := LoadOrCreateToken(write(t, 0o644, "secret\n")); err == nil {
		t.Error("a token file with mode 0644 was accepted")
	}
	if _, err := LoadOrCreateToken(write(t, 0o660, "secret\n")); err == nil {
		t.Error("a token file with mode 0660 was accepted")
	}
	if _, err := LoadOrCreateToken(write(t, 0o600, " \n")); err == nil {
		t.Error("an empty token file was accepted")
	}
	valid := strings.Repeat("ab12", 16)
	if tok, err := LoadOrCreateToken(write(t, 0o400, valid+"\n")); err != nil || tok != valid {
		t.Errorf("a read-only token file gave %q, %v", tok, err)
	}
	// A token that the server did not write: the page puts it in an HTML
	// attribute, so only the 64-character hex form is accepted.
	for name, content := range map[string]string{
		"short":     "secret\n",
		"one char":  "a\n",
		"quote":     strings.Repeat("a", 63) + "\"\n",
		"bracket":   strings.Repeat("a", 62) + "\"><script>",
		"uppercase": strings.ToUpper(valid) + "\n",
		"too long":  valid + "ab\n",
		"inner gap": valid[:30] + " " + valid[31:] + "\n",
	} {
		if _, err := LoadOrCreateToken(write(t, 0o600, content)); err == nil {
			t.Errorf("token file %q was accepted", name)
		}
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "token"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateToken(dir); err == nil {
		t.Error("a folder named token was accepted")
	}
	// A link is not a regular file for Lstat.
	dir = t.TempDir()
	target := filepath.Join(t.TempDir(), "real")
	os.WriteFile(target, []byte(strings.Repeat("ab12", 16)), 0o600)
	if err := os.Symlink(target, filepath.Join(dir, "token")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateToken(dir); err == nil {
		t.Error("a linked token file was accepted")
	}
}
