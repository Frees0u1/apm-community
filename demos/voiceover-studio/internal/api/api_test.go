package api

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/pipeline"
	"voiceover-studio/internal/provider"
	"voiceover-studio/internal/store"
	"voiceover-studio/web"
)

type env struct {
	srv  *Server
	h    http.Handler
	st   *store.Store
	data string
}

// fakeConvert writes a small master file, so the tests need no ffmpeg.
func fakeConvert(_ context.Context, src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, append([]byte("WAV:"), b...), 0o644)
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvLLM(t, "fake", &provider.FakeLLM{})
}

// newEnvLLM builds a test server with the given LLM provider.
func newEnvLLM(t *testing.T, llmName string, llm provider.LLM) *env {
	t.Helper()
	data := t.TempDir()
	st, err := store.New(data)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(web.FS, "none", nil, llmName, llm, st, "ffmpeg", "ffprobe", edl.Settings{MinPauseMS: 700, KeepPauseMS: 300, ThresholdDB: -40}, pipeline.RenderSettings{CrossfadeMS: 20, TargetLUFS: -16}, 120)
	if err != nil {
		t.Fatal(err)
	}
	s.convert = fakeConvert
	s.previewer = nil // a test that needs a preview sets its own previewer
	// A background job writes into the data folder. Wait for the jobs before
	// the folder goes away.
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for len(s.jobs.slot) != 0 {
			if time.Now().After(deadline) {
				t.Error("a detection job did not end")
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
	return &env{srv: s, h: s.Handler(), st: st, data: data}
}

func (e *env) do(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *env) get(path string) *httptest.ResponseRecorder {
	return e.do(httptest.NewRequest("GET", path, nil))
}

func (e *env) postForm(path string, v url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return e.do(req)
}

// postHTMX posts a form as htmx does, with the HX-Request header.
func (e *env) postHTMX(path string, v url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	return e.do(req)
}

func (e *env) newProject(t *testing.T, name string) string {
	t.Helper()
	rec := e.postForm("/projects", url.Values{"name": {name}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/projects/") {
		t.Fatalf("location = %q", loc)
	}
	return strings.TrimPrefix(loc, "/projects/")
}

// Every page declares Simplified Chinese.
func TestPagesDeclareChinese(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "Demo")
	for _, path := range []string{"/", "/settings", "/projects/" + id} {
		rec := e.get(path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `<html lang="zh-CN">`) {
			t.Errorf("%s lacks <html lang=\"zh-CN\">", path)
		}
	}
}

func uploadReq(path, mimeType string, content []byte) *http.Request {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="audio"; filename="take.webm"`)
	h.Set("Content-Type", mimeType)
	pw, _ := mw.CreatePart(h)
	pw.Write(content)
	mw.Close()
	req := httptest.NewRequest("POST", path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func TestIndex(t *testing.T) {
	e := newEnv(t)
	rec := e.get("/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<title>配音工作室</title>") {
		t.Errorf("title missing: %s", body)
	}
	if !strings.Contains(body, "<code>fake</code>") {
		t.Errorf("provider name missing: %s", body)
	}
	if !strings.Contains(body, `href="/settings"`) {
		t.Errorf("settings link missing: %s", body)
	}
}

func TestStatic(t *testing.T) {
	e := newEnv(t)
	for _, f := range []string{"style.css", "recorder.js", "teleprompter.js"} {
		rec := e.get("/static/" + f)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", f, rec.Code)
		}
	}
}

func TestUnknownPath(t *testing.T) {
	e := newEnv(t)
	rec := e.get("/nope")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
}

// deadListenerURL returns a base URL where nothing listens.
func deadListenerURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return "http://" + addr + "/v1"
}

func TestNoServerStartAndSettings(t *testing.T) {
	llm, err := provider.NewLLM(provider.LLMOptions{
		Name: provider.NameOpenAICompatible, BaseURL: deadListenerURL(t), Model: "m", Timeout: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvLLM(t, "openai_compatible", llm)

	if rec := e.get("/"); rec.Code != http.StatusOK {
		t.Fatalf("start page status = %d", rec.Code)
	}

	rec := e.get("/settings")
	if rec.Code != http.StatusOK {
		t.Fatalf("settings status = %d", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "不可用") || strings.Contains(body, ">可用<") {
		t.Errorf("want 不可用: %s", body)
	}
	if d := e.srv.probe(httptest.NewRequest("GET", "/settings", nil)); d.LLMAvailable {
		t.Errorf("LLMAvailable = true, want false")
	}
}

func TestSettingsNoneProvider(t *testing.T) {
	llm, err := provider.NewLLM(provider.LLMOptions{Name: provider.NameNone})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvLLM(t, "none", llm)
	rec := e.get("/settings")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "不可用") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSettingsListsModels(t *testing.T) {
	e := newEnvLLM(t, "fake", &provider.FakeLLM{ModelList: []string{"llama3", "qwen"}})
	rec := e.get("/settings")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "<code>llama3</code>") || !strings.Contains(body, "<code>qwen</code>") {
		t.Fatalf("status %d: %s", rec.Code, body)
	}
	if strings.Contains(body, "不可用") || !strings.Contains(body, ">可用<") {
		t.Errorf("must say 可用, not 不可用: %s", body)
	}
	if d := e.srv.probe(httptest.NewRequest("GET", "/settings", nil)); !d.LLMAvailable || len(d.Models) != 2 {
		t.Errorf("data = %+v", d)
	}
}

func TestSettingsModelsError(t *testing.T) {
	e := newEnvLLM(t, "fake", &provider.FakeLLM{ModelsErr: errors.New("down")})
	if rec := e.get("/settings"); !strings.Contains(rec.Body.String(), "不可用") {
		t.Errorf("body: %s", rec.Body.String())
	}
}

func TestSettingsFallsBackToModelsEndpoint(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"fallback-model"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer up.Close()
	llm, err := provider.NewLLM(provider.LLMOptions{
		Name: provider.NameOpenAICompatible, BaseURL: up.URL + "/v1", Model: "m", Timeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvLLM(t, "openai_compatible", llm)
	if body := e.get("/settings").Body.String(); !strings.Contains(body, "fallback-model") {
		t.Errorf("body: %s", body)
	}
}

func TestCreateProjectAndList(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "My <b>show</b>")
	rec := e.get("/")
	if !strings.Contains(rec.Body.String(), "/projects/"+id) {
		t.Errorf("list misses the project: %s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "<b>show</b>") {
		t.Errorf("name is not escaped")
	}
	if rec := e.postForm("/projects", url.Values{"name": {"  "}}); rec.Code != http.StatusBadRequest {
		t.Errorf("empty name status = %d", rec.Code)
	}
}

// A server-side failure returns 500 and a fixed text, without the data folder path.
func TestCreateProjectServerError(t *testing.T) {
	e := newEnv(t)
	root := filepath.Join(e.data, "projects")
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := e.postForm("/projects", url.Values{"name": {"A"}})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), e.data) {
		t.Errorf("body leaks the data folder: %s", rec.Body)
	}
}

func TestSaveScriptAndPage(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "A")
	rec := e.postHTMX("/projects/"+id+"/script", url.Values{"script": {"Hello <script>x</script> world"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	p, err := e.st.Get(id)
	if err != nil || p.Script != "Hello <script>x</script> world" {
		t.Fatalf("project = %+v, %v", p, err)
	}
	page := e.get("/projects/" + id)
	if page.Code != http.StatusOK {
		t.Fatalf("page status = %d", page.Code)
	}
	if strings.Contains(page.Body.String(), "<script>x</script>") {
		t.Errorf("script text is not escaped")
	}
	if !strings.Contains(page.Body.String(), "&lt;script&gt;x&lt;/script&gt;") {
		t.Errorf("escaped script text missing")
	}
}

func TestUploadAllowedTypes(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "A")
	cases := []struct{ mime, ext string }{
		{"audio/webm;codecs=opus", ".webm"},
		{"audio/mp4", ".mp4"},
		{"video/webm", ".webm"},
	}
	for _, c := range cases {
		rec := e.do(uploadReq("/projects/"+id+"/recordings", c.mime, []byte("data")))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d: %s", c.mime, rec.Code, rec.Body)
		}
	}
	p, _ := e.st.Get(id)
	if len(p.Recordings) != 3 {
		t.Fatalf("recordings = %d", len(p.Recordings))
	}
	r := p.Recordings[0]
	dir := filepath.Join(e.data, "projects", id, "recordings", r.ID)
	if _, err := os.Stat(filepath.Join(dir, "original.webm")); err != nil {
		t.Errorf("original missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "master.wav")); err != nil {
		t.Errorf("master missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.data, "projects", id, "project.json")); err != nil {
		t.Errorf("project.json missing: %v", err)
	}
	rec := e.get("/projects/" + id + "/recordings/" + r.ID + "/master.wav")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/wav" || rec.Body.String() != "WAV:data" {
		t.Errorf("master reply = %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
}

func TestUploadRefusals(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "A")
	up := "/projects/" + id + "/recordings"

	if rec := e.do(uploadReq(up, "text/plain", []byte("x"))); rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("unknown MIME status = %d", rec.Code)
	}

	e.srv.maxUpload = 1024
	if rec := e.do(uploadReq(up, "audio/webm", bytes.Repeat([]byte("a"), 4096))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized status = %d", rec.Code)
	}
	e.srv.maxUpload = maxUpload

	// Malformed and unknown IDs.
	for _, bad := range []string{"not-an-id", "zzzz", "0123456789abcdef", "ABCDEF0123456789"} {
		if rec := e.do(uploadReq("/projects/"+bad+"/recordings", "audio/webm", []byte("x"))); rec.Code != http.StatusNotFound {
			t.Errorf("project %q status = %d", bad, rec.Code)
		}
		if rec := e.get("/projects/" + bad); rec.Code != http.StatusNotFound {
			t.Errorf("page %q status = %d", bad, rec.Code)
		}
		if rec := e.postForm("/projects/"+bad+"/script", url.Values{"script": {"x"}}); rec.Code != http.StatusNotFound {
			t.Errorf("script %q status = %d", bad, rec.Code)
		}
		if rec := e.get("/projects/" + id + "/recordings/" + bad + "/master.wav"); rec.Code != http.StatusNotFound {
			t.Errorf("master %q status = %d", bad, rec.Code)
		}
	}

	// A refused upload leaves no recording behind.
	p, _ := e.st.Get(id)
	if len(p.Recordings) != 0 {
		t.Errorf("recordings = %d", len(p.Recordings))
	}
	entries, _ := os.ReadDir(filepath.Join(e.data, "projects", id, "recordings"))
	if len(entries) != 0 {
		t.Errorf("leftover folders: %d", len(entries))
	}
}

func TestUploadConvertFails(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "A")
	e.srv.convert = func(context.Context, string, string) error { return errors.New("boom") }
	rec := e.do(uploadReq("/projects/"+id+"/recordings", "audio/webm", []byte("x")))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d", rec.Code)
	}
	entries, _ := os.ReadDir(filepath.Join(e.data, "projects", id, "recordings"))
	if len(entries) != 0 {
		t.Errorf("leftover folders: %d", len(entries))
	}
}

func TestUploadWithoutFfmpeg(t *testing.T) {
	e := newEnv(t)
	id := e.newProject(t, "A")
	e.srv.convert = nil
	rec := e.do(uploadReq("/projects/"+id+"/recordings", "audio/webm", []byte("x")))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
	if page := e.get("/projects/" + id); page.Code != http.StatusOK {
		t.Fatalf("page status = %d", page.Code)
	}
}
