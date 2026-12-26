// Package api holds the HTTP handlers and the router.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/pipeline"
	"voiceover-studio/internal/provider"
	"voiceover-studio/internal/store"
)

const (
	// maxUpload limits the body of one recording upload.
	maxUpload = 100 << 20
	// maxScript limits the size of a script.
	maxScript = 1 << 20
	// maxForm limits the body of the small forms. A form encodes each byte of
	// a script as up to 3 bytes ("%XX"), so the limit holds 3*maxScript. The
	// handlers still check len(script) > maxScript after they parse the form.
	maxForm = 3*maxScript + 4096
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
	tmpl       *template.Template
	web        fs.FS
	asr        string
	asrP       provider.ASR
	llm        string
	llmP       provider.LLM
	store      *store.Store
	convert    Converter // nil when ffmpeg is missing
	detect     Detector  // nil when ffmpeg or ffprobe is missing
	jobs       *registry
	jobTimeout time.Duration
	maxUpload  int64
	edlLocks   edlLocks
	previewer  Previewer // nil when ffmpeg is missing
	previews   previewLocks

	renderer       Renderer // nil when ffmpeg is missing
	renderSettings pipeline.RenderSettings
	snapWindowMS   int // search window of snapped edges in ms; 0 turns snapping off
	renders        renderGroup
	renderSlot     chan struct{}
	renderTimeout  time.Duration

	glossary func(pid, old, new string) // nil: store the pair; set by a test to see the calls instead
}

// New builds a Server from an FS that holds templates/ and static/. It makes
// no call to the ASR or the LLM.
// ffmpegPath may be empty: the pages work and uploads and renders return an error.
// Pause detection needs ffmpegPath and ffprobePath. Without both, it returns an error.
// The render needs ffmpegPath only.
// With asrName other than "none", the detection job also transcribes the master
// file with asr, so it finds fillers, false starts and retakes (level 1).
func New(web fs.FS, asrName string, asr provider.ASR, llmName string, llm provider.LLM, st *store.Store, ffmpegPath, ffprobePath string, pauses edl.Settings, render pipeline.RenderSettings, snapWindowMS int) (*Server, error) {
	t, err := template.ParseFS(web, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	s := &Server{tmpl: t, web: web, asr: asrName, asrP: asr, llm: llmName, llmP: llm, store: st, maxUpload: maxUpload, jobs: newRegistry(maxJobs), jobTimeout: defaultJobTimeout,
		renderSettings: render, snapWindowMS: snapWindowMS, renderSlot: make(chan struct{}, maxRenders), renderTimeout: defaultRenderTimeout}
	if ffmpegPath != "" {
		s.convert = func(ctx context.Context, src, dst string) error {
			return pipeline.ToMaster(ctx, ffmpegPath, src, dst)
		}
		s.previewer = func(ctx context.Context, master, dst string) error {
			return pipeline.ToPreview(ctx, ffmpegPath, master, dst)
		}
		s.renderer = func(ctx context.Context, master string, kept []edl.Interval, rs pipeline.RenderSettings, dir string) error {
			wav := filepath.Join(dir, store.RenderWAV)
			if err := pipeline.Render(ctx, ffmpegPath, master, wav, kept, rs); err != nil {
				return err
			}
			return pipeline.EncodeMP3(ctx, ffmpegPath, wav, filepath.Join(dir, store.RenderMP3))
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
	mux.HandleFunc("GET /settings", s.settings)
	mux.HandleFunc("POST /projects", s.createProject)
	mux.HandleFunc("GET /projects/{id}", s.project)
	mux.HandleFunc("POST /projects/{id}/script", s.saveScript)
	mux.HandleFunc("POST /projects/{id}/glossary/remove", s.removeGlossary)
	mux.HandleFunc("GET /projects/{id}/polish/status", s.polishStatus)
	mux.HandleFunc("POST /projects/{id}/polish", s.polish)
	mux.HandleFunc("POST /projects/{id}/polish/accept", s.polishAccept)
	mux.HandleFunc("POST /projects/{id}/recordings", s.upload)
	mux.HandleFunc("GET /projects/{id}/recordings/{rid}/master.wav", s.master)
	mux.HandleFunc("GET /projects/{id}/recordings/{rid}/preview", s.preview)
	mux.HandleFunc("POST /projects/{id}/recordings/{rid}/pauses", s.startPauses)
	mux.HandleFunc("GET /projects/{id}/recordings/{rid}/pauses/events", s.pauseEvents)
	mux.HandleFunc("GET /projects/{id}/recordings/{rid}/edl.json", s.edlJSON)
	mux.HandleFunc("GET /projects/{id}/recordings/{rid}/transcript.json", s.transcriptJSON)
	mux.HandleFunc("POST /projects/{id}/recordings/{rid}/transcript/replace", s.replaceTranscript)
	mux.HandleFunc("POST /projects/{id}/recordings/{rid}/edl/decision", s.edlDecision)
	mux.HandleFunc("POST /projects/{id}/recordings/{rid}/edl/cut", s.edlCut)
	mux.HandleFunc("POST /projects/{id}/recordings/{rid}/edl/restore", s.edlRestore)
	mux.HandleFunc("POST /projects/{id}/recordings/{rid}/render", s.renderRecording)
	mux.HandleFunc("GET /api/projects/{id}/renders/{render_id}/download", s.downloadRender)
	mux.HandleFunc("GET /api/projects/{id}/renders/{render_id}/stream", s.streamRender)
	return mux
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		http.Error(w, "页面渲染失败", http.StatusInternalServerError)
	}
}

// baseURLer is an optional interface of an LLM that has a base URL.
type baseURLer interface{ BaseURL() string }

// SettingsData is the template data of the settings page. LLM buttons use
// LLMAvailable to set the disabled attribute.
type SettingsData struct {
	ASR          string
	LLM          string
	BaseURL      string
	LLMAvailable bool
	Models       []string
	Error        string
}

// probe asks the LLM server for its models. The call uses the timeout of the
// provider. It runs only when the page is requested.
func (s *Server) probe(r *http.Request) SettingsData {
	d := SettingsData{ASR: s.asr, LLM: s.llm}
	if b, ok := s.llmP.(baseURLer); ok {
		d.BaseURL = b.BaseURL()
	}
	lister, ok := s.llmP.(provider.ModelLister)
	if !ok {
		return d
	}
	models, err := lister.Models(r.Context())
	if err != nil {
		d.Error = err.Error()
		return d
	}
	d.LLMAvailable = true
	d.Models = models
	return d
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	s.render(w, "settings.html", s.probe(r))
}

func (s *Server) index(w http.ResponseWriter, _ *http.Request) {
	list, err := s.store.List()
	if err != nil {
		http.Error(w, "读取项目列表失败", http.StatusInternalServerError)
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
		http.Error(w, "表单无效", http.StatusBadRequest)
		return
	}
	p, err := s.store.Create(r.PostFormValue("name"))
	if errors.Is(err, store.ErrInvalidName) {
		// Fixed text: the error value of the store is English and is for logs.
		http.Error(w, "项目名称无效", http.StatusBadRequest)
		return
	}
	if err != nil {
		// The error text can hold the data folder path: keep it off the wire.
		http.Error(w, "创建项目失败", http.StatusInternalServerError)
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
		http.Error(w, "读取失败", http.StatusInternalServerError)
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
		P           store.Project
		CanRecord   bool
		CrossfadeMS int
	}{p, s.convert != nil, s.renderSettings.CrossfadeMS})
}

func (s *Server) saveScript(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "表单无效或脚本过大", http.StatusRequestEntityTooLarge)
		return
	}
	script := r.PostFormValue("script")
	if len(script) > maxScript {
		http.Error(w, "脚本过大", http.StatusRequestEntityTooLarge)
		return
	}
	_, err := s.store.SaveScript(r.PathValue("id"), script)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "保存失败", http.StatusInternalServerError)
		return
	}
	if redirectUnlessHTMX(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, "已保存")
}

