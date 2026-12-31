package store

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Default limits for one revision. Options overrides them.
const (
	MaxFiles         = 2000
	MaxFileBytes     = 20 << 20
	MaxRevisionBytes = 50 << 20
	// MaxStreamBytes caps the decompressed bytes of a tar.gz, also the bytes
	// of entries that the store skips.
	MaxStreamBytes = 100 << 20
)

// Options sets the unpack limits. A zero field means the default.
type Options struct {
	MaxFiles         int
	MaxFileBytes     int64
	MaxRevisionBytes int64
	MaxStreamBytes   int64
}

func (o Options) withDefaults() Options {
	if o.MaxFiles <= 0 {
		o.MaxFiles = MaxFiles
	}
	if o.MaxFileBytes <= 0 {
		o.MaxFileBytes = MaxFileBytes
	}
	if o.MaxRevisionBytes <= 0 {
		o.MaxRevisionBytes = MaxRevisionBytes
	}
	if o.MaxStreamBytes <= 0 {
		o.MaxStreamBytes = MaxStreamBytes
	}
	return o
}

// Errors that the unpack checks return. Each error wraps one of these.
var (
	ErrUnsafePath     = errors.New("unsafe path")
	ErrLink           = errors.New("symbolic link or hard link")
	ErrSpecialFile    = errors.New("special file")
	ErrDuplicate      = errors.New("duplicate path")
	ErrFileType       = errors.New("file type not allowed")
	ErrTooManyFiles   = errors.New("too many files")
	ErrFileTooLarge   = errors.New("file too large")
	ErrRevisionTooBig = errors.New("revision too large")
	ErrSizeMismatch   = errors.New("file size differs from its header")
	ErrPrivateKey     = errors.New("private key in file")
	ErrEmptyRevision  = errors.New("no files in source")
	ErrInvalidArchive = errors.New("invalid archive")
	ErrPathNotAllowed = errors.New("path not allowed")
)

// maxEntriesFactor bounds all entries of a source, also the skipped ones, to
// this multiple of MaxFiles.
const maxEntriesFactor = 10

var privateKeyPattern = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)

var allowedExtensions = setOf(
	"html", "htm", "css", "js", "mjs", "json", "txt", "md", "svg",
	"png", "jpg", "jpeg", "gif", "webp", "avif", "ico",
	"woff", "woff2", "ttf", "otf",
	"mp3", "wav", "ogg", "m4a", "mp4", "webm", "wasm",
)

var textExtensions = setOf("html", "htm", "css", "js", "mjs", "json", "txt", "md", "svg")

// IsTextFile reports whether name has a text extension that a tool may read
// as UTF-8 text.
func IsTextFile(name string) bool { return textExtensions[extOf(name)] }

func setOf(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, s := range items {
		m[s] = true
	}
	return m
}

// File is one file of a revision after the checks. Name uses forward slashes
// and is relative to the revision root.
type File struct {
	Name string
	Data []byte
}

// Unpacked is the checked content of one source.
type Unpacked struct {
	Files []File
	Entry string
	Bytes int64
}

// collector gathers the entries of one source and applies the checks that
// need a running count.
type collector struct {
	opts  Options
	seen  int
	files []File
	bytes int64
	names map[string]string
}

func newCollector(opts Options) *collector {
	return &collector{opts: opts.withDefaults(), names: map[string]string{}}
}

// noteEntry counts every entry of the source, also those the store skips.
func (c *collector) noteEntry() error {
	c.seen++
	if c.seen > c.opts.MaxFiles*maxEntriesFactor {
		return fmt.Errorf("%w: more than %d entries", ErrTooManyFiles, c.opts.MaxFiles*maxEntriesFactor)
	}
	return nil
}

// splitName checks a raw entry name and returns its segments.
func splitName(raw string) ([]string, error) {
	for _, r := range raw {
		if r == 0 || r < 0x20 || r == 0x7f {
			return nil, fmt.Errorf("%w: control character in %q", ErrUnsafePath, raw)
		}
		if r == '\\' {
			return nil, fmt.Errorf("%w: backslash in %q", ErrUnsafePath, raw)
		}
	}
	name := raw
	for strings.HasPrefix(name, "./") {
		name = name[2:]
	}
	name = strings.TrimSuffix(name, "/")
	if name == "" {
		return nil, fmt.Errorf("%w: empty name", ErrUnsafePath)
	}
	if strings.HasPrefix(name, "/") {
		return nil, fmt.Errorf("%w: absolute path %q", ErrUnsafePath, raw)
	}
	segs := strings.Split(name, "/")
	for _, s := range segs {
		switch s {
		case "", ".", "..":
			return nil, fmt.Errorf("%w: %q", ErrUnsafePath, raw)
		}
	}
	// A drive letter such as C: is not a path of this store.
	if len(segs[0]) >= 2 && segs[0][1] == ':' {
		return nil, fmt.Errorf("%w: drive path %q", ErrUnsafePath, raw)
	}
	return segs, nil
}

func isHidden(segs []string) bool {
	for _, s := range segs {
		if strings.HasPrefix(s, ".") || s == "__MACOSX" {
			return true
		}
	}
	return false
}

func extOf(name string) string {
	return strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
}

