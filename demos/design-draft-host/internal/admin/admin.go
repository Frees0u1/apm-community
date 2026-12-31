// Package admin serves the admin listener: a REST API and an embedded page to
// manage drafts and revisions.
//
// Every route passes three checks, in this order: the Host header, the
// cross-origin check of net/http, and (for a write) the X-DDH-Token header.
// The one exception is /mcp, which skips the token check.
package admin

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"

	"design-draft-host/internal/store"
)

//go:embed web
var webFS embed.FS

const (
	// TokenHeader is the request header that carries the admin token.
	TokenHeader = "X-DDH-Token"

	maxJSONBytes = 64 << 10
	// uploadOverhead is the room that multipart framing and the text fields
	// need on top of the largest revision.
	uploadOverhead = 1 << 20
	// formMemory is the part of an upload that ParseMultipartForm keeps in
	// memory. Larger parts go to temporary files.
	formMemory = 1 << 20
)

type server struct {
	st        *store.Store
	token     string
	port      string
	log       *slog.Logger
	maxUpload int64
	page      []byte
}

// New returns the admin handler. port is the port of the admin listener. The
// Host check accepts only a loopback name with this port. A non-nil mcp is
// served at /mcp, with the Host and cross-origin checks but with no token: an
// agent has no token. Every other route keeps the token check.
func New(st *store.Store, token, port string, logger *slog.Logger, mcp http.Handler) http.Handler {
	return newServer(st, token, port, logger, store.MaxStreamBytes+uploadOverhead, mcp)
}

func newServer(st *store.Store, token, port string, logger *slog.Logger, maxUpload int64, mcp http.Handler) http.Handler {
	s := &server{st: st, token: token, port: port, log: logger, maxUpload: maxUpload}
	html, err := webFS.ReadFile("web/index.html")
	if err != nil {
		panic(err)
	}
	s.page = []byte(strings.Replace(string(html), "{{TOKEN}}", token, 1))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.servePage)
	mux.HandleFunc("GET /app.js", s.serveAsset("web/app.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /app.css", s.serveAsset("web/app.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET /api/drafts", s.listDrafts)
	mux.HandleFunc("POST /api/drafts", s.createDraft)
	mux.HandleFunc("GET /api/drafts/{slug}", s.getDraft)
	mux.HandleFunc("PATCH /api/drafts/{slug}", s.updateDraft)
	mux.HandleFunc("DELETE /api/drafts/{slug}", s.deleteDraft)
	mux.HandleFunc("POST /api/drafts/{slug}/revisions", s.addRevision)
	mux.HandleFunc("DELETE /api/drafts/{slug}/revisions/{n}", s.deleteRevision)

	var h http.Handler = s.requireToken(mux)
	if mcp != nil {
		top := http.NewServeMux()
		top.Handle("/mcp", mcp)
		top.Handle("/", h)
		h = top
	}
	h = http.NewCrossOriginProtection().Handler(h)
	h = s.checkHost(h)
	return s.logRequests(h)
}

// statusWriter records the status code for the request log.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the real writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Flush lets a streamed response (SSE) flush through the request log, also for
// code that asserts http.Flusher and does not use http.ResponseController.
func (w *statusWriter) Flush() {
	http.NewResponseController(w.ResponseWriter).Flush()
}

// logRequests logs the method, the path and the status. It never logs a
// header, a query or a body, so the token cannot reach the log.
func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if rec := recover(); rec != nil {
				// Do not log the panic value: it can hold request data.
				s.log.Error("panic in handler", "method", r.Method, "path", r.URL.Path)
				if sw.status == http.StatusOK {
					writeError(sw, http.StatusInternalServerError, "internal error")
				}
			}
		}()
		next.ServeHTTP(sw, r)
		s.log.Info("request", "method", r.Method, "path", r.URL.Path, "status", sw.status)
	})
}

// checkHost refuses a request whose Host header is not a loopback name with the
// port of this listener. This stops DNS rebinding.
func (s *server) checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, port, err := net.SplitHostPort(r.Host)
		if err != nil && s.port == "80" {
			// A browser sends no port in the Host header for port 80.
			host, port, err = r.Host, s.port, nil
		}
		if err != nil || port != s.port || (host != "127.0.0.1" && host != "localhost") {
			writeError(w, http.StatusForbidden, "host not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireToken checks the token on every method that is not a safe read.
func (s *server) requireToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !tokenMatches(s.token, r.Header.Get(TokenHeader)) {
				writeError(w, http.StatusForbidden, "missing or wrong token")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
}

// servePage is the only response that holds the token.
func (s *server) servePage(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(s.page)
}

func (s *server) serveAsset(name, contentType string) http.HandlerFunc {
	data, err := webFS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		w.Header().Set("Content-Type", contentType)
		w.Write(data)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// fail maps an error to a status code. Only store errors, whose text the store
// controls, reach the client. Any other error is logged and answered with a
// fixed text.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig),
		errors.Is(err, store.ErrRevisionTooBig),
		errors.Is(err, store.ErrFileTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "request too large")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrExists):
		writeError(w, http.StatusConflict, err.Error())
	case isClientError(err):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err.Error())
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

var clientErrors = []error{
	store.ErrInvalidSlug, store.ErrInvalidStatus, store.ErrUnsafePath, store.ErrLink,
	store.ErrSpecialFile, store.ErrDuplicate, store.ErrFileType, store.ErrTooManyFiles,
	store.ErrSizeMismatch, store.ErrPrivateKey, store.ErrEmptyRevision,
	store.ErrInvalidArchive, store.ErrPathNotAllowed, errBadRequest,
}

var errBadRequest = errors.New("bad request")

func isClientError(err error) bool {
	for _, c := range clientErrors {
		if errors.Is(err, c) {
			return true
		}
	}
	return false
}

func badRequest(msg string) error { return errors.Join(errBadRequest, errors.New(msg)) }

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		return badRequest("invalid JSON body")
	}
	return nil
}

