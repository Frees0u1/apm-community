package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/pipeline"
	"voiceover-studio/internal/store"
)

var idRe = regexp.MustCompile(`/renders/([0-9a-f]{16})/`)

// fakeRenderer counts its calls and records the last arguments.
type fakeRenderer struct {
	calls atomic.Int32
	// gate, when set, blocks each call until it closes.
	gate chan struct{}
	err  error

	mu       sync.Mutex
	kept     []edl.Interval
	settings pipeline.RenderSettings
}

func (f *fakeRenderer) render(ctx context.Context, master string, kept []edl.Interval, s pipeline.RenderSettings, dir string) error {
	f.calls.Add(1)
	f.mu.Lock()
	f.kept, f.settings = kept, s
	f.mu.Unlock()
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if f.err != nil {
		return f.err
	}
	body := []byte("RIFF" + strings.Repeat("w", 400))
	if err := os.WriteFile(filepath.Join(dir, store.RenderWAV), body, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, store.RenderMP3), []byte("ID3"+strings.Repeat("m", 400)), 0o644)
}

// renderEnv makes a project with one recording and a stored EDL. The server
// uses a counting fake renderer.
func renderEnv(t *testing.T) (e *env, f *fakeRenderer, pid, rid string) {
	t.Helper()
	e = newEnv(t)
	f = &fakeRenderer{}
	e.srv.renderer = f.render
	pid, rid = e.recording(t)
	saveEDL(t, e, pid, rid, fakeEDL())
	return e, f, pid, rid
}

func saveEDL(t *testing.T, e *env, pid, rid string, d edl.EDL) {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SaveEDL(pid, rid, b); err != nil {
		t.Fatal(err)
	}
}

func (e *env) renderPost(pid, rid string) *httptest.ResponseRecorder {
	return e.do(httptest.NewRequest("POST", "/projects/"+pid+"/recordings/"+rid+"/render", nil))
}

// renderID reads the render ID from the links of a result fragment.
func renderID(t *testing.T, body string) string {
	t.Helper()
	m := idRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no render id in %s", body)
	}
	return m[1]
}

func renderDirs(t *testing.T, e *env, pid string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.data, "projects", pid, "renders"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, en := range entries {
		names = append(names, en.Name())
	}
	return names
}

// AC-1, AC-6: the render applies the accepted segments only and the reply has the player,
// the two durations and the download links.
func TestRenderFragment(t *testing.T) {
	e, f, pid, rid := renderEnv(t)
	rec := e.renderPost(pid, rid)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	id := renderID(t, body)
	for _, want := range []string{
		"<audio controls",
		`src="/api/projects/` + pid + `/renders/` + id + `/stream"`,
		"处理前 0:10.0", "处理后 0:08.5",
		`href="/api/projects/` + pid + `/renders/` + id + `/download?format=wav"`,
		`href="/api/projects/` + pid + `/renders/` + id + `/download?format=mp3"`,
		"下载 WAV", "下载 MP3",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment lacks %q:\n%s", want, body)
		}
	}
	if f.calls.Load() != 1 {
		t.Fatalf("renderer calls = %d, want 1", f.calls.Load())
	}
	// The shortened pause 2-4 s keeps 0.5 s, so 2.25-3.75 s goes. The filler
	// suggestion at 6-6.2 s is not applied.
	want := []edl.Interval{{Start: 0, End: 2.25}, {Start: 3.75, End: 10}}
	if len(f.kept) != 2 || f.kept[0] != want[0] || f.kept[1] != want[1] {
		t.Errorf("kept = %v, want %v", f.kept, want)
	}
	if f.settings.CrossfadeMS != 20 || f.settings.TargetLUFS != -16 {
		t.Errorf("settings = %+v", f.settings)
	}
	if r, _, err := e.st.LoadRender(pid, id); err != nil || r.Recording != rid || r.SourceSeconds != 10 {
		t.Errorf("stored render = %+v, %v", r, err)
	}
}

