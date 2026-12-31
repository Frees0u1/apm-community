package store

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Source is one input for a revision. Load reads it and applies all unpack
// checks.
type Source struct {
	load func(Options) (*Unpacked, error)
}

// Load reads the source and returns the checked files.
func (s Source) Load(opts Options) (*Unpacked, error) {
	if s.load == nil {
		return nil, ErrEmptyRevision
	}
	return s.load(opts)
}

// FromFiles makes a source from files in memory.
func FromFiles(files []File) Source {
	return Source{load: func(opts Options) (*Unpacked, error) {
		c := newCollector(opts)
		for _, f := range files {
			if err := c.add(f.Name, 0, int64(len(f.Data)), bytes.NewReader(f.Data)); err != nil {
				return nil, err
			}
		}
		return c.finish()
	}}
}

// FromFile makes a source from one uploaded file, for example an HTML file
// or an image. name is the file name with its extension.
func FromFile(name string, r io.Reader) Source {
	return Source{load: func(opts Options) (*Unpacked, error) {
		c := newCollector(opts)
		if err := c.add(name, 0, -1, r); err != nil {
			return nil, err
		}
		return c.finish()
	}}
}

// FromDir makes a source from a folder. It never follows a symbolic link.
func FromDir(dir string) Source {
	return Source{load: func(opts Options) (*Unpacked, error) {
		info, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: source folder is a link", ErrLink)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%w: source is not a folder", ErrInvalidArchive)
		}
		c := newCollector(opts)
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if p == dir {
				return nil
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			name := filepath.ToSlash(rel)
			mode := d.Type()
			if mode&fs.ModeSymlink != 0 {
				return fmt.Errorf("%w: %q", ErrLink, name)
			}
			if d.IsDir() {
				if err := c.checkDir(name); err != nil {
					return err
				}
				if isHidden(strings.Split(name, "/")) {
					return filepath.SkipDir
				}
				return nil
			}
			if !mode.IsRegular() {
				return fmt.Errorf("%w: %q", ErrSpecialFile, name)
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			// Hidden files are skipped by add before it reads them.
			if isHidden(strings.Split(name, "/")) {
				return c.add(name, mode, fi.Size(), nil)
			}
			f, size, err := openRegular(p, fi)
			if err != nil {
				if errors.Is(err, syscall.ELOOP) || errors.Is(err, errChanged) {
					return fmt.Errorf("%w: %q: %v", ErrLink, name, err)
				}
				return err
			}
			defer f.Close()
			return c.add(name, mode, size, f)
		})
		if err != nil {
			return nil, err
		}
		return c.finish()
	}}
}

// FromPath makes a source from one local file: a zip archive, a gzip-compressed
// tar archive or a plain file, by its name. The caller has already checked the
// path against the path policy. The source opens the file when it loads, never
// follows a link in the last element, and closes the file after the load.
func FromPath(path string) Source {
	return Source{load: func(opts Options) (*Unpacked, error) {
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: source is not a regular file", ErrSpecialFile)
		}
		lower := strings.ToLower(filepath.Base(path))
		switch {
		case strings.HasSuffix(lower, ".zip"):
			return FromZip(f, fi.Size()).Load(opts)
		case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
			return FromTarGz(f).Load(opts)
		default:
			return FromFile(filepath.Base(path), f).Load(opts)
		}
	}}
}

var errChanged = errors.New("file changed after the folder was read")

// openRegular opens path without following a link, and checks that the opened
// file is the regular file that the folder walk listed (want). A process that
// swaps the file or a parent folder for a link between the walk and the open
// fails this check. It returns the size of the opened file.
func openRegular(path string, want fs.FileInfo) (*os.File, int64, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, 0, err
	}
	got, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	if !got.Mode().IsRegular() || !os.SameFile(want, got) {
		f.Close()
		return nil, 0, errChanged
	}
	return f, got.Size(), nil
}

// FromZip makes a source from a zip archive.
func FromZip(r io.ReaderAt, size int64) Source {
	return Source{load: func(opts Options) (*Unpacked, error) {
		zr, err := zip.NewReader(r, size)
		// With GODEBUG zipinsecurepath=0, Go returns a usable reader and
		// ErrInsecurePath. The name checks below refuse the entry.
		if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
			return nil, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
		}
		c := newCollector(opts)
		if len(zr.File) > c.opts.MaxFiles*maxEntriesFactor {
			return nil, fmt.Errorf("%w: %d entries", ErrTooManyFiles, len(zr.File))
		}
		for _, f := range zr.File {
			mode := f.Mode()
			if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
				if mode&fs.ModeSymlink != 0 {
					return nil, fmt.Errorf("%w: %q", ErrLink, f.Name)
				}
				if err := c.checkDir(f.Name); err != nil {
					return nil, err
				}
				continue
			}
			header := int64(f.UncompressedSize64)
			if f.UncompressedSize64 > uint64(c.opts.MaxFileBytes) {
				header = c.opts.MaxFileBytes + 1
			}
			if err := addZipFile(c, f, mode, header); err != nil {
				return nil, err
			}
		}
		return c.finish()
	}}
}

func addZipFile(c *collector, f *zip.File, mode fs.FileMode, header int64) error {
	// Refuse a link or a special file before the store opens the entry.
	if mode&fs.ModeSymlink != 0 || !mode.IsRegular() {
		return c.add(f.Name, mode, header, nil)
	}
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("%w: %q: %v", ErrInvalidArchive, f.Name, err)
	}
	defer rc.Close()
	return c.add(f.Name, mode, header, rc)
}

// FromTarGz makes a source from a gzip-compressed tar archive.
func FromTarGz(r io.Reader) Source {
	return Source{load: func(opts Options) (*Unpacked, error) {
		c := newCollector(opts)
		gz, err := gzip.NewReader(r)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
		}
		defer gz.Close()
		tr := tar.NewReader(&limitStream{r: gz, n: c.opts.MaxStreamBytes})
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			// With GODEBUG tarinsecurepath=0, Next returns the header and
			// ErrInsecurePath. The name checks refuse the entry.
			if err != nil && !(h != nil && errors.Is(err, tar.ErrInsecurePath)) {
				if errors.Is(err, ErrRevisionTooBig) {
					return nil, err
				}
				return nil, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
			}
			switch h.Typeflag {
			case tar.TypeReg:
				if err := c.add(h.Name, fs.FileMode(0), h.Size, tr); err != nil {
					return nil, err
				}
			case tar.TypeDir:
				if err := c.checkDir(h.Name); err != nil {
					return nil, err
				}
			case tar.TypeXGlobalHeader:
			case tar.TypeSymlink, tar.TypeLink:
				return nil, fmt.Errorf("%w: %q", ErrLink, h.Name)
			default:
				return nil, fmt.Errorf("%w: %q", ErrSpecialFile, h.Name)
			}
		}
		return c.finish()
	}}
}
