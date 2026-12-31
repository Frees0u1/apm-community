package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// PathPolicy decides if a local source path may be read. The real path, after
// all symbolic links, must be inside an allowed root. The data folder is
// never allowed.
type PathPolicy struct {
	roots   []string
	dataDir string
}

// DefaultRoots returns the repository root and its .worktrees folder.
func DefaultRoots(repoRoot string) []string {
	return []string{repoRoot, filepath.Join(repoRoot, ".worktrees")}
}

// NewPathPolicy resolves each root and the data folder to a real path. A root
// that does not exist is left out.
func NewPathPolicy(roots []string, dataDir string) (*PathPolicy, error) {
	p := &PathPolicy{}
	for _, r := range roots {
		real, err := realPath(r)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		p.roots = append(p.roots, real)
	}
	d, err := realPathLoose(dataDir)
	if err != nil {
		return nil, err
	}
	p.dataDir = d
	return p, nil
}

// Check returns the real path of path when the policy allows it.
func (p *PathPolicy) Check(path string) (string, error) {
	real, err := realPath(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrPathNotAllowed, err)
	}
	if p.touchesData(real) {
		return "", fmt.Errorf("%w: the data folder is not a source", ErrPathNotAllowed)
	}
	for _, r := range p.roots {
		if within(r, real) {
			return real, nil
		}
	}
	return "", fmt.Errorf("%w: outside the allowed roots", ErrPathNotAllowed)
}

// touchesData reports whether path is the data folder, is inside it, or holds
// it. A source folder that holds the data folder would copy the data.
//
// The path comparison fails on a case-insensitive file system, where
// EvalSymlinks keeps the case that the caller used. So the check also
// compares file identity (os.SameFile) when the data folder exists.
func (p *PathPolicy) touchesData(path string) bool {
	if within(p.dataDir, path) || within(path, p.dataDir) {
		return true
	}
	dataInfo, err := os.Stat(p.dataDir)
	if err != nil {
		return false
	}
	if hasAncestor(dataInfo, path) {
		return true
	}
	pathInfo, err := os.Stat(path)
	return err == nil && hasAncestor(pathInfo, p.dataDir)
}

// hasAncestor reports whether anc is path or one of its parent folders, by
// file identity.
func hasAncestor(anc os.FileInfo, path string) bool {
	for cur := path; ; {
		if fi, err := os.Stat(cur); err == nil && os.SameFile(anc, fi) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func realPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// realPathLoose resolves the longest part of path that exists and appends the
// rest. The data folder may not exist yet.
func realPathLoose(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rest := ""
	cur := abs
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// within reports whether path is root or inside root. It compares whole path
// segments, not string prefixes.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}