// removeGlossary removes one pair from the glossary of a project. It answers
// 200 with the list after the removal. A pair that is not in the list is no
// error: the list stays as it is.
func (s *Server) removeGlossary(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if !decodeReview(w, r, &req) {
		return
	}
	p, err := s.store.RemoveGlossary(r.PathValue("id"), req.Old, req.New)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Printf("remove glossary: %v", err)
		http.Error(w, "保存失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string][]store.GlossaryPair{"glossary": p.Glossary})
}

// redirectUnlessHTMX answers a plain form post (no HX-Request header) with a
// 303 to the project page, so the forms also work without JavaScript. It
// reports whether it wrote the reply.
func redirectUnlessHTMX(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("HX-Request") != "" {
		return false
	}
	http.Redirect(w, r, "/projects/"+url.PathEscape(r.PathValue("id")), http.StatusSeeOther)
	return true
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	p, ok := s.getProject(w, r)
	if !ok {
		return
	}
	if s.convert == nil {
		http.Error(w, "服务器没有安装 ffmpeg", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.maxUpload)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "需要 multipart 上传", http.StatusBadRequest)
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
			http.Error(w, "不支持的音频类型", http.StatusUnsupportedMediaType)
			return
		}
		part, ext = pt, e
		break
	}
	if part == nil {
		http.Error(w, "缺少 audio 字段", http.StatusBadRequest)
		return
	}
	rid, dir, err := s.store.NewRecordingID(p.ID)
	if err != nil {
		http.Error(w, "存储失败", http.StatusInternalServerError)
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
			fail(http.StatusRequestEntityTooLarge, "上传文件过大")
			return
		}
		fail(http.StatusBadRequest, "上传失败")
		return
	}
	if err := s.convert(r.Context(), filepath.Join(dir, orig), filepath.Join(dir, masterFile)); err != nil {
		fail(http.StatusUnprocessableEntity, "服务器无法转换这段录音")
		return
	}
	p, err = s.store.AddRecording(p.ID, store.Recording{ID: rid, Original: orig, Created: time.Now().UTC()})
	if err != nil {
		fail(http.StatusInternalServerError, "存储失败")
		return
	}
	// The preview is a copy of the master file. A failed encode does not fail the upload.
	if _, err := s.ensurePreview(r.Context(), p.ID, rid, dir); err != nil && !errors.Is(err, errNoPreviewer) {
		log.Printf("preview of recording %s: %v", rid, err)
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
	file := filepath.Join(dir, masterFile)
	if _, err := os.Stat(file); err != nil {
		http.NotFound(w, r)
		return
	}
	serveImmutable(w, r, file, "audio/wav")
}
