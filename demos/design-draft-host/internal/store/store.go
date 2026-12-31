// Package store keeps design drafts and their revisions on disk.
//
// Layout:
//
//	<data>/drafts/<slug>/draft.json
//	<data>/drafts/<slug>/r<N>/
//	<data>/tmp/
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Status values of a draft.
const (
	StatusActive   = "active"
	StatusArchived = "archived"
)

var (
	ErrInvalidSlug     = errors.New("invalid slug")
	ErrExists          = errors.New("draft already exists")
	ErrNotFound        = errors.New("not found")
	ErrInvalidStatus   = errors.New("invalid status")
	slugPattern        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	draftFile          = "draft.json"
	revisionDirPattern = regexp.MustCompile(`^r([0-9]+)$`)
)

// Revision is one stored version of a draft. It never changes after the store
// writes it.
type Revision struct {
	N         int       `json:"n"`
	CreatedAt time.Time `json:"createdAt"`
	Note      string    `json:"note"`
	Commit    string    `json:"commit"`
	Entry     string    `json:"entry"`
	Files     int       `json:"files"`
	Bytes     int64     `json:"bytes"`
}

// Draft is a named series of revisions.
type Draft struct {
	Slug         string     `json:"slug"`
	Title        string     `json:"title"`
	PR           int        `json:"pr"`
	Issue        int        `json:"issue"`
	Status       string     `json:"status"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	NextRevision int        `json:"nextRevision"`
	Revisions    []Revision `json:"revisions"`
}

// RevisionMeta is the text that goes with a new revision.
type RevisionMeta struct {
	Note   string
	Commit string
}

// DraftUpdate changes fields of a draft. A nil field stays as it is.
type DraftUpdate struct {
	Title  *string
	PR     *int
	Issue  *int
	Status *string
}

// Store is the draft store. One mutex serializes all access.
type Store struct {
	dir    string
	opts   Options
	mu     sync.Mutex
	drafts map[string]*Draft
	now    func() time.Time

	skipped []string
}

// Open creates the folders of dataDir, empties its tmp folder and loads every
// draft. A zero Options value gives the default limits.
func Open(dataDir string, opts Options) (*Store, error) {
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, opts: opts, drafts: map[string]*Draft{}, now: time.Now}
	if err := os.MkdirAll(s.draftsDir(), 0o755); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(s.tmpDir()); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.tmpDir(), 0o755); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.draftsDir())
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		d, err := s.loadDraft(e.Name())
		if errors.Is(err, os.ErrNotExist) {
			// A folder without draft.json is junk. Skip it, so one bad
			// folder does not stop the store. Skipped lists it.
			s.skipped = append(s.skipped, e.Name())
			continue
		}
		if err != nil {
			return nil, err
		}
		s.drafts[d.Slug] = d
	}
	return s, nil
}

// Skipped returns the names of folders in drafts/ that had no draft.json when
// the store opened.
func (s *Store) Skipped() []string { return append([]string(nil), s.skipped...) }

// Dir returns the data folder.
func (s *Store) Dir() string { return s.dir }

func (s *Store) draftsDir() string { return filepath.Join(s.dir, "drafts") }
func (s *Store) tmpDir() string    { return filepath.Join(s.dir, "tmp") }
func (s *Store) draftDir(slug string) string {
	return filepath.Join(s.draftsDir(), slug)
}

func (s *Store) loadDraft(slug string) (*Draft, error) {
	raw, err := os.ReadFile(filepath.Join(s.draftDir(slug), draftFile))
	if err != nil {
		return nil, fmt.Errorf("load draft %q: %w", slug, err)
	}
	var d Draft
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("load draft %q: %w", slug, err)
	}
	if d.Slug != slug || !slugPattern.MatchString(slug) {
		return nil, fmt.Errorf("load draft %q: slug in %s is %q", slug, draftFile, d.Slug)
	}
	// A crash between the rename of a revision folder and the write of
	// draft.json leaves a folder that the draft does not list. Never reuse
	// its number.
	entries, err := os.ReadDir(s.draftDir(slug))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if m := revisionDirPattern.FindStringSubmatch(e.Name()); m != nil {
			n, _ := strconv.Atoi(m[1])
			if n >= d.NextRevision {
				d.NextRevision = n + 1
			}
		}
	}
	if d.NextRevision < 1 {
		d.NextRevision = 1
	}
	return &d, nil
}

// saveDraft writes draft.json in a temporary file and renames it into place.
func (s *Store) saveDraft(d *Draft) error {
	return s.writeDraftFile(s.draftDir(d.Slug), d)
}

// writeDraftFile writes draft.json into dir through a temporary file.
func (s *Store) writeDraftFile(dir string, d *Draft) error {
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	final := filepath.Join(dir, draftFile)
	f, err := os.CreateTemp(s.tmpDir(), "draft-*.json")
	if err != nil {
		return err
	}
	name := f.Name()
	_, werr := f.Write(raw)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(name)
		return errors.Join(werr, cerr)
	}
	if err := os.Rename(name, final); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func copyDraft(d *Draft) Draft {
	c := *d
	c.Revisions = append([]Revision(nil), d.Revisions...)
	return c
}

func checkSlug(slug string) error {
	if !slugPattern.MatchString(slug) {
		return fmt.Errorf("%w: %q", ErrInvalidSlug, slug)
	}
	return nil
}

func checkStatus(status string) error {
	if status != StatusActive && status != StatusArchived {
		return fmt.Errorf("%w: %q", ErrInvalidStatus, status)
	}
	return nil
}

// CreateDraft adds an empty draft.
func (s *Store) CreateDraft(slug, title string, pr, issue int) (Draft, error) {
	if err := checkSlug(slug); err != nil {
		return Draft{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.drafts[slug]; ok {
		return Draft{}, fmt.Errorf("%w: %q", ErrExists, slug)
	}
	now := s.now().UTC()
	d := &Draft{
		Slug: slug, Title: title, PR: pr, Issue: issue, Status: StatusActive,
		CreatedAt: now, UpdatedAt: now, NextRevision: 1, Revisions: []Revision{},
	}
	// Build the folder with draft.json in tmp, then rename it into place, so
	// a crash never leaves a draft folder without draft.json.
	stage, err := os.MkdirTemp(s.tmpDir(), "draft-")
	if err != nil {
		return Draft{}, err
	}
	defer os.RemoveAll(stage)
	if err := s.writeDraftFile(stage, d); err != nil {
		return Draft{}, err
	}
	// Go does not rename a folder onto an existing one. Remove an empty
	// leftover folder first. Remove fails on a folder that holds files, and
	// then the rename below fails too, so the store never merges into it.
	_ = os.Remove(s.draftDir(slug))
	if err := os.Rename(stage, s.draftDir(slug)); err != nil {
		return Draft{}, err
	}
	s.drafts[slug] = d
	return copyDraft(d), nil
}

// GetDraft returns a copy of one draft.
func (s *Store) GetDraft(slug string) (Draft, error) {
	if err := checkSlug(slug); err != nil {
		return Draft{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[slug]
	if !ok {
		return Draft{}, fmt.Errorf("%w: draft %q", ErrNotFound, slug)
	}
	return copyDraft(d), nil
}

// ListDrafts returns copies of all drafts, sorted by slug.
func (s *Store) ListDrafts() []Draft {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Draft, 0, len(s.drafts))
	for _, d := range s.drafts {
		out = append(out, copyDraft(d))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// UpdateDraft changes the fields that u sets.
func (s *Store) UpdateDraft(slug string, u DraftUpdate) (Draft, error) {
	if err := checkSlug(slug); err != nil {
		return Draft{}, err
	}
	if u.Status != nil {
		if err := checkStatus(*u.Status); err != nil {
			return Draft{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[slug]
	if !ok {
		return Draft{}, fmt.Errorf("%w: draft %q", ErrNotFound, slug)
	}
	next := copyDraft(d)
	if u.Title != nil {
		next.Title = *u.Title
	}
	if u.PR != nil {
		next.PR = *u.PR
	}
	if u.Issue != nil {
		next.Issue = *u.Issue
	}
	if u.Status != nil {
		next.Status = *u.Status
	}
	next.UpdatedAt = s.now().UTC()
	if err := s.saveDraft(&next); err != nil {
		return Draft{}, err
	}
	*d = next
	return copyDraft(d), nil
}

// DeleteDraft removes a draft and all its revisions.
func (s *Store) DeleteDraft(slug string) error {
	if err := checkSlug(slug); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.drafts[slug]; !ok {
		return fmt.Errorf("%w: draft %q", ErrNotFound, slug)
	}
	// Move the folder out of drafts/ first. A failed removal then leaves
	// junk in tmp, which Open empties, and never a half-deleted draft.
	trash, err := os.MkdirTemp(s.tmpDir(), "del-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(trash)
	if err := os.Rename(s.draftDir(slug), filepath.Join(trash, slug)); err != nil {
		return err
	}
	delete(s.drafts, slug)
	return nil
}

// AddRevision checks and stores a new revision of a draft. The checks and the
// file writes run before the store takes the lock for the rename, so a slow
// upload does not block other drafts.
func (s *Store) AddRevision(slug string, src Source, meta RevisionMeta) (Revision, error) {
	if err := checkSlug(slug); err != nil {
		return Revision{}, err
	}
	if _, err := s.GetDraft(slug); err != nil {
		return Revision{}, err
	}
	un, err := src.Load(s.opts)
	if err != nil {
		return Revision{}, err
	}
	stage, err := os.MkdirTemp(s.tmpDir(), "rev-")
	if err != nil {
		return Revision{}, err
	}
	defer os.RemoveAll(stage)
	if err := writeFiles(stage, un.Files); err != nil {
		return Revision{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[slug]
	if !ok {
		return Revision{}, fmt.Errorf("%w: draft %q", ErrNotFound, slug)
	}
	n := d.NextRevision
	now := s.now().UTC()
	rev := Revision{
		N: n, CreatedAt: now, Note: meta.Note, Commit: meta.Commit,
		Entry: un.Entry, Files: len(un.Files), Bytes: un.Bytes,
	}
	final := filepath.Join(s.draftDir(slug), "r"+strconv.Itoa(n))
	if err := os.Rename(stage, final); err != nil {
		return Revision{}, err
	}
	next := copyDraft(d)
	next.NextRevision = n + 1
	next.Revisions = append(next.Revisions, rev)
	next.UpdatedAt = now
	if err := s.saveDraft(&next); err != nil {
		os.RemoveAll(final)
		return Revision{}, err
	}
	*d = next
	return rev, nil
}

// writeFiles writes files under stage. It checks each target path twice: the
// unpack step checked the name, and this step checks the joined path.
func writeFiles(stage string, files []File) error {
	for _, f := range files {
		target := filepath.Join(stage, filepath.FromSlash(f.Name))
		rel, err := filepath.Rel(stage, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
			return fmt.Errorf("%w: %q leaves the staging folder", ErrUnsafePath, f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, werr := out.Write(f.Data)
		cerr := out.Close()
		if werr != nil || cerr != nil {
			return errors.Join(werr, cerr)
		}
	}
	return nil
}

// DeleteRevision removes one revision. Its number is never used again.
func (s *Store) DeleteRevision(slug string, n int) error {
	if err := checkSlug(slug); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[slug]
	if !ok {
		return fmt.Errorf("%w: draft %q", ErrNotFound, slug)
	}
	idx := -1
	for i, r := range d.Revisions {
		if r.N == n {
			idx = i
		}
	}
	if idx < 0 {
		return fmt.Errorf("%w: revision %d of %q", ErrNotFound, n, slug)
	}
	next := copyDraft(d)
	next.Revisions = append(next.Revisions[:idx], next.Revisions[idx+1:]...)
	next.UpdatedAt = s.now().UTC()
	if err := s.saveDraft(&next); err != nil {
		return err
	}
	*d = next
	return os.RemoveAll(filepath.Join(s.draftDir(slug), "r"+strconv.Itoa(n)))
}

// RevisionDir returns the folder of one revision.
func (s *Store) RevisionDir(slug string, n int) (string, error) {
	if err := checkSlug(slug); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[slug]
	if !ok {
		return "", fmt.Errorf("%w: draft %q", ErrNotFound, slug)
	}
	for _, r := range d.Revisions {
		if r.N == n {
			return filepath.Join(s.draftDir(slug), "r"+strconv.Itoa(n)), nil
		}
	}
	return "", fmt.Errorf("%w: revision %d of %q", ErrNotFound, n, slug)
}