// AC-4: the same EDL and settings give the same render and no second call.
func TestRenderCache(t *testing.T) {
	e, f, pid, rid := renderEnv(t)
	first := renderID(t, e.renderPost(pid, rid).Body.String())
	second := e.renderPost(pid, rid)
	if second.Code != http.StatusOK {
		t.Fatalf("status = %d", second.Code)
	}
	if got := renderID(t, second.Body.String()); got != first {
		t.Errorf("render id = %s, want %s", got, first)
	}
	if f.calls.Load() != 1 {
		t.Errorf("renderer calls = %d, want 1", f.calls.Load())
	}

	// A changed setting gives a new render.
	e.srv.renderSettings.CrossfadeMS = 25
	third := renderID(t, e.renderPost(pid, rid).Body.String())
	if third == first || f.calls.Load() != 2 {
		t.Errorf("after a setting change: id %s (first %s), calls %d", third, first, f.calls.Load())
	}
	e.srv.renderSettings.CrossfadeMS = 20
	e.srv.renderSettings.TargetLUFS = -18
	fourth := renderID(t, e.renderPost(pid, rid).Body.String())
	if fourth == first || fourth == third || f.calls.Load() != 3 {
		t.Errorf("after a loudness change: id %s, calls %d", fourth, f.calls.Load())
	}
	e.srv.renderSettings.TargetLUFS = -16

	// A changed EDL gives a new render.
	d := fakeEDL()
	d.Segments[0].Keep = 0.8
	saveEDL(t, e, pid, rid, d)
	fifth := renderID(t, e.renderPost(pid, rid).Body.String())
	if fifth == first || f.calls.Load() != 4 {
		t.Errorf("after an EDL change: id %s, calls %d", fifth, f.calls.Load())
	}
	// A suggestion that nobody accepted does not change the render.
	d = fakeEDL()
	d.Segments[1].End = 6.4
	saveEDL(t, e, pid, rid, d)
	if got := renderID(t, e.renderPost(pid, rid).Body.String()); got != first || f.calls.Load() != 4 {
		t.Errorf("after a suggestion change: id %s (first %s), calls %d", got, first, f.calls.Load())
	}
	// The old render is still there.
	if _, _, err := e.st.LoadRender(pid, first); err != nil {
		t.Error(err)
	}
}

// A changed master file gives a new render.
func TestRenderKeyFollowsMaster(t *testing.T) {
	e, f, pid, rid := renderEnv(t)
	first := renderID(t, e.renderPost(pid, rid).Body.String())
	dir, _ := e.st.RecordingDir(pid, rid)
	if err := os.WriteFile(filepath.Join(dir, "master.wav"), []byte("another master"), 0o644); err != nil {
		t.Fatal(err)
	}
	if second := renderID(t, e.renderPost(pid, rid).Body.String()); second == first || f.calls.Load() != 2 {
		t.Errorf("id %s (first %s), calls %d", second, first, f.calls.Load())
	}
}

// AC-5: two requests with the same key call the renderer once.
func TestRenderConcurrentSameKey(t *testing.T) {
	e, f, pid, rid := renderEnv(t)
	f.gate = make(chan struct{})
	const n = 4
	codes := make([]int, n)
	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := e.renderPost(pid, rid)
			codes[i] = rec.Code
			if m := idRe.FindStringSubmatch(rec.Body.String()); m != nil {
				ids[i] = m[1]
			}
		}()
	}
	wait(t, "the renderer starts", func() bool { return f.calls.Load() >= 1 })
	time.Sleep(50 * time.Millisecond) // the other requests join the running call
	close(f.gate)
	wg.Wait()
	if f.calls.Load() != 1 {
		t.Errorf("renderer calls = %d, want 1", f.calls.Load())
	}
	for i := 0; i < n; i++ {
		if codes[i] != http.StatusOK || ids[i] == "" || ids[i] != ids[0] {
			t.Errorf("request %d: status %d, id %q (first %q)", i, codes[i], ids[i], ids[0])
		}
	}
	if names := renderDirs(t, e, pid); len(names) != 1 {
		t.Errorf("renders folder = %v, want 1 entry", names)
	}
}

// AC-5: a failed render leaves no folder under renders/ and the next request can try again.
func TestRenderFailureLeavesNoFolder(t *testing.T) {
	e, f, pid, rid := renderEnv(t)
	f.err = errors.New("ffmpeg exploded at /secret/path")
	rec := e.renderPost(pid, rid)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret") || !strings.Contains(rec.Body.String(), "渲染失败。") {
		t.Errorf("body = %s", rec.Body)
	}
	if names := renderDirs(t, e, pid); len(names) != 0 {
		t.Errorf("renders folder = %v, want empty", names)
	}
	f.err = nil
	if rec := e.renderPost(pid, rid); rec.Code != http.StatusOK {
		t.Errorf("retry status = %d", rec.Code)
	}
	if f.calls.Load() != 2 {
		t.Errorf("renderer calls = %d, want 2", f.calls.Load())
	}
}

