package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"voiceover-studio/internal/provider"
	"voiceover-studio/internal/store"
	"voiceover-studio/prompts"
)

// polishSchema is the JSON schema of the polish answer. It follows the rules of
// a strict server, so it also works if Request.Strict is set later.
var polishSchema = json.RawMessage(`{"type":"object","properties":{"script":{"type":"string"}},"required":["script"],"additionalProperties":false}`)

// polishAnswer is the answer of the polish task.
type polishAnswer struct {
	Script string `json:"script"`
}

// Validate refuses an empty script and a script that is too large.
func (a *polishAnswer) Validate() error {
	if strings.TrimSpace(a.Script) == "" {
		return errors.New("polished script is empty")
	}
	if len(a.Script) > maxScript {
		return errors.New("polished script is too large")
	}
	return nil
}

// polishView is the template data of the comparison panel and of the error
// fragment.
type polishView struct {
	ID       string
	Original string
	Polished string
	Message  string
}

// polishButton is the template data of the polish button.
type polishButton struct {
	ID        string
	Available bool
}

// polishStatus returns the polish button. It asks the LLM server for its
// models, so the project page itself never waits for the server.
func (s *Server) polishStatus(w http.ResponseWriter, r *http.Request) {
	p, ok := s.getProject(w, r)
	if !ok {
		return
	}
	s.render(w, "polish-button", polishButton{ID: p.ID, Available: s.probe(r).LLMAvailable})
}

// polishError writes the error fragment. The message is fixed text: it never
// holds the error of the provider, so no host or URL reaches the browser.
func (s *Server) polishError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := s.tmpl.ExecuteTemplate(w, "polish-error", polishView{Message: msg}); err != nil {
		fmt.Fprint(w, "页面渲染失败")
	}
}

// polish asks the LLM to polish the stored script. It never writes the store.
func (s *Server) polish(w http.ResponseWriter, r *http.Request) {
	p, ok := s.getProject(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(p.Script) == "" {
		s.polishError(w, http.StatusBadRequest, "脚本是空的。请先写好并保存脚本。")
		return
	}
	ans, err := provider.CompleteJSON[polishAnswer](r.Context(), s.llmP, provider.Request{
		Task:   "polish",
		System: prompts.Polish,
		User:   p.Script,
		Schema: polishSchema,
	})
	switch {
	case errors.Is(err, provider.ErrNotConfigured):
		s.polishError(w, http.StatusServiceUnavailable, "没有配置 LLM。你的脚本没有改变。")
		return
	case errors.Is(err, provider.ErrInvalidAnswer):
		s.polishError(w, http.StatusBadGateway, "LLM 给出了无效的回答。你的脚本没有改变。")
		return
	case err != nil:
		s.polishError(w, http.StatusBadGateway, "LLM 不可用。你的脚本没有改变。")
		return
	}
	s.render(w, "polish-panel", polishView{ID: p.ID, Original: p.Script, Polished: ans.Script})
}

// polishAccept stores the polished script. It is the only write path of polish.
func (s *Server) polishAccept(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		s.polishError(w, http.StatusRequestEntityTooLarge, "表单过大。")
		return
	}
	script := r.PostFormValue("script")
	if strings.TrimSpace(script) == "" {
		s.polishError(w, http.StatusBadRequest, "润色后的脚本是空的。")
		return
	}
	if len(script) > maxScript {
		s.polishError(w, http.StatusRequestEntityTooLarge, "润色后的脚本过大。")
		return
	}
	_, err := s.store.SaveScript(r.PathValue("id"), script)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.polishError(w, http.StatusInternalServerError, "无法保存脚本。")
		return
	}
	if redirectUnlessHTMX(w, r) {
		return
	}
	s.render(w, "polish-accepted", polishView{Polished: script})
}
