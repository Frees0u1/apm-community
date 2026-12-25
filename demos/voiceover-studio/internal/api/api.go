// Package api holds the HTTP handlers and the router.
package api

import (
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
)

// Server serves the pages. ASR and LLM are the configured provider names.
type Server struct {
	tmpl *template.Template
	web  fs.FS
	asr  string
	llm  string
}

// New builds a Server from an FS that holds templates/ and static/.
func New(web fs.FS, asrName, llmName string) (*Server, error) {
	t, err := template.ParseFS(web, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	return &Server{tmpl: t, web: web, asr: asrName, llm: llmName}, nil
}

// Handler returns the router.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(s.web))
	mux.HandleFunc("GET /{$}", s.index)
	return mux
}

func (s *Server) index(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := struct{ ASR, LLM string }{s.asr, s.llm}
	if err := s.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		http.Error(w, "render failed", http.StatusInternalServerError)
	}
}