func TestRenderPanicIsAnError(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	e.srv.renderer = func(context.Context, string, []edl.Interval, pipeline.RenderSettings, string) error {
		panic("boom")
	}
	if rec := e.renderPost(pid, rid); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d", rec.Code)
	}
	if names := renderDirs(t, e, pid); len(names) != 0 {
		t.Errorf("renders folder after a panic = %v, want empty", names)
	}
	// The key is free again.
	if rec := e.renderPost(pid, rid); rec.Code != http.StatusInternalServerError {
		t.Errorf("second status = %d", rec.Code)
	}
}

func TestRenderTimeout(t *testing.T) {
	e, f, pid, rid := renderEnv(t)
	f.gate = make(chan struct{}) // never closes
	e.srv.renderTimeout = 50 * time.Millisecond
	rec := e.renderPost(pid, rid)
	if rec.Code != http.StatusGatewayTimeout || !strings.Contains(rec.Body.String(), "用时过长") {
		t.Errorf("status = %d: %s", rec.Code, rec.Body)
	}
	if names := renderDirs(t, e, pid); len(names) != 0 {
		t.Errorf("renders folder = %v, want empty", names)
	}
}

func TestRenderServerLimit(t *testing.T) {
	e, f, pid, rid := renderEnv(t)
	for i := 0; i < maxRenders; i++ {
		e.srv.renderSlot <- struct{}{}
	}
	rec := e.renderPost(pid, rid)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "渲染太多") {
		t.Errorf("status = %d: %s", rec.Code, rec.Body)
	}
	if f.calls.Load() != 0 {
		t.Error("the renderer ran although the server was full")
	}
	<-e.srv.renderSlot
	if rec := e.renderPost(pid, rid); rec.Code != http.StatusOK {
		t.Errorf("status = %d after a slot is free", rec.Code)
	}
}

func TestRenderRefusals(t *testing.T) {
	t.Run("no edl", func(t *testing.T) {
		e := newEnv(t)
		f := &fakeRenderer{}
		e.srv.renderer = f.render
		pid, rid := e.recording(t)
		rec := e.renderPost(pid, rid)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "请先查找停顿") {
			t.Errorf("status = %d: %s", rec.Code, rec.Body)
		}
		if f.calls.Load() != 0 {
			t.Error("the renderer ran")
		}
	})
	t.Run("no ffmpeg", func(t *testing.T) {
		e, _, pid, rid := renderEnv(t)
		e.srv.renderer = nil
		rec := e.renderPost(pid, rid)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "ffmpeg") {
			t.Errorf("status = %d: %s", rec.Code, rec.Body)
		}
	})
	t.Run("invalid edl", func(t *testing.T) {
		e, f, pid, rid := renderEnv(t)
		if err := e.st.SaveEDL(pid, rid, []byte(`{"version":1,"source_duration":10,"segments":[{"start":5,"end":2,"action":"cut"}]}`)); err != nil {
			t.Fatal(err)
		}
		if rec := e.renderPost(pid, rid); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("status = %d: %s", rec.Code, rec.Body)
		}
		if err := e.st.SaveEDL(pid, rid, []byte(`not json`)); err != nil {
			t.Fatal(err)
		}
		if rec := e.renderPost(pid, rid); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("status = %d: %s", rec.Code, rec.Body)
		}
		if f.calls.Load() != 0 {
			t.Error("the renderer ran")
		}
	})
	t.Run("everything removed", func(t *testing.T) {
		e, f, pid, rid := renderEnv(t)
		saveEDL(t, e, pid, rid, edl.EDL{Version: edl.Version, Source: 10, Segments: []edl.Segment{
			{Start: 0, End: 10, Action: edl.ActionCut, Reason: edl.ReasonLeadingSilence, Confidence: 1},
		}})
		rec := e.renderPost(pid, rid)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "整段录音") {
			t.Errorf("status = %d: %s", rec.Code, rec.Body)
		}
		if f.calls.Load() != 0 {
			t.Error("the renderer ran")
		}
	})
	t.Run("unknown ids", func(t *testing.T) {
		e, _, pid, rid := renderEnv(t)
		for _, p := range [][2]string{{pid, "0123456789abcdef"}, {"0123456789abcdef", rid}, {"short", rid}, {pid, "short"}, {pid, "ABCDEF0123456789"}} {
			if rec := e.renderPost(p[0], p[1]); rec.Code != http.StatusNotFound {
				t.Errorf("%v: status = %d", p, rec.Code)
			}
		}
	})
}

