// Package api holds the HTTP handlers and the router.
package api

import (
	"fmt"
	"html/template"
	"io/fs"
	"net/http"

	"voiceover-studio/internal/provider"
)

// Server serves the pages. ASR and LLM are the configured provider names.
type Server struct {
	tmpl *template.Template
	web  fs.FS
	asr  string
	llm  string
	llmP provider.LLM
}

// New builds a Server from an FS that holds templates/ and static/. It makes
// no call to the LLM.
func New(web fs.FS, asrName, llmName string, llm provider.LLM) (*Server, error) {
	t, err := template.ParseFS(web, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	return &Server{tmpl: t, web: web, asr: asrName, llm: llmName, llmP: llm}, nil
}

// Handler returns the router.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(s.web))
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /settings", s.settings)
	return mux
}

func (s *Server) index(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := struct{ ASR, LLM string }{s.asr, s.llm}
	if err := s.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		http.Error(w, "render failed", http.StatusInternalServerError)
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
	data := s.probe(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "settings.html", data); err != nil {
		http.Error(w, "render failed", http.StatusInternalServerError)
	}
}