// norm makes an empty revision list encode as [] and not as null.
func norm(d store.Draft) store.Draft {
	if d.Revisions == nil {
		d.Revisions = []store.Revision{}
	}
	return d
}

func (s *server) listDrafts(w http.ResponseWriter, r *http.Request) {
	drafts := s.st.ListDrafts()
	for i := range drafts {
		drafts[i] = norm(drafts[i])
	}
	writeJSON(w, http.StatusOK, drafts)
}

func (s *server) getDraft(w http.ResponseWriter, r *http.Request) {
	d, err := s.st.GetDraft(r.PathValue("slug"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, norm(d))
}

func (s *server) createDraft(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Slug  string `json:"slug"`
		Title string `json:"title"`
		PR    int    `json:"pr"`
		Issue int    `json:"issue"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := s.st.CreateDraft(in.Slug, in.Title, in.PR, in.Issue)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, norm(d))
}

func (s *server) updateDraft(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title  *string `json:"title"`
		PR     *int    `json:"pr"`
		Issue  *int    `json:"issue"`
		Status *string `json:"status"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := s.st.UpdateDraft(r.PathValue("slug"), store.DraftUpdate{
		Title: in.Title, PR: in.PR, Issue: in.Issue, Status: in.Status,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, norm(d))
}

func (s *server) deleteDraft(w http.ResponseWriter, r *http.Request) {
	if err := s.st.DeleteDraft(r.PathValue("slug")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) deleteRevision(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		s.fail(w, r, badRequest("revision number is not an integer"))
		return
	}
	if err := s.st.DeleteRevision(r.PathValue("slug"), n); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// addRevision stores an upload. The multipart field "files" holds the parts:
//
//   - one part named *.zip: a zip archive
//   - one part named *.tar.gz or *.tgz: a gzip-compressed tar archive
//   - one part with a plain name: one file
//   - several parts, or a part whose file name has a "/": a folder. Each file
//     name is the relative path.
//
// The text fields "note" and "commit" go to the revision.
func (s *server) addRevision(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, err := s.st.GetDraft(slug); err != nil {
		s.fail(w, r, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.maxUpload)
	if err := r.ParseMultipartForm(formMemory); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.fail(w, r, err)
			return
		}
		s.fail(w, r, badRequest("invalid multipart body"))
		return
	}
	defer r.MultipartForm.RemoveAll()
	parts := r.MultipartForm.File["files"]
	if len(parts) == 0 {
		s.fail(w, r, badRequest(`no file parts in the field "files"`))
		return
	}
	src, err := sourceFromParts(parts)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	meta := store.RevisionMeta{
		Note:   firstValue(r, "note"),
		Commit: firstValue(r, "commit"),
	}
	rev, err := s.st.AddRevision(slug, src, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, rev)
}

func firstValue(r *http.Request, key string) string {
	if v := r.MultipartForm.Value[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// partName returns the file name of a part with its folders. Go keeps only the
// last element in FileHeader.Filename, so read the raw header.
func partName(fh *multipart.FileHeader) string {
	_, params, err := mime.ParseMediaType(fh.Header.Get("Content-Disposition"))
	if err != nil || params["filename"] == "" {
		return fh.Filename
	}
	return params["filename"]
}

func sourceFromParts(parts []*multipart.FileHeader) (store.Source, error) {
	names := make([]string, len(parts))
	folder := len(parts) > 1
	for i, fh := range parts {
		names[i] = partName(fh)
		if strings.Contains(names[i], "/") {
			folder = true
		}
	}
	if folder {
		files := make([]store.File, 0, len(parts))
		for i, fh := range parts {
			f, err := fh.Open()
			if err != nil {
				return store.Source{}, err
			}
			data, err := io.ReadAll(io.LimitReader(f, store.MaxFileBytes+1))
			f.Close()
			if err != nil {
				return store.Source{}, err
			}
			files = append(files, store.File{Name: names[i], Data: data})
		}
		return store.FromFiles(files), nil
	}
	fh := parts[0]
	name := names[0]
	lower := strings.ToLower(path.Base(name))
	f, err := fh.Open()
	if err != nil {
		return store.Source{}, err
	}
	// The multipart file stays open until the request ends: the source reads
	// it inside AddRevision. RemoveAll of the form closes the temporary file.
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return store.FromZip(f, fh.Size), nil
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return store.FromTarGz(f), nil
	default:
		return store.FromFile(path.Base(name), f), nil
	}
}
