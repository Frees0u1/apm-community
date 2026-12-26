package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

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

// previewRetryAfter is the time after a failed encode in which the server
// does not try the encode again for that recording. A request in this time
// gets the fallback at once. Without it, N waiting requests would run N slow
// failing encodes one after another.
var previewRetryAfter = 30 * time.Second

// previewState is the state of one recording: its lock and its last failure.
type previewState struct {
	mu       sync.Mutex
	failedAt time.Time
	failure  error
}

// previewLocks holds one state for each recording. It is separate from
// edlLocks, so a long encode does not block an EDL write.
type previewLocks struct {
	mu sync.Mutex
	m  map[string]*previewState
}

func (s *Server) lockPreview(pid, rid string) (st *previewState, unlock func()) {
	key := jobKey(pid, rid)
	s.previews.mu.Lock()
	if s.previews.m == nil {
		s.previews.m = map[string]*previewState{}
	}
	st = s.previews.m[key]
	if st == nil {
		st = &previewState{}
		s.previews.m[key] = st
	}
	s.previews.mu.Unlock()
	st.mu.Lock()
	return st, st.mu.Unlock
}

// ensurePreview returns the path of the preview of a recording and makes the
// file when it does not exist. Requests for one recording wait for each other,
// so the encode runs once. The encode writes a temporary file in the same
// folder and renames it, so a reader never sees a half-written preview.
//
// The encode does not stop when the request that started it ends: other
// requests wait for it, and convertTimeout limits the run. A request that
// ended while it waited starts no encode. A recent failure is returned
// again for previewRetryAfter, with no new encode.
func (s *Server) ensurePreview(ctx context.Context, pid, rid, dir string) (string, error) {
	dst := filepath.Join(dir, store.PreviewFile)
	st, unlock := s.lockPreview(pid, rid)
	defer unlock()
	if _, err := os.Stat(dst); err == nil {
		return dst, nil
	}
	if s.previewer == nil {
		return "", errNoPreviewer
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if st.failure != nil && time.Since(st.failedAt) < previewRetryAfter {
		return "", st.failure
	}
	// The lock means no live encode owns a temp file of an earlier run.
	stale, _ := filepath.Glob(filepath.Join(dir, "preview-*.tmp"))
	for _, f := range stale {
		os.Remove(f)
	}
	err := s.encodePreview(context.WithoutCancel(ctx), dir, dst)
	if err != nil {
		st.failure, st.failedAt = err, time.Now()
		return "", err
	}
	st.failure = nil
	return dst, nil
}

// encodePreview encodes the master file of dir to a temp file and renames it
// to dst. It removes the temp file when it fails.
func (s *Server) encodePreview(ctx context.Context, dir, dst string) error {
	tmp, err := os.CreateTemp(dir, "preview-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	tmp.Close()
	if err := s.previewer(ctx, filepath.Join(dir, masterFile), name); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, dst); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// serveFile sends a file with the given content type and cache header.
// http.ServeFile sets the Content-Length header.
func serveFile(w http.ResponseWriter, r *http.Request, file, contentType, cache string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", cache)
	http.ServeFile(w, r, file)
}

// serveImmutable sends a file that never changes.
func serveImmutable(w http.ResponseWriter, r *http.Request, file, contentType string) {
	serveFile(w, r, file, contentType, immutableCache)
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
		// The preview may exist later at this URL: the browser must not keep the WAV.
		serveFile(w, r, master, "audio/wav", "no-store")
		return
	}
	serveImmutable(w, r, file, "audio/flac")
}
