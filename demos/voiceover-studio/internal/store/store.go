// Package store keeps projects and recordings as files under the data folder.
//
// Layout: <data>/projects/<id>/project.json and
// <data>/projects/<id>/recordings/<rid>/{original.*,master.wav,edl.json}.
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

// Project holds a name, a script and its recordings.
type Project struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Script     string      `json:"script"`
	Created    time.Time   `json:"created"`
	Recordings []Recording `json:"recordings"`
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
	p := Project{ID: id, Name: name, Created: time.Now().UTC(), Recordings: []Recording{}}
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
	return p, nil
}

// maxEDL limits the size of a stored EDL file.
const maxEDL = 16 << 20

// SaveEDL stores the EDL of a recording as <rid>/edl.json. It never opens
// master.wav or the original for writing.
func (s *Store) SaveEDL(pid, rid string, b []byte) error {
	dir, err := s.RecordingDir(pid, rid)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return ErrNotFound
	}
	return writeFileAtomic(dir, "edl.json", b)
}

// LoadEDL returns the stored EDL of a recording, or ErrNotFound.
func (s *Store) LoadEDL(pid, rid string) ([]byte, error) {
	dir, err := s.RecordingDir(pid, rid)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(dir, "edl.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxEDL+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxEDL {
		return nil, fmt.Errorf("edl.json is too large")
	}
	return b, nil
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
