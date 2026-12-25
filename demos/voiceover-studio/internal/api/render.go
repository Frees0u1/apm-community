package api

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/pipeline"
	"voiceover-studio/internal/store"
)

const (
	// maxRenders limits the renders that run at the same time on the server.
	maxRenders = 2
	// defaultRenderTimeout limits one render. It does not depend on the request.
	defaultRenderTimeout = 10 * time.Minute
	// renderFormat is the version of the render. Change it when the render
	// changes, so old stored renders are not used again.
	renderFormat = 2
)

// Renderer renders the kept intervals of the master file. It writes
// store.RenderWAV and store.RenderMP3 into dir.
type Renderer func(ctx context.Context, master string, kept []edl.Interval, s pipeline.RenderSettings, dir string) error

var errRenderBusy = errors.New("too many renders are running")

// renderKey returns the ID of a render: the first 16 hex characters of a
// SHA-256 hash over the master file, the kept intervals, the settings and the
// render format version.
func renderKey(master string, kept []edl.Interval, s pipeline.RenderSettings) (string, error) {
	f, err := os.Open(master)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(fi.Size()))
	h.Write(n[:])
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	meta, err := json.Marshal(struct {
		Format   int                     `json:"format"`
		Kept     []edl.Interval          `json:"kept"`
		Settings pipeline.RenderSettings `json:"settings"`
	}{renderFormat, kept, s})
	if err != nil {
		return "", err
	}
	h.Write(meta)
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// renderCall is one render that runs. Requests with the same key wait for it.
type renderCall struct {
	done chan struct{}
	r    store.Render
	err  error
}

// renderGroup runs one render for each key at a time.
type renderGroup struct {
	mu    sync.Mutex
	calls map[string]*renderCall
}

// do runs fn, unless a call with the same key runs: then it waits for that call
// and returns its result.
func (g *renderGroup) do(key string, fn func() (store.Render, error)) (store.Render, error) {
	g.mu.Lock()
	if c := g.calls[key]; c != nil {
		g.mu.Unlock()
		<-c.done
		return c.r, c.err
	}
	if g.calls == nil {
		g.calls = map[string]*renderCall{}
	}
	c := &renderCall{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	func() {
		defer func() {
			if p := recover(); p != nil {
				log.Printf("render panic: %v", p)
				c.err = errors.New("render failed")
			}
		}()
		c.r, c.err = fn()
	}()
	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()
	close(c.done)
	return c.r, c.err
}

// renderView is the template data of a finished render.
type renderView struct {
	PID, ID       string
	Before, After string
}

// formatSeconds writes seconds as m:ss.s.
func formatSeconds(v float64) string {
	// Round first, so 59.96 gives 1:00.0 and never 0:60.0.
	v = math.Round(math.Max(v, 0)*10) / 10
	m := int(v) / 60
	return fmt.Sprintf("%d:%04.1f", m, v-float64(m*60))
}

// renderFail writes a small HTML fragment with the error text. The text is
// always one of our own messages.
func (s *Server) renderFail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_ = s.tmpl.ExecuteTemplate(w, "render-error", msg)
}

// renderRecording renders one recording with its stored EDL, or returns the
// stored render of the same key.
func (s *Server) renderRecording(w http.ResponseWriter, r *http.Request) {
	pid, rid, file, ok := s.recordingMaster(w, r)
	if !ok {
		return
	}
	if s.renderer == nil {
		s.renderFail(w, http.StatusServiceUnavailable, "ffmpeg is not installed on the server.")
		return
	}
	b, err := s.store.LoadEDL(pid, rid)
	if errors.Is(err, store.ErrNotFound) {
		s.renderFail(w, http.StatusConflict, "Find pauses first. The render needs the edit list.")
		return
	}
	if err != nil {
		log.Printf("render load edl %s/%s: %v", pid, rid, err)
		s.renderFail(w, http.StatusInternalServerError, "The server could not read the edit list.")
		return
	}
	var e edl.EDL
	if err := json.Unmarshal(b, &e); err != nil || e.Validate() != nil {
		s.renderFail(w, http.StatusUnprocessableEntity, "The stored edit list is not valid. Find pauses again.")
		return
	}
	kept := e.Map().Kept()
	if len(kept) == 0 {
		s.renderFail(w, http.StatusUnprocessableEntity, "The edit removes the whole recording.")
		return
	}
	key, err := renderKey(file, kept, s.renderSettings)
	if err != nil {
		log.Printf("render key %s/%s: %v", pid, rid, err)
		s.renderFail(w, http.StatusInternalServerError, "The server could not read the recording.")
		return
	}
	// The crossfades make the file shorter than the sum of the kept parts.
	rend, err := s.makeRender(pid, rid, key, file, kept, e.Source, pipeline.RenderedSeconds(kept, s.renderSettings))
	switch {
	case errors.Is(err, errRenderBusy):
		s.renderFail(w, http.StatusServiceUnavailable, "Too many renders are running. Try again later.")
		return
	case errors.Is(err, pipeline.ErrNoMP3Encoder):
		s.renderFail(w, http.StatusInternalServerError, err.Error()+".")
		return
	case errors.Is(err, context.DeadlineExceeded):
		s.renderFail(w, http.StatusGatewayTimeout, "The render took too long.")
		return
	case err != nil:
		s.renderFail(w, http.StatusInternalServerError, "The render failed.")
		return
	}
	s.render(w, "render-result", renderView{
		PID: pid, ID: rend.ID,
		Before: formatSeconds(rend.SourceSeconds), After: formatSeconds(rend.OutputSeconds),
	})
}