// The "After" value is the length of the file: each crossfade join takes off one crossfade.
func TestRenderAfterDurationCountsCrossfades(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	// 100 cuts of 0.5 s in a source of 200 s: 150 s are kept in 101 pieces, so 100 crossfade joins.
	d := edl.EDL{Version: edl.Version, Source: 200}
	for i := 0; i < 100; i++ {
		d.Segments = append(d.Segments, edl.Segment{
			Start: float64(2*i) + 1, End: float64(2*i) + 1.5,
			Action: edl.ActionCut, Reason: edl.ReasonPause, Confidence: 1,
		})
	}
	saveEDL(t, e, pid, rid, d)
	rec := e.renderPost(pid, rid)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	// The sum of the kept parts is 150 s (2:30.0). The file is 100 x 20 ms = 2 s shorter.
	if body := rec.Body.String(); !strings.Contains(body, "处理前 3:20.0") || !strings.Contains(body, "处理后 2:28.0") {
		t.Errorf("fragment: %s", body)
	}
	r, _, err := e.st.LoadRender(pid, renderID(t, rec.Body.String()))
	if err != nil {
		t.Fatal(err)
	}
	if r.OutputSeconds < 147.999 || r.OutputSeconds > 148.001 {
		t.Errorf("stored output seconds = %v, want 148", r.OutputSeconds)
	}
}

// A render error that names the encoder is safe to show.
func TestRenderNoMP3EncoderMessage(t *testing.T) {
	e, f, pid, rid := renderEnv(t)
	f.err = pipeline.ErrNoMP3Encoder
	rec := e.renderPost(pid, rid)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "libmp3lame") {
		t.Errorf("status = %d: %s", rec.Code, rec.Body)
	}
}

// AC-3: type, file name, Range and the error cases of the download route.
func TestDownloadRender(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	id := renderID(t, e.renderPost(pid, rid).Body.String())
	base := "/api/projects/" + pid + "/renders/" + id + "/download"

	for _, tc := range []struct{ format, typ, ext string }{
		{"wav", "audio/wav", ".wav"}, {"mp3", "audio/mpeg", ".mp3"},
	} {
		rec := e.get(base + "?format=" + tc.format)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", tc.format, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != tc.typ {
			t.Errorf("%s: content type = %q", tc.format, got)
		}
		cd := rec.Header().Get("Content-Disposition")
		if want := `attachment; filename=a-` + id + tc.ext; cd != want {
			t.Errorf("%s: content disposition = %q, want %q", tc.format, cd, want)
		}
		if rec.Header().Get("Accept-Ranges") != "bytes" {
			t.Errorf("%s: no Accept-Ranges", tc.format)
		}
		if rec.Body.Len() < 100 {
			t.Errorf("%s: body has %d bytes", tc.format, rec.Body.Len())
		}
	}

	req := httptest.NewRequest("GET", base+"?format=wav", nil)
	req.Header.Set("Range", "bytes=0-99")
	rec := e.do(req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Range"); !strings.HasPrefix(got, "bytes 0-99/") {
		t.Errorf("content range = %q", got)
	}
	if rec.Body.Len() != 100 || !strings.HasPrefix(rec.Body.String(), "RIFF") {
		t.Errorf("range body = %d bytes", rec.Body.Len())
	}
	req = httptest.NewRequest("GET", base+"?format=mp3", nil)
	req.Header.Set("Range", "bytes=0-99")
	if rec := e.do(req); rec.Code != http.StatusPartialContent {
		t.Errorf("mp3 range status = %d", rec.Code)
	}

	for _, q := range []string{"", "?format=ogg", "?format=WAV", "?format=wav,mp3", "?format=../x"} {
		if rec := e.get(base + q); rec.Code != http.StatusBadRequest {
			t.Errorf("format %q: status = %d, want 400", q, rec.Code)
		}
	}
}

