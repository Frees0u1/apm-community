// Package store keeps projects and recordings as files under the data folder.
//
// Layout: <data>/projects/<id>/project.json and
// <data>/projects/<id>/recordings/<rid>/{original.*,master.wav,edl.json,transcript.json} and
// <data>/projects/<id>/renders/<render_id>/{render.json,audio.wav,audio.mp3}.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrNotFound means the project or recording does not exist, or the ID is malformed.
var ErrNotFound = errors.New("not found")

// ErrInvalidName means the project name fails the checks of Create.
var ErrInvalidName = errors.New("invalid name")

var idPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ValidID reports whether id is a well-formed ID.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// Recording is one uploaded take.
type Recording struct {
	ID       string    `json:"id"`
	Original string    `json:"original"` // file name inside the recording folder
	Created  time.Time `json:"created"`
}

// GlossaryPair is one replacement that a person made for all matches. Old is the
// text that was replaced. New is the text that replaced it.
type GlossaryPair struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// Project holds a name, a script, its recordings and its glossary.
type Project struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Script     string         `json:"script"`
	Created    time.Time      `json:"created"`
	Recordings []Recording    `json:"recordings"`
	Glossary   []GlossaryPair `json:"glossary"`
}

// Store reads and writes projects. It is safe for concurrent use.
type Store struct {
	root string
	mu   sync.Mutex
}

// New returns a Store that keeps its files under dataDir.
func New(dataDir string) (*Store, error) {
	root := filepath.Join(dataDir, "projects")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("make data dir: %w", err)
	}
	return &Store{root: root}, nil
}

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Store) projectDir(id string) string { return filepath.Join(s.root, id) }

// RecordingDir returns the folder of a recording. The caller must pass valid IDs.
func (s *Store) RecordingDir(pid, rid string) (string, error) {
	if !ValidID(pid) || !ValidID(rid) {
		return "", ErrNotFound
	}
	return filepath.Join(s.projectDir(pid), "recordings", rid), nil
}

// Create makes a project with the given name.
func (s *Store) Create(name string) (Project, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Project{}, fmt.Errorf("%w: name is empty", ErrInvalidName)
	}
	if len(name) > 200 {
		return Project{}, fmt.Errorf("%w: name is too long", ErrInvalidName)
	}
	id, err := newID()
	if err != nil {
		return Project{}, err
	}
	p := Project{ID: id, Name: name, Created: time.Now().UTC(), Recordings: []Recording{}, Glossary: []GlossaryPair{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.projectDir(id), 0o755); err != nil {
		return Project{}, err
	}
	return p, s.write(p)
}

// Get returns one project.
func (s *Store) Get(id string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read(id)
}

