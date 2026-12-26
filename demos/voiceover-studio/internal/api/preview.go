package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"voiceover-studio/internal/store"
)

// masterFile is the name of the master WAV file of a recording.
const masterFile = "master.wav"

// immutableCache lets the browser keep a recording file for good. The server
// writes master.wav and the preview once for each recording ID and never
// changes them.
const immutableCache = "private, max-age=31536000, immutable"

// Previewer makes the lossless preview file dst from the master file.
type Previewer func(ctx context.Context, master, dst string) error

var errNoPreviewer = errors.New("ffmpeg is not available")

// previewLocks holds one mutex for each recording. It is separate from
// edlLocks, so a long encode does not block an EDL write.
type previewLocks struct {
	mu sync.Mutex
	m  map[string]*sync.Mutex
}

func (s *Server) lockPreview(pid, rid string) (unlock func()) {
	key := jobKey(pid, rid)
	s.previews.mu.Lock()
	if s.previews.m == nil {
		s.previews.m = map[string]*sync.Mutex{}
	}
	m := s.previews.m[key]
	if m == nil {
		m = &sync.Mutex{}
		s.previews.m[key] = m
	}
	s.previews.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// ensurePreview returns the path of the preview of a recording and makes the
// file when it does not exist. Requests for one recording wait for each other,
// so the encode runs once. The encode writes a temporary file in the same
// folder and renames it, so a reader never sees a half-written preview.
func (s *Server) ensurePreview(ctx context.Context, pid, rid, dir string) (string, error) {
	dst := filepath.Join(dir, store.PreviewFile)
	unlock := s.lockPreview(pid, rid)
	defer unlock()
	if _, err := os.Stat(dst); err == nil {
		return dst, nil
	}
	if s.previewer == nil {
		return "", errNoPreviewer
	}
	tmp, err := os.CreateTemp(dir, "preview-*.tmp")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	tmp.Close()
	if err := s.previewer(ctx, filepath.Join(dir, masterFile), name); err != nil {
		os.Remove(name)
		return "", err
	}
	if err := os.Rename(name, dst); err != nil {
		os.Remove(name)
		return "", err
	}
	return dst, nil
}

// serveImmutable sends a file that never changes. http.ServeFile sets the
// Content-Length header.
func serveImmutable(w http.ResponseWriter, r *http.Request, file, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", immutableCache)
	http.ServeFile(w, r, file)
}

// preview sends the FLAC copy of the master file. It makes the copy on the
// first request. When it cannot, it sends the master file: the reply is never a
// 5xx while the master file exists.
func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	pid, rid := r.PathValue("id"), r.PathValue("rid")
	dir, err := s.store.RecordingDir(pid, rid)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	master := filepath.Join(dir, masterFile)
	if _, err := os.Stat(master); err != nil {
		http.NotFound(w, r)
		return
	}
	file, err := s.ensurePreview(r.Context(), pid, rid, dir)
	if err != nil {
		if !errors.Is(err, errNoPreviewer) {
			log.Printf("preview of recording %s: %v", rid, err)
		}
		serveImmutable(w, r, master, "audio/wav")
		return
	}
	serveImmutable(w, r, file, "audio/flac")
}