func TestDownloadRenderNotFound(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	id := renderID(t, e.renderPost(pid, rid).Body.String())
	for _, p := range []string{
		"/api/projects/" + pid + "/renders/0123456789abcdef/download?format=wav",
		"/api/projects/" + pid + "/renders/" + strings.ToUpper(id) + "/download?format=wav",
		"/api/projects/" + pid + "/renders/short/download?format=wav",
		"/api/projects/" + pid + "/renders/..%2f..%2fproject.json/download?format=wav",
		"/api/projects/0123456789abcdef/renders/" + id + "/download?format=wav",
		"/api/projects/not-an-id/renders/" + id + "/download?format=wav",
		"/api/projects/0123456789abcdef/renders/" + id + "/stream",
		"/api/projects/" + pid + "/renders/0123456789abcdef/stream",
	} {
		if rec := e.get(p); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", p, rec.Code)
		}
	}
}

// A render from another project is not reachable through this project.
func TestDownloadRenderOtherProject(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	id := renderID(t, e.renderPost(pid, rid).Body.String())
	other := e.newProject(t, "B")
	if rec := e.get("/api/projects/" + other + "/renders/" + id + "/download?format=wav"); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

// The project name cannot add a header or break the file name.
func TestDownloadFileNameFromHostileName(t *testing.T) {
	e := newEnv(t)
	f := &fakeRenderer{}
	e.srv.renderer = f.render
	pid := e.newProject(t, "My \"voice\"\r\nX-Evil: 1; ../../é 日本語")
	if rec := e.do(uploadReq("/projects/"+pid+"/recordings", "audio/webm", []byte("data"))); rec.Code != http.StatusOK {
		t.Fatalf("upload status = %d", rec.Code)
	}
	p, _ := e.st.Get(pid)
	rid := p.Recordings[0].ID
	saveEDL(t, e, pid, rid, fakeEDL())
	id := renderID(t, e.renderPost(pid, rid).Body.String())
	rec := e.get("/api/projects/" + pid + "/renders/" + id + "/download?format=mp3")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Header().Get("X-Evil") != "" {
		t.Error("the project name added a header")
	}
	cd := rec.Header().Get("Content-Disposition")
	if want := "attachment; filename=my-voice-x-evil-1-"; !strings.HasPrefix(cd, want) || strings.ContainsAny(cd, "\r\n\"/\\") {
		t.Errorf("content disposition = %q", cd)
	}
	// A name with no ASCII letters falls back to a fixed word.
	if got := slug("日本語"); got != "render" {
		t.Errorf("slug = %q", got)
	}
	if got := slug(strings.Repeat("a", 100)); len(got) > 41 {
		t.Errorf("slug is %d long", len(got))
	}
}

func TestFormatSeconds(t *testing.T) {
	for _, tc := range []struct {
		in   float64
		want string
	}{
		{0, "0:00.0"}, {-3, "0:00.0"}, {8.5, "0:08.5"}, {59.94, "0:59.9"}, {59.96, "1:00.0"},
		{61.25, "1:01.3"}, {102.3, "1:42.3"}, {3599.99, "60:00.0"},
	} {
		if got := formatSeconds(tc.in); got != tc.want {
			t.Errorf("formatSeconds(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStreamRender(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	id := renderID(t, e.renderPost(pid, rid).Body.String())
	rec := e.get("/api/projects/" + pid + "/renders/" + id + "/stream")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/wav" {
		t.Fatalf("status = %d, type = %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != "" {
		t.Errorf("the stream has a content disposition: %q", cd)
	}
	req := httptest.NewRequest("GET", "/api/projects/"+pid+"/renders/"+id+"/stream", nil)
	req.Header.Set("Range", "bytes=10-19")
	if rec := e.do(req); rec.Code != http.StatusPartialContent {
		t.Errorf("range status = %d", rec.Code)
	}
}

// AC-6: the page has a Render control for each recording.
func TestProjectPageHasRender(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	rec := e.get("/projects/" + pid)
	body := rec.Body.String()
	for _, want := range []string{
		`hx-post="/projects/` + pid + `/recordings/` + rid + `/render"`,
		`hx-target="#render-out-` + rid + `"`,
		`id="render-out-` + rid + `"`,
		`hx-disabled-elt="this"`,
		">渲染</button>",
		"/static/render.js",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if rec := e.get("/static/render.js"); rec.Code != http.StatusOK {
		t.Errorf("render.js status = %d", rec.Code)
	}
}

// The "find pauses first" hint is hidden in the markup. render.js shows it
// when edl.json answers 404.
func TestRenderHintHiddenByDefault(t *testing.T) {
	e := newEnv(t)
	pid := e.newProject(t, "A")
	rec := e.do(uploadReq("/projects/"+pid+"/recordings", "audio/webm", []byte("data")))
	body := rec.Body.String()
	// Attributes keep a space between them, so the markup stays valid HTML.
	for _, want := range []string{`class="pauses" data-start=`, `class="review" data-preview=`} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment misses %q", want)
		}
	}
	i := strings.Index(body, `class="render-hint`)
	if i < 0 {
		t.Fatalf("fragment lacks the render hint: %s", body)
	}
	end := strings.Index(body[i:], ">")
	if !strings.Contains(body[i:i+end], "hidden") {
		t.Errorf("render hint is visible in the markup: %s", body[i:i+end])
	}
}

// After an upload, the new recording list has its Render control too.
func TestUploadFragmentHasRender(t *testing.T) {
	e := newEnv(t)
	pid := e.newProject(t, "A")
	rec := e.do(uploadReq("/projects/"+pid+"/recordings", "audio/webm", []byte("data")))
	if !strings.Contains(rec.Body.String(), `class="render-btn"`) {
		t.Errorf("fragment lacks the Render button: %s", rec.Body)
	}
}

// The whole path with real ffmpeg: render, play, download WAV and MP3, and cache.
func TestRenderEndToEnd(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not on PATH")
	}
	if out, _ := exec.Command(ffmpeg, "-hide_banner", "-encoders").Output(); !strings.Contains(string(out), "libmp3lame") {
		t.Skip("ffmpeg has no libmp3lame")
	}
	e := newEnv(t)
	pid, rid := e.recording(t)
	dir, _ := e.st.RecordingDir(pid, rid)
	master := filepath.Join(dir, "master.wav")
	if out, err := exec.Command(ffmpeg, "-nostdin", "-y", "-f", "lavfi", "-i",
		"aevalsrc='0.5*sin(2*PI*440*t)*(between(t,0,2)+between(t,5,8))':d=8:s=48000",
		"-ac", "1", "-c:a", "pcm_s16le", master).CombinedOutput(); err != nil {
		t.Fatalf("make master: %v\n%s", err, out)
	}
	saveEDL(t, e, pid, rid, edl.EDL{Version: edl.Version, Source: 8, Segments: []edl.Segment{
		{Start: 2, End: 5, Action: edl.ActionShorten, Keep: 0.4, Reason: edl.ReasonPause, Confidence: 1},
	}})

	rec := e.renderPost(pid, rid)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	id := renderID(t, rec.Body.String())
	if !strings.Contains(rec.Body.String(), "处理前 0:08.0") || !strings.Contains(rec.Body.String(), "处理后 0:05.4") {
		t.Errorf("durations: %s", rec.Body)
	}
	for _, format := range []string{"wav", "mp3"} {
		rec := e.get("/api/projects/" + pid + "/renders/" + id + "/download?format=" + format)
		if rec.Code != http.StatusOK || rec.Body.Len() < 1000 {
			t.Errorf("%s: status %d, %d bytes", format, rec.Code, rec.Body.Len())
		}
	}
	if b := e.get("/api/projects/" + pid + "/renders/" + id + "/download?format=wav").Body.Bytes(); len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		t.Error("the WAV download is not a WAV file")
	}
	// The second request returns the stored render.
	st, _ := os.Stat(filepath.Join(e.data, "projects", pid, "renders", id, store.RenderWAV))
	if again := e.renderPost(pid, rid); renderID(t, again.Body.String()) != id {
		t.Error("the second render has another id")
	}
	st2, _ := os.Stat(filepath.Join(e.data, "projects", pid, "renders", id, store.RenderWAV))
	if !st.ModTime().Equal(st2.ModTime()) {
		t.Error("the second request wrote the file again")
	}
}
