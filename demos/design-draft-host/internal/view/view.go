// Package view serves the read-only view listener: a gallery of the drafts, the
// files of each revision, a frame preview with a width switch and a side-by-side
// view of two revisions.
//
// The package gets only a *store.Store. It never gets the admin token or the
// data folder path, and it never calls a store write method. It registers only
// GET routes (HEAD comes with them).
package view

import (
	"embed"
	"encoding/json"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"design-draft-host/internal/store"
)

//go:embed web
var webFS embed.FS

// pageCSP is the policy of the gallery, preview and compare pages. The
// prototypes load in iframes of the same origin, so default-src 'self' covers
// frame-src too.
const pageCSP = "default-src 'self'; base-uri 'none'; form-action 'none'"

// fileCSP puts every prototype file in an opaque origin, also when a person opens
// it in its own tab. A prototype script then cannot read the pages or the API
// of this listener with the credentials of this origin. It does not set
// frame-ancestors, so the preview can frame the file.
const fileCSP = "sandbox allow-scripts"

var revPattern = regexp.MustCompile(`^r([0-9]+)$`)

type server struct {
	st      *store.Store
	log     *slog.Logger
	preview *template.Template
	compare *template.Template
	assets  map[string]asset
}

type asset struct {
	data        []byte
	contentType string
}

// New returns the view handler.
func New(st *store.Store, logger *slog.Logger) http.Handler {
	s := &server{st: st, log: logger, assets: map[string]asset{}}
	s.preview = template.Must(template.ParseFS(webFS, "web/preview.html"))
	s.compare = template.Must(template.ParseFS(webFS, "web/compare.html"))
	s.assets["app.js"] = loadAsset("web/app.js", "text/javascript; charset=utf-8")
	s.assets["frame.js"] = loadAsset("web/frame.js", "text/javascript; charset=utf-8")
	s.assets["app.css"] = loadAsset("web/app.css", "text/css; charset=utf-8")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.servePage("web/index.html"))
	mux.HandleFunc("GET /assets/{name}", s.serveAsset)
	mux.HandleFunc("GET /api/drafts", s.listDrafts)
	mux.HandleFunc("GET /d/{slug}/{$}", s.latest)
	mux.HandleFunc("GET /d/{slug}/{rev}/{path...}", s.serveFile)
	mux.HandleFunc("GET /p/{slug}/{rev}/{$}", s.showPreview)
	mux.HandleFunc("GET /compare/{slug}/{$}", s.showCompare)

	var h http.Handler = mux
	h = guardPath(h)
	h = baseHeaders(h)
	return s.logRequests(h)
}

func loadAsset(name, contentType string) asset {
	data, err := webFS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return asset{data: data, contentType: contentType}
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

// logRequests logs the method, the path and the status, and nothing else.
func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic in handler", "method", r.Method, "path", r.URL.Path)
				if sw.status == http.StatusOK {
					http.Error(sw, "internal error", http.StatusInternalServerError)
				}
			}
		}()
		next.ServeHTTP(sw, r)
		s.log.Info("request", "method", r.Method, "path", r.URL.Path, "status", sw.status)
	})
}

// baseHeaders sets the headers that every response carries, also a 404 or 405
// from the mux.
func baseHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// guardPath answers 404 for a request path that has a dot segment, an empty
// inner segment, an encoded slash or backslash, or a NUL byte, in the raw or in
// the decoded form. It runs before the mux, so the mux never answers 301 with a
// cleaned path and no file system access happens for such a path.
func guardPath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if badPath(r.URL.EscapedPath()) || badPath(r.URL.Path) {
			notFound(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func badPath(p string) bool {
	if strings.ContainsAny(p, "\x00\\") {
		return true
	}
	low := strings.ToLower(p)
	if strings.Contains(low, "%2f") || strings.Contains(low, "%5c") || strings.Contains(low, "%00") {
		return true
	}
	// Decode the dots, so %2e%2e and .%2e count as "..".
	low = strings.ReplaceAll(low, "%2e", ".")
	segs := strings.Split(strings.TrimPrefix(low, "/"), "/")
	for i, seg := range segs {
		if seg == "." || seg == ".." {
			return true
		}
		if seg == "" && i != len(segs)-1 {
			return true
		}
	}
	return false
}

func notFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	io.WriteString(w, "not found\n")
}

func setPageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", pageCSP)
}

func (s *server) servePage(name string) http.HandlerFunc {
	data, err := webFS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		setPageHeaders(w)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(data)
	}
}

func (s *server) serveAsset(w http.ResponseWriter, r *http.Request) {
	a, ok := s.assets[r.PathValue("name")]
	if !ok {
		notFound(w)
		return
	}
	setPageHeaders(w)
	w.Header().Set("Content-Type", a.contentType)
	w.Write(a.data)
}

// listDrafts gives the gallery its data: the drafts with their revisions. The
// response holds no file system path.
func (s *server) listDrafts(w http.ResponseWriter, r *http.Request) {
	drafts := s.st.ListDrafts()
	for i := range drafts {
		if drafts[i].Revisions == nil {
			drafts[i].Revisions = []store.Revision{}
		}
	}
	setPageHeaders(w)
	w.Header().Set("Content-Type", "application/json")
	writeJSON(w, drafts)
}

// parseRev reads "r<N>". It accepts only the canonical form, so "r01" is not a
// second name for "r1".
func parseRev(seg string) (int, bool) {
	m := revPattern.FindStringSubmatch(seg)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || strconv.Itoa(n) != m[1] {
		return 0, false
	}
	return n, true
}

func find(d store.Draft, n int) (store.Revision, bool) {
	for _, r := range d.Revisions {
		if r.N == n {
			return r, true
		}
	}
	return store.Revision{}, false
}