// makeRender returns the stored render with the given key. If there is none, it
// renders. Requests with the same key render once.
func (s *Server) makeRender(pid, rid, key, master string, kept []edl.Interval, source, output float64) (store.Render, error) {
	if rend, _, err := s.store.LoadRender(pid, key); err == nil {
		return rend, nil
	}
	return s.renders.do(pid+"/"+key, func() (store.Render, error) {
		// A render that ended while this request waited is stored now.
		if rend, _, err := s.store.LoadRender(pid, key); err == nil {
			return rend, nil
		}
		select {
		case s.renderSlot <- struct{}{}:
			defer func() { <-s.renderSlot }()
		default:
			return store.Render{}, errRenderBusy
		}
		tmp, err := s.store.NewRenderTemp(pid)
		if err != nil {
			log.Printf("render temp %s: %v", pid, err)
			return store.Render{}, err
		}
		// Remove the temporary folder on every way out, a panic included.
		// SaveRender renames it, so a saved render is not touched.
		defer os.RemoveAll(tmp)
		// The context does not depend on the request: a client that leaves must
		// not stop a render that other requests wait for.
		ctx, cancel := context.WithTimeout(context.Background(), s.renderTimeout)
		defer cancel()
		if err := s.renderer(ctx, master, kept, s.renderSettings, tmp); err != nil {
			log.Printf("render %s/%s: %v", pid, rid, err)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return store.Render{}, context.DeadlineExceeded
			}
			return store.Render{}, err
		}
		rend := store.Render{
			ID: key, Recording: rid,
			CrossfadeMS: s.renderSettings.CrossfadeMS, TargetLUFS: s.renderSettings.TargetLUFS,
			SourceSeconds: source, OutputSeconds: output, Created: time.Now().UTC(),
		}
		if err := s.store.SaveRender(pid, rend, tmp); err != nil {
			log.Printf("save render %s/%s: %v", pid, rid, err)
			return store.Render{}, err
		}
		return rend, nil
	})
}

// downloadFile maps a format value to a file name, a content type and an extension.
func downloadFile(format string) (file, contentType, ext string, ok bool) {
	switch format {
	case "wav":
		return store.RenderWAV, "audio/wav", ".wav", true
	case "mp3":
		return store.RenderMP3, "audio/mpeg", ".mp3", true
	}
	return "", "", "", false
}

// slug turns a project name into a safe ASCII file name part.
func slug(name string) string {
	var b strings.Builder
	dash := true
	for _, c := range strings.ToLower(name) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteRune(c)
			dash = false
		case !dash:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "render"
	}
	return out
}

// serveRender sends one file of a stored render. http.ServeContent gives the
// Range support. With attach set, the reply is a download.
func (s *Server) serveRender(w http.ResponseWriter, r *http.Request, format string, attach bool) {
	p, ok := s.getProject(w, r)
	if !ok {
		return
	}
	rend, dir, err := s.store.LoadRender(p.ID, r.PathValue("render_id"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "read failed", http.StatusInternalServerError)
		return
	}
	file, contentType, ext, ok := downloadFile(format)
	if !ok {
		http.Error(w, "format must be wav or mp3", http.StatusBadRequest)
		return
	}
	f, err := os.Open(filepath.Join(dir, file))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	if attach {
		// FormatMediaType quotes the name, so it cannot add a header.
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
			"filename": slug(p.Name) + "-" + rend.ID + ext,
		}))
	}
	http.ServeContent(w, r, "", rend.Created, f)
}

// downloadRender is GET /api/projects/{id}/renders/{render_id}/download?format=wav|mp3.
func (s *Server) downloadRender(w http.ResponseWriter, r *http.Request) {
	s.serveRender(w, r, r.URL.Query().Get("format"), true)
}

// streamRender sends the WAV file of a render for the audio element.
func (s *Server) streamRender(w http.ResponseWriter, r *http.Request) {
	s.serveRender(w, r, "wav", false)
}