// checkDir validates the name of a directory entry. The store drops the entry.
func (c *collector) checkDir(raw string) error {
	if err := c.noteEntry(); err != nil {
		return err
	}
	_, err := splitName(raw)
	return err
}

// add validates one file entry and reads its data. header is the size in the
// archive header, or -1 when the source has none. r supplies the data.
func (c *collector) add(raw string, mode fs.FileMode, header int64, r io.Reader) error {
	if err := c.noteEntry(); err != nil {
		return err
	}
	segs, err := splitName(raw)
	if err != nil {
		return err
	}
	switch {
	case mode&fs.ModeSymlink != 0:
		return fmt.Errorf("%w: %q", ErrLink, raw)
	case !mode.IsRegular():
		return fmt.Errorf("%w: %q", ErrSpecialFile, raw)
	}
	if isHidden(segs) {
		return nil
	}
	name := strings.Join(segs, "/")
	if !allowedExtensions[extOf(name)] {
		return fmt.Errorf("%w: %q", ErrFileType, name)
	}
	key := strings.ToLower(name)
	if prev, ok := c.names[key]; ok {
		return fmt.Errorf("%w: %q and %q", ErrDuplicate, prev, name)
	}
	if len(c.files)+1 > c.opts.MaxFiles {
		return fmt.Errorf("%w: more than %d files", ErrTooManyFiles, c.opts.MaxFiles)
	}
	if header > c.opts.MaxFileBytes {
		return fmt.Errorf("%w: %q header says %d bytes", ErrFileTooLarge, name, header)
	}
	data, err := io.ReadAll(io.LimitReader(r, c.opts.MaxFileBytes+1))
	if err != nil {
		// The zip reader reports a data size that differs from the header
		// as ErrFormat (too long) or ErrUnexpectedEOF (too short).
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) {
			return fmt.Errorf("%w: %q does not match its header", ErrSizeMismatch, name)
		}
		if errors.Is(err, ErrRevisionTooBig) {
			return err
		}
		return fmt.Errorf("%w: %q: %v", ErrInvalidArchive, name, err)
	}
	if int64(len(data)) > c.opts.MaxFileBytes {
		return fmt.Errorf("%w: %q is over %d bytes", ErrFileTooLarge, name, c.opts.MaxFileBytes)
	}
	if header >= 0 && int64(len(data)) != header {
		return fmt.Errorf("%w: %q header says %d, data has %d", ErrSizeMismatch, name, header, len(data))
	}
	c.bytes += int64(len(data))
	if c.bytes > c.opts.MaxRevisionBytes {
		return fmt.Errorf("%w: over %d bytes", ErrRevisionTooBig, c.opts.MaxRevisionBytes)
	}
	if textExtensions[extOf(name)] && privateKeyPattern.Match(data) {
		return fmt.Errorf("%w: %q", ErrPrivateKey, name)
	}
	c.names[key] = name
	c.files = append(c.files, File{Name: name, Data: data})
	return nil
}

// finish removes one shared top folder, checks that no file path is also a
// folder path, and finds the entry page.
func (c *collector) finish() (*Unpacked, error) {
	files := c.files
	if len(files) == 0 {
		return nil, ErrEmptyRevision
	}
	top := ""
	same := true
	for i, f := range files {
		first, _, found := strings.Cut(f.Name, "/")
		if !found {
			same = false
			break
		}
		if i == 0 {
			top = first
		} else if first != top {
			same = false
			break
		}
	}
	if same {
		for i := range files {
			files[i].Name = strings.TrimPrefix(files[i].Name, top+"/")
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	lower := map[string]bool{}
	for _, f := range files {
		lower[strings.ToLower(f.Name)] = true
	}
	for _, f := range files {
		p := strings.ToLower(f.Name)
		for {
			i := strings.LastIndex(p, "/")
			if i < 0 {
				break
			}
			p = p[:i]
			if lower[p] {
				return nil, fmt.Errorf("%w: %q is a file and a folder", ErrDuplicate, p)
			}
		}
	}
	return &Unpacked{Files: files, Entry: chooseEntry(files), Bytes: c.bytes}, nil
}

// chooseEntry returns index.html at the root. Otherwise it returns the HTML
// file nearest the root, with ties broken by name. It returns "" for a
// revision with no HTML file.
func chooseEntry(files []File) string {
	best, bestDepth := "", 0
	for _, f := range files {
		if f.Name == "index.html" {
			return f.Name
		}
		if e := extOf(f.Name); e != "html" && e != "htm" {
			continue
		}
		depth := strings.Count(f.Name, "/")
		if best == "" || depth < bestDepth || (depth == bestDepth && f.Name < best) {
			best, bestDepth = f.Name, depth
		}
	}
	return best
}

// limitStream returns an error, not EOF, when a stream passes its limit.
type limitStream struct {
	r io.Reader
	n int64
}

func (l *limitStream) Read(p []byte) (int, error) {
	if l.n <= 0 {
		var one [1]byte
		if n, _ := l.r.Read(one[:]); n > 0 {
			return 0, fmt.Errorf("%w: decompressed stream is too large", ErrRevisionTooBig)
		}
		return 0, io.EOF
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}