// latest redirects to the newest revision, so the relative links of the
// prototype resolve inside r<N>/.
func (s *server) latest(w http.ResponseWriter, r *http.Request) {
	d, err := s.st.GetDraft(r.PathValue("slug"))
	if err != nil || len(d.Revisions) == 0 {
		notFound(w)
		return
	}
	n := d.Revisions[len(d.Revisions)-1].N
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/d/"+d.Slug+"/r"+strconv.Itoa(n)+"/", http.StatusFound)
}

// fileTypes is the content type of each extension that the store accepts.
var fileTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8",
	".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8",
	".mjs": "text/javascript; charset=utf-8", ".json": "application/json",
	".txt": "text/plain; charset=utf-8", ".md": "text/plain; charset=utf-8",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg",
	".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".avif": "image/avif", ".ico": "image/x-icon",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg", ".m4a": "audio/mp4",
	".mp4": "video/mp4", ".webm": "video/webm", ".wasm": "application/wasm",
}

func contentType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if t, ok := fileTypes[ext]; ok {
		return t
	}
	return "application/octet-stream"
}

// serveFile serves one file of one revision. A bare revision URL serves the
// entry page.
func (s *server) serveFile(w http.ResponseWriter, r *http.Request) {
	n, ok := parseRev(r.PathValue("rev"))
	if !ok {
		notFound(w)
		return
	}
	slug := r.PathValue("slug")
	d, err := s.st.GetDraft(slug)
	if err != nil {
		notFound(w)
		return
	}
	rev, ok := find(d, n)
	if !ok {
		notFound(w)
		return
	}
	name := r.PathValue("path")
	if name == "" {
		name = rev.Entry
	}
	dir, err := s.st.RevisionDir(slug, n)
	if err != nil {
		notFound(w)
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		notFound(w)
		return
	}
	defer root.Close()
	f, err := root.Open(name)
	if err != nil {
		// A missing file, a refused link and a revision that the admin
		// listener just removed all give 404, with no path in the body.
		notFound(w)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		notFound(w)
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentType(name))
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", fileCSP)
	// The sandboxed frame has an opaque origin. Fonts and module scripts need
	// CORS. Send the header only for those loads. The browser sets
	// Sec-Fetch-Dest and a page cannot change it, so a fetch() from another
	// site (destination "empty") cannot read an HTML or JSON file.
	h.Add("Vary", "Sec-Fetch-Dest")
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "font", "script", "style":
		h.Set("Access-Control-Allow-Origin", "*")
	}
	http.ServeContent(w, r, "", info.ModTime(), f)
}

type revView struct {
	N    int
	URL  string
	Note string
}

type previewData struct {
	Slug, Title string
	Rev         revView
	Compare     string
}

func revURL(slug string, n int) string {
	return "/d/" + url.PathEscape(slug) + "/r" + strconv.Itoa(n) + "/"
}

func (s *server) showPreview(w http.ResponseWriter, r *http.Request) {
	n, ok := parseRev(r.PathValue("rev"))
	if !ok {
		notFound(w)
		return
	}
	d, err := s.st.GetDraft(r.PathValue("slug"))
	if err != nil {
		notFound(w)
		return
	}
	rev, ok := find(d, n)
	if !ok {
		notFound(w)
		return
	}
	s.render(w, s.preview, previewData{
		Slug: d.Slug, Title: d.Title,
		Rev:     revView{N: rev.N, URL: revURL(d.Slug, rev.N), Note: rev.Note},
		Compare: "/compare/" + url.PathEscape(d.Slug) + "/",
	})
}

type compareData struct {
	Slug, Title string
	A, B        revView
	Revisions   []compareLink
}

type compareLink struct {
	N        int
	AURL     string
	BURL     string
	IsA, IsB bool
}

// showCompare shows two revisions side by side. Without a and b it shows the
// newest revision (b) and the one before it (a).
func (s *server) showCompare(w http.ResponseWriter, r *http.Request) {
	d, err := s.st.GetDraft(r.PathValue("slug"))
	if err != nil || len(d.Revisions) == 0 {
		notFound(w)
		return
	}
	last := len(d.Revisions) - 1
	an, bn := d.Revisions[max(last-1, 0)].N, d.Revisions[last].N
	q := r.URL.Query()
	for key, dst := range map[string]*int{"a": &an, "b": &bn} {
		if v := q.Get(key); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				notFound(w)
				return
			}
			*dst = n
		}
	}
	ra, okA := find(d, an)
	rb, okB := find(d, bn)
	if !okA || !okB {
		notFound(w)
		return
	}
	base := "/compare/" + url.PathEscape(d.Slug) + "/"
	data := compareData{
		Slug: d.Slug, Title: d.Title,
		A: revView{N: ra.N, URL: revURL(d.Slug, ra.N), Note: ra.Note},
		B: revView{N: rb.N, URL: revURL(d.Slug, rb.N), Note: rb.Note},
	}
	for _, rev := range d.Revisions {
		n := strconv.Itoa(rev.N)
		data.Revisions = append(data.Revisions, compareLink{
			N:    rev.N,
			AURL: base + "?a=" + n + "&b=" + strconv.Itoa(rb.N),
			BURL: base + "?a=" + strconv.Itoa(ra.N) + "&b=" + n,
			IsA:  rev.N == ra.N, IsB: rev.N == rb.N,
		})
	}
	s.render(w, s.compare, data)
}

func writeJSON(w http.ResponseWriter, v any) {
	json.NewEncoder(w).Encode(v)
}

func (s *server) render(w http.ResponseWriter, t *template.Template, data any) {
	var sb strings.Builder
	if err := t.Execute(&sb, data); err != nil {
		s.log.Error("render failed", "error", err.Error())
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	setPageHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, sb.String())
}
