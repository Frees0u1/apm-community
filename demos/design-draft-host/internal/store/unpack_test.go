package store

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ent describes one archive entry in a test.
type ent struct {
	name string
	data string
	link string // symbolic link target
	dir  bool
}

func buildZip(t *testing.T, ents ...ent) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range ents {
		h := &zip.FileHeader{Name: e.name, Method: zip.Store}
		switch {
		case e.dir:
			h.Name = strings.TrimSuffix(e.name, "/") + "/"
			h.SetMode(0o755 | os.ModeDir)
		case e.link != "":
			h.SetMode(0o777 | os.ModeSymlink)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		content := e.data
		if e.link != "" {
			content = e.link
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTarGz(t *testing.T, ents ...ent) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range ents {
		h := &tar.Header{Name: e.name, Mode: 0o644, Typeflag: tar.TypeReg, Size: int64(len(e.data))}
		switch {
		case e.dir:
			h.Typeflag, h.Size, h.Mode = tar.TypeDir, 0, 0o755
		case e.link != "":
			h.Typeflag, h.Size, h.Linkname = tar.TypeSymlink, 0, e.link
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := tw.Write([]byte(e.data)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// sources builds the same entries as a zip and as a tar.gz.
func sources(t *testing.T, ents ...ent) map[string]Source {
	t.Helper()
	z := buildZip(t, ents...)
	return map[string]Source{
		"zip":   FromZip(bytes.NewReader(z), int64(len(z))),
		"targz": FromTarGz(bytes.NewReader(buildTarGz(t, ents...))),
	}
}

func names(u *Unpacked) []string {
	var out []string
	for _, f := range u.Files {
		out = append(out, f.Name)
	}
	return out
}

func wantErr(t *testing.T, label string, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Errorf("%s: error = %v, want %v", label, err, target)
	}
}

func TestRefuseUnsafePaths(t *testing.T) {
	bad := []string{"../evil.html", "/abs.html", "a/../../b.html", "a/b/../../../c.html", "a\\b.html", "C:/x.html"}
	for _, name := range bad {
		for kind, src := range sources(t, ent{name: "ok.html", data: "x"}, ent{name: name, data: "x"}) {
			_, err := src.Load(Options{})
			wantErr(t, kind+" "+name, err, ErrUnsafePath)
		}
	}
	// Archive writers refuse control characters, so test them in memory.
	for _, name := range append(bad, "a\x00b.html", "a\nb.html", "a\x7fb.html", "", ".", "a//b.html") {
		_, err := FromFiles([]File{{Name: name, Data: []byte("x")}}).Load(Options{})
		wantErr(t, "files "+name, err, ErrUnsafePath)
	}
}

func TestRefuseLinks(t *testing.T) {
	for kind, src := range sources(t, ent{name: "index.html", data: "x"}, ent{name: "link.html", link: "/etc/passwd"}) {
		_, err := src.Load(Options{})
		wantErr(t, kind, err, ErrLink)
	}
	// A link inside a hidden folder is still refused.
	for kind, src := range sources(t, ent{name: "index.html", data: "x"}, ent{name: "__MACOSX/l.html", link: "x"}) {
		_, err := src.Load(Options{})
		wantErr(t, kind+" hidden", err, ErrLink)
	}

	dir := t.TempDir()
	write(t, filepath.Join(dir, "index.html"), "x")
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link.html")); err != nil {
		t.Skip("no symbolic links:", err)
	}
	_, err := FromDir(dir).Load(Options{})
	wantErr(t, "dir", err, ErrLink)

	// A source folder that is itself a link.
	real := t.TempDir()
	write(t, filepath.Join(real, "index.html"), "x")
	l := filepath.Join(t.TempDir(), "l")
	if err := os.Symlink(real, l); err != nil {
		t.Fatal(err)
	}
	_, err = FromDir(l).Load(Options{})
	wantErr(t, "dir root link", err, ErrLink)

	// A link to a folder inside the source folder.
	dir2 := t.TempDir()
	write(t, filepath.Join(dir2, "index.html"), "x")
	if err := os.Symlink(real, filepath.Join(dir2, "sub")); err != nil {
		t.Fatal(err)
	}
	_, err = FromDir(dir2).Load(Options{})
	wantErr(t, "dir folder link", err, ErrLink)
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRefuseSpecialTarEntries(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "pipe.html", Typeflag: tar.TypeFifo}); err != nil {
		t.Fatal(err)
	}
	tw.Close()
	gz.Close()
	_, err := FromTarGz(&buf).Load(Options{})
	wantErr(t, "fifo", err, ErrSpecialFile)

	buf.Reset()
	gz = gzip.NewWriter(&buf)
	tw = tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "hard.html", Typeflag: tar.TypeLink, Linkname: "index.html"}); err != nil {
		t.Fatal(err)
	}
	tw.Close()
	gz.Close()
	_, err = FromTarGz(&buf).Load(Options{})
	wantErr(t, "hard link", err, ErrLink)
}

func TestRefuseDuplicatesAndTypes(t *testing.T) {
	for kind, src := range sources(t, ent{name: "index.html", data: "a"}, ent{name: "Index.HTML", data: "b"}) {
		_, err := src.Load(Options{})
		wantErr(t, kind+" case duplicate", err, ErrDuplicate)
	}
	for kind, src := range sources(t, ent{name: "a/x.css", data: "a"}, ent{name: "./a/x.css", data: "b"}) {
		_, err := src.Load(Options{})
		wantErr(t, kind+" same path", err, ErrDuplicate)
	}
	_, err := FromFiles([]File{{Name: "a.html", Data: []byte("1")}, {Name: "a.html", Data: []byte("2")}}).Load(Options{})
	wantErr(t, "files duplicate", err, ErrDuplicate)
	for kind, src := range sources(t, ent{name: "a", data: "x"}, ent{name: "a/b.html", data: "x"}) {
		_, err := src.Load(Options{})
		// "a" has no extension, so the type check fires first.
		wantErr(t, kind+" file and folder", err, ErrFileType)
	}
	for kind, src := range sources(t, ent{name: "index.html", data: "x"}, ent{name: "run.sh", data: "x"}) {
		_, err := src.Load(Options{})
		wantErr(t, kind+" sh", err, ErrFileType)
	}
	for _, name := range []string{"x.exe", "x.php", "noext", "x.html.bak"} {
		_, err := FromFile(name, strings.NewReader("x")).Load(Options{})
		wantErr(t, name, err, ErrFileType)
	}
}

func TestRefuseFileFolderConflict(t *testing.T) {
	_, err := FromFiles([]File{{Name: "a.html", Data: []byte("1")}, {Name: "A.HTML/b.html", Data: []byte("2")}}).Load(Options{})
	// "a.html" is a file and "A.HTML" would be a folder.
	wantErr(t, "conflict", err, ErrDuplicate)
}

func TestRefuseOverLimits(t *testing.T) {
	small := Options{MaxFiles: 3, MaxFileBytes: 100, MaxRevisionBytes: 150}
	ok := strings.Repeat("a", 10)

	var many []ent
	for _, n := range []string{"1", "2", "3", "4"} {
		many = append(many, ent{name: n + ".txt", data: ok})
	}
	for kind, src := range sources(t, many...) {
		_, err := src.Load(small)
		wantErr(t, kind+" count", err, ErrTooManyFiles)
	}

	big := strings.Repeat("a", 101)
	for kind, src := range sources(t, ent{name: "big.txt", data: big}) {
		_, err := src.Load(small)
		wantErr(t, kind+" file size", err, ErrFileTooLarge)
	}

	three := strings.Repeat("a", 60)
	for kind, src := range sources(t, ent{name: "1.txt", data: three}, ent{name: "2.txt", data: three}, ent{name: "3.txt", data: three}) {
		_, err := src.Load(small)
		wantErr(t, kind+" revision size", err, ErrRevisionTooBig)
	}

	_, err := FromFile("big.txt", strings.NewReader(big)).Load(small)
	wantErr(t, "single file size", err, ErrFileTooLarge)
	_, err = FromFiles([]File{{Name: "1.txt", Data: []byte(three)}, {Name: "2.txt", Data: []byte(three)}, {Name: "3.txt", Data: []byte(three)}}).Load(small)
	wantErr(t, "files revision size", err, ErrRevisionTooBig)

	dir := t.TempDir()
	for _, n := range []string{"1", "2", "3", "4"} {
		write(t, filepath.Join(dir, n+".txt"), ok)
	}
	_, err = FromDir(dir).Load(small)
	wantErr(t, "dir count", err, ErrTooManyFiles)
	dir = t.TempDir()
	write(t, filepath.Join(dir, "big.txt"), big)
	_, err = FromDir(dir).Load(small)
	wantErr(t, "dir file size", err, ErrFileTooLarge)
}

func TestHiddenSkippedBeforeCounting(t *testing.T) {
	// Hidden entries do not count against the file limit or the type check.
	src := FromFiles([]File{
		{Name: ".DS_Store", Data: []byte("x")},
		{Name: "__MACOSX/._a.html", Data: []byte("x")},
		{Name: "a/.git/config", Data: []byte("x")},
		{Name: "a.html", Data: []byte("x")},
	})
	u, err := src.Load(Options{MaxFiles: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(u); len(got) != 1 || got[0] != "a.html" {
		t.Errorf("files = %v", got)
	}
}

func TestStreamLimit(t *testing.T) {
	// Hidden entries are never stored, but the store still decompresses them.
	// The stream limit stops a bomb that hides in them.
	data := strings.Repeat("a", 4000)
	z := buildTarGz(t, ent{name: ".hidden/big", data: data}, ent{name: "index.html", data: "x"})
	_, err := FromTarGz(bytes.NewReader(z)).Load(Options{MaxStreamBytes: 1000})
	wantErr(t, "stream", err, ErrRevisionTooBig)
}

func TestRefuseSizeMismatch(t *testing.T) {
	// Zip: change the uncompressed size in the central directory.
	z := buildZip(t, ent{name: "index.html", data: "0123456789"})
	for _, size := range []uint32{5, 50} {
		patched := append([]byte(nil), z...)
		i := bytes.Index(patched, []byte{'P', 'K', 1, 2})
		if i < 0 {
			t.Fatal("no central directory")
		}
		binary.LittleEndian.PutUint32(patched[i+24:], size)
		_, err := FromZip(bytes.NewReader(patched), int64(len(patched))).Load(Options{})
		wantErr(t, "zip size", err, ErrSizeMismatch)
	}

	// Zip: the header says 5 bytes and the data is over the file limit.
	z = buildZip(t, ent{name: "big.txt", data: strings.Repeat("a", 200)})
	i := bytes.Index(z, []byte{'P', 'K', 1, 2})
	binary.LittleEndian.PutUint32(z[i+24:], 5)
	_, err := FromZip(bytes.NewReader(z), int64(len(z))).Load(Options{MaxFileBytes: 100})
	if err == nil {
		t.Error("zip lying header over the limit: no error")
	}

	// Tar: the header says 100 bytes and the archive ends after 5.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "index.html", Mode: 0o644, Typeflag: tar.TypeReg, Size: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("short")); err != nil {
		t.Fatal(err)
	}
	tw.Flush()
	gz.Close() // no tar.Close: the stream ends inside the entry
	_, err = FromTarGz(&buf).Load(Options{})
	wantErr(t, "tar short", err, ErrSizeMismatch)

	// Tar: the header says a size over the file limit.
	z2 := buildTarGz(t, ent{name: "big.txt", data: strings.Repeat("a", 200)})
	_, err = FromTarGz(bytes.NewReader(z2)).Load(Options{MaxFileBytes: 100})
	wantErr(t, "tar header over limit", err, ErrFileTooLarge)
}

func TestRefusePrivateKey(t *testing.T) {
	key := "x\n-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n"
	_, err := FromFile("notes.txt", strings.NewReader(key)).Load(Options{})
	wantErr(t, "private key", err, ErrPrivateKey)
	_, err = FromFile("notes.txt", strings.NewReader("-----BEGIN PUBLIC KEY-----")).Load(Options{})
	if err != nil {
		t.Errorf("public key header: %v", err)
	}
}

func TestSkipHiddenAndRemoveTopFolder(t *testing.T) {
	for kind, src := range sources(t,
		ent{name: "site/", dir: true},
		ent{name: "site/index.html", data: "<html>"},
		ent{name: "site/css/app.css", data: "b{}"},
		ent{name: "site/.DS_Store", data: "junk"},
		ent{name: "site/.git/config", data: "junk"},
		ent{name: "__MACOSX/site/._index.html", data: "junk"},
	) {
		u, err := src.Load(Options{})
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		got := strings.Join(names(u), ",")
		if got != "css/app.css,index.html" {
			t.Errorf("%s: files = %s", kind, got)
		}
		if u.Entry != "index.html" {
			t.Errorf("%s: entry = %q", kind, u.Entry)
		}
	}

	// Two top folders: nothing is removed.
	u, err := FromFiles([]File{{Name: "a/x.html", Data: []byte("1")}, {Name: "b/y.html", Data: []byte("1")}}).Load(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(u), ","); got != "a/x.html,b/y.html" {
		t.Errorf("two folders: %s", got)
	}
	// A file at the root and a folder: nothing is removed.
	u, err = FromFiles([]File{{Name: "index.html", Data: []byte("1")}, {Name: "b/y.css", Data: []byte("1")}}).Load(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(u), ","); got != "b/y.css,index.html" {
		t.Errorf("root file: %s", got)
	}

	// A folder source skips hidden entries and removes one top folder.
	dir := t.TempDir()
	write(t, filepath.Join(dir, "site", "index.html"), "x")
	write(t, filepath.Join(dir, "site", ".secret", "k.txt"), "x")
	write(t, filepath.Join(dir, ".DS_Store"), "x")
	u, err = FromDir(dir).Load(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(names(u), ","); got != "index.html" {
		t.Errorf("dir: %s", got)
	}
}

func TestChooseEntry(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  string
	}{
		{"index first", []string{"a.html", "index.html", "x/index.html"}, "index.html"},
		{"nearest root", []string{"x/y/deep.html", "x/b.html", "c.css"}, "x/b.html"},
		{"tie by name", []string{"b/z.html", "a/z.html"}, "a/z.html"},
		{"root html wins over deep", []string{"x/index.html", "home.html"}, "home.html"},
		{"htm counts", []string{"main.htm", "s.css"}, "main.htm"},
		{"image only", []string{"shot.png"}, ""},
	}
	for _, c := range cases {
		var files []File
		for _, n := range c.files {
			files = append(files, File{Name: n, Data: []byte("x")})
		}
		u, err := FromFiles(files).Load(Options{})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if u.Entry != c.want {
			t.Errorf("%s: entry = %q, want %q", c.name, u.Entry, c.want)
		}
	}
}

func TestEmptySource(t *testing.T) {
	_, err := FromFiles(nil).Load(Options{})
	wantErr(t, "empty", err, ErrEmptyRevision)
	for kind, src := range sources(t, ent{name: ".DS_Store", data: "x"}) {
		_, err := src.Load(Options{})
		wantErr(t, kind+" only hidden", err, ErrEmptyRevision)
	}
}

func TestInvalidArchive(t *testing.T) {
	_, err := FromZip(bytes.NewReader([]byte("not a zip")), 9).Load(Options{})
	wantErr(t, "zip", err, ErrInvalidArchive)
	_, err = FromTarGz(strings.NewReader("not gzip")).Load(Options{})
	wantErr(t, "gzip", err, ErrInvalidArchive)
}