// List returns all projects, newest first.
func (s *Store) List() ([]Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	var out []Project
	for _, e := range entries {
		if !e.IsDir() || !ValidID(e.Name()) {
			continue
		}
		p, err := s.read(e.Name())
		if err != nil {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

// SaveScript replaces the script of a project.
func (s *Store) SaveScript(id, script string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.read(id)
	if err != nil {
		return Project{}, err
	}
	p.Script = script
	return p, s.write(p)
}

// NewRecordingID makes an ID and its folder for a new recording.
func (s *Store) NewRecordingID(pid string) (string, string, error) {
	if !ValidID(pid) {
		return "", "", ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.read(pid); err != nil {
		return "", "", err
	}
	rid, err := newID()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(s.projectDir(pid), "recordings", rid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	return rid, dir, nil
}

// AddRecording adds a finished recording to the project record.
func (s *Store) AddRecording(pid string, r Recording) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.read(pid)
	if err != nil {
		return Project{}, err
	}
	p.Recordings = append(p.Recordings, r)
	return p, s.write(p)
}

func (s *Store) read(id string) (Project, error) {
	if !ValidID(id) {
		return Project{}, ErrNotFound
	}
	b, err := os.ReadFile(filepath.Join(s.projectDir(id), "project.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, err
	}
	var p Project
	if err := json.Unmarshal(b, &p); err != nil {
		return Project{}, fmt.Errorf("read project %s: %w", id, err)
	}
	if p.Recordings == nil {
		p.Recordings = []Recording{}
	}
	if p.Glossary == nil {
		p.Glossary = []GlossaryPair{}
	}
	return p, nil
}

// AddGlossary adds the pair (old, new) to the glossary of a project. Both texts
// lose white space at their ends. A pair with an empty text, or with old equal
// to new, is not stored. An exact duplicate is skipped. A pair with the same old
// text replaces the earlier pair in place. Any other pair goes to the end.
func (s *Store) AddGlossary(pid, old, new string) (Project, error) {
	old, new = strings.TrimSpace(old), strings.TrimSpace(new)
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.read(pid)
	if err != nil {
		return Project{}, err
	}
	if old == "" || new == "" || old == new {
		return p, nil
	}
	pair := GlossaryPair{Old: old, New: new}
	for i, g := range p.Glossary {
		if g.Old != old {
			continue
		}
		if g == pair {
			return p, nil
		}
		p.Glossary[i] = pair
		return p, s.write(p)
	}
	p.Glossary = append(p.Glossary, pair)
	return p, s.write(p)
}

// RemoveGlossary removes the exact pair (old, new) from the glossary of a
// project. A pair that is not there is no error: the project stays as it is.
func (s *Store) RemoveGlossary(pid, old, new string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.read(pid)
	if err != nil {
		return Project{}, err
	}
	pair := GlossaryPair{Old: old, New: new}
	for i, g := range p.Glossary {
		if g == pair {
			p.Glossary = append(p.Glossary[:i:i], p.Glossary[i+1:]...)
			return p, s.write(p)
		}
	}
	return p, nil
}

// maxEDL limits the size of a stored EDL file.
const maxEDL = 16 << 20

// SaveEDL stores the EDL of a recording as <rid>/edl.json. It never opens
// master.wav or the original for writing.
func (s *Store) SaveEDL(pid, rid string, b []byte) error {
	return s.saveRecordingFile(pid, rid, "edl.json", b)
}

// LoadEDL returns the stored EDL of a recording, or ErrNotFound.
func (s *Store) LoadEDL(pid, rid string) ([]byte, error) {
	return s.loadRecordingFile(pid, rid, "edl.json", maxEDL)
}

// maxTranscript limits the size of a stored transcript file.
const maxTranscript = 16 << 20

// SaveTranscript stores the transcript of a recording as <rid>/transcript.json.
// It replaces an older file. It never opens master.wav or the original for writing.
func (s *Store) SaveTranscript(pid, rid string, b []byte) error {
	if len(b) > maxTranscript {
		return fmt.Errorf("transcript.json is too large")
	}
	return s.saveRecordingFile(pid, rid, "transcript.json", b)
}

// LoadTranscript returns the stored transcript of a recording, or ErrNotFound.
func (s *Store) LoadTranscript(pid, rid string) ([]byte, error) {
	return s.loadRecordingFile(pid, rid, "transcript.json", maxTranscript)
}

// RemoveTranscript deletes the stored transcript of a recording. A missing file is no error.
func (s *Store) RemoveTranscript(pid, rid string) error {
	dir, err := s.RecordingDir(pid, rid)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(filepath.Join(dir, "transcript.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) saveRecordingFile(pid, rid, name string, b []byte) error {
	dir, err := s.RecordingDir(pid, rid)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return ErrNotFound
	}
	return writeFileAtomic(dir, name, b)
}

func (s *Store) loadRecordingFile(pid, rid, name string, limit int) ([]byte, error) {
	dir, err := s.RecordingDir(pid, rid)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, fmt.Errorf("%s is too large", name)
	}
	return b, nil
}

// Render describes one stored render. It is the content of render.json.
type Render struct {
	ID string `json:"id"`
	// Recording is the recording that first made this render. A recording with
	// the same audio and the same edit gets the same render.
	Recording     string    `json:"recording"`
	CrossfadeMS   int       `json:"crossfade_ms"`
	TargetLUFS    float64   `json:"target_lufs"`
	SourceSeconds float64   `json:"source_seconds"`
	OutputSeconds float64   `json:"output_seconds"`
	Created       time.Time `json:"created"`
}

// PreviewFile is the name of the FLAC copy of the master file of a recording.
const PreviewFile = "preview.flac"

// Names of the files of a render.
const (
	RenderWAV  = "audio.wav"
	RenderMP3  = "audio.mp3"
	renderMeta = "render.json"
)

// RenderDir returns the folder of a render. The folder may not exist.
func (s *Store) RenderDir(pid, renderID string) (string, error) {
	if !ValidID(pid) || !ValidID(renderID) {
		return "", ErrNotFound
	}
	return filepath.Join(s.projectDir(pid), "renders", renderID), nil
}

// NewRenderTemp makes an empty temporary folder for a render that is not
// finished. Its name is not a valid ID, so no request can reach it. Pass the
// folder to SaveRender, or remove it with os.RemoveAll.
func (s *Store) NewRenderTemp(pid string) (string, error) {
	if !ValidID(pid) {
		return "", ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.read(pid); err != nil {
		return "", err
	}
	root := filepath.Join(s.projectDir(pid), "renders")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(root, ".tmp-")
}

// SaveRender writes render.json into tmp and renames tmp to the folder of the
// render, so a half-written render is never visible. If the render is already
// stored, tmp is removed and the stored render stays.
func (s *Store) SaveRender(pid string, r Render, tmp string) error {
	dir, err := s.RenderDir(pid, r.ID)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(tmp, renderMeta, b); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(dir); err == nil {
		return os.RemoveAll(tmp)
	}
	return os.Rename(tmp, dir)
}

// LoadRender returns a stored render and its folder, or ErrNotFound.
func (s *Store) LoadRender(pid, renderID string) (Render, string, error) {
	dir, err := s.RenderDir(pid, renderID)
	if err != nil {
		return Render{}, "", err
	}
	b, err := os.ReadFile(filepath.Join(dir, renderMeta))
	if errors.Is(err, os.ErrNotExist) {
		return Render{}, "", ErrNotFound
	}
	if err != nil {
		return Render{}, "", err
	}
	var r Render
	if err := json.Unmarshal(b, &r); err != nil {
		return Render{}, "", fmt.Errorf("read render %s: %w", renderID, err)
	}
	return r, dir, nil
}

// write saves project.json through a temporary file and a rename.
func (s *Store) write(p Project) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.projectDir(p.ID), "project.json", b)
}

// writeFileAtomic writes dir/name through a temporary file and a rename.
func writeFileAtomic(dir, name string, b []byte) error {
	tmp, err := os.CreateTemp(dir, name+"-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	// Sync before the rename, so a power loss cannot leave an empty file.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(dir, name)); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
