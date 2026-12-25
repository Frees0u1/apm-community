// Package api holds the HTTP handlers and the router.
package api

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/pipeline"
	"voiceover-studio/internal/store"
)

const (
	// maxUpload limits the body of one recording upload.
	maxUpload = 100 << 20
	// maxScript limits the size of a script.
	maxScript = 1 << 20
	// maxForm limits the body of the small forms.
	maxForm = maxScript + 4096
)

// allowed maps an accepted MIME type to the file extension of the original.
var allowed = map[string]string{
	"audio/webm": ".webm",
	"video/webm": ".webm",
	"audio/ogg":  ".ogg",
	"video/ogg":  ".ogg",
	"audio/mp4":  ".mp4",
	"video/mp4":  ".mp4",
}

// Converter makes the master WAV file dst from the upload src.
type Converter func(ctx context.Context, src, dst string) error

// Server serves the pages. ASR and LLM are the configured provider names.
type Server struct {
	tmpl      *template.Template
	web       fs.FS
	asr       string
	llm       string
	store     *store.Store
	convert   Converter // nil when ffmpeg is missing
	detect    Detector  // nil when ffmpeg or ffprobe is missing
	jobs      *registry
	maxUpload int64
}

// New builds a Server from an FS that holds templates/ and static/.
// ffmpegPath may be empty: the pages work and uploads return an error.
// Pause detection needs ffmpegPath and ffprobePath. Without both, it returns an error.
func New(web fs.FS, asrName, llmName string, st *store.Store, ffmpegPath, ffprobePath string, pauses edl.Settings) (*Server, error) {
	t, err := template.ParseFS(web, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	s := &Server{tmpl: t, web: web, asr: asrName, llm: llmName, store: st, maxUpload: maxUpload, jobs: newRegistry(maxJobs)}
	if ffmpegPath != "" {
		s.convert = func(ctx context.Context, src, dst string) error {
			return pipeline.ToMaster(ctx, ffmpegPath, src, dst)
		}
		if ffprobePath != "" {
			s.detect = func(ctx context.Context, file string, progress func(float64)) (edl.EDL, error) {
				return pipeline.Detect(ctx, ffmpegPath, ffprobePath, file, pauses, progress)
			}
		}
	}
	return s, nil
}

// Handler returns the router.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(s.web))
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("POST /projects", s.createProject)
	mux.HandleFunc("GET /projects/{id}", s.project)
	mux.HandleFunc("POST /projects/{id}/script", s.saveScript)
	mux.HandleFunc("POST /projects/{id}/recordings", s.upload)
	mux.HandleFunc("GET /projects/{id}/recordings/{rid}/master.wav", s.master)
	mux.HandleFunc("POST /projects/{id}/recordings/{rid}/pauses", s.startPauses)
	mux.HandleFunc("GET /projects/{id}/recordings/{rid}/pauses/events", s.pauseEvents)
	mux.HandleFunc("GET /projects/{id}/recordings/{rid}/edl.json", s.edlJSON)
	return mux
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		http.Error(w, "render failed", http.StatusInternalServerError)
	}
}

func (s *Server) index(w http.ResponseWriter, _ *http.Request) {
	list, err := s.store.List()
	if err != nil {
		http.Error(w, "list failed", http.StatusInternalServerError)
		return
	}
	s.render(w, "index.html", struct {
		ASR, LLM string
		Projects []store.Project
	}{s.asr, s.llm, list})
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	p, err := s.store.Create(r.PostFormValue("name"))
	if errors.Is(err, store.ErrInvalidName) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		// The error text can hold the data folder path: keep it off the wire.
		http.Error(w, "create failed", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/projects/"+p.ID, http.StatusSeeOther)
}

// getProject loads the project named in the URL. It writes the error reply itself.
func (s *Server) getProject(w http.ResponseWriter, r *http.Request) (store.Project, bool) {
	p, err := s.store.Get(r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return p, false
	}
	if err != nil {
		http.Error(w, "read failed", http.StatusInternalServerError)
		return p, false
	}
	return p, true
}

func (s *Server) project(w http.ResponseWriter, r *http.Request) {
	p, ok := s.getProject(w, r)
	if !ok {
		return
	}
	s.render(w, "project.html", struct {
		P         store.Project
		CanRecord bool
	}{p, s.convert != nil})
}

func (s *Server) saveScript(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form or script too large", http.StatusRequestEntityTooLarge)
		return
	}
	script := r.PostFormValue("script")
	if len(script) > maxScript {
		http.Error(w, "script too large", http.StatusRequestEntityTooLarge)
		return
	}
	_, err := s.store.SaveScript(r.PathValue("id"), script)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "save failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, "Saved")
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	p, ok := s.getProject(w, r)
	if !ok {
		return
	}
	if s.convert == nil {
		http.Error(w, "ffmpeg is not installed on the server", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.maxUpload)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "expected a multipart upload", http.StatusBadRequest)
		return
	}
	var part io.Reader
	var ext string
	for {
		pt, err := mr.NextPart()
		if err != nil {
			break
		}
		if pt.FormName() != "audio" {
			continue
		}
		mt, _, _ := mime.ParseMediaType(pt.Header.Get("Content-Type"))
		e, okType := allowed[strings.ToLower(mt)]
		if !okType {
			http.Error(w, "unsupported audio type", http.StatusUnsupportedMediaType)
			return
		}
		part, ext = pt, e
		break
	}
	if part == nil {
		http.Error(w, "field audio is missing", http.StatusBadRequest)
		return
	}
	rid, dir, err := s.store.NewRecordingID(p.ID)
	if err != nil {
		http.Error(w, "store failed", http.StatusInternalServerError)
		return
	}
	fail := func(code int, msg string) {
		os.RemoveAll(dir)
		http.Error(w, msg, code)
	}
	orig := "original" + ext
	if err := saveFile(filepath.Join(dir, orig), part); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			fail(http.StatusRequestEntityTooLarge, "upload too large")
			return
		}
		fail(http.StatusBadRequest, "upload failed")
		return
	}
	if err := s.convert(r.Context(), filepath.Join(dir, orig), filepath.Join(dir, "master.wav")); err != nil {
		fail(http.StatusUnprocessableEntity, "the server could not convert the recording")
		return
	}
	p, err = s.store.AddRecording(p.ID, store.Recording{ID: rid, Original: orig, Created: time.Now().UTC()})
	if err != nil {
		fail(http.StatusInternalServerError, "store failed")
		return
	}
	s.render(w, "recordings", p)
}

func saveFile(path string, src io.Reader) (err error) {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	n, err := io.Copy(f, src)
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("empty upload")
	}
	return nil
}

func (s *Server) master(w http.ResponseWriter, r *http.Request) {
	dir, err := s.store.RecordingDir(r.PathValue("id"), r.PathValue("rid"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	file := filepath.Join(dir, "master.wav")
	if _, err := os.Stat(file); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	http.ServeFile(w, r, file)
}
