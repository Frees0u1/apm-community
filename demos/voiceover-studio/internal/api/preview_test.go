package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const wantCache = "private, max-age=31536000, immutable"

// countingPreviewer writes "FLAC:" and the master bytes, and counts the runs.
type countingPreviewer struct {
	n   atomic.Int32
	err error
}

func (c *countingPreviewer) run(_ context.Context, master, dst string) error {
	c.n.Add(1)
	if c.err != nil {
		return c.err
	}
	b, err := os.ReadFile(master)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, append([]byte("FLAC:"), b...), 0o644)
}

// uploadOne uploads one recording and returns the preview path and the recording folder.
func uploadOne(t *testing.T, e *env) (path, dir string) {
	t.Helper()
	id := e.newProject(t, "A")
	if rec := e.do(uploadReq("/projects/"+id+"/recordings", "audio/webm", []byte("data"))); rec.Code != http.StatusOK {
		t.Fatalf("upload status = %d: %s", rec.Code, rec.Body)
	}
	p, err := e.st.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	rid := p.Recordings[0].ID
	return "/projects/" + id + "/recordings/" + rid + "/preview", filepath.Join(e.data, "projects", id, "recordings", rid)
}

func TestUploadMakesPreview(t *testing.T) {
	e := newEnv(t)
	c := &countingPreviewer{}
	e.srv.previewer = c.run
	path, dir := uploadOne(t, e)
	if c.n.Load() != 1 {
		t.Fatalf("encodes after upload = %d, want 1", c.n.Load())
	}
	if _, err := os.Stat(filepath.Join(dir, "preview.flac")); err != nil {
		t.Errorf("preview missing: %v", err)
	}
	rec := e.get(path)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/flac" || rec.Body.String() != "FLAC:WAV:data" {
		t.Errorf("preview reply = %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
	if c.n.Load() != 1 {
		t.Errorf("encodes after request = %d, want 1", c.n.Load())
	}
}

func TestUploadSurvivesFailedPreview(t *testing.T) {
	e := newEnv(t)
	c := &countingPreviewer{err: errors.New("boom")}
	e.srv.previewer = c.run
	_, dir := uploadOne(t, e) // fails the test when the upload is not 200
	if _, err := os.Stat(filepath.Join(dir, "master.wav")); err != nil {
		t.Errorf("master missing: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, en := range entries {
		if en.Name() != "master.wav" && en.Name() != "original.webm" {
			t.Errorf("unexpected file %q after a failed encode", en.Name())
		}
	}
}

func TestPreviewHeaders(t *testing.T) {
	e := newEnv(t)
	e.srv.previewer = (&countingPreviewer{}).run
	path, _ := uploadOne(t, e)
	master := path[:len(path)-len("preview")] + "master.wav"
	for _, c := range []struct {
		path, typ string
		size      int
	}{
		{path, "audio/flac", len("FLAC:WAV:data")},
		{master, "audio/wav", len("WAV:data")},
	} {
		rec := e.get(c.path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", c.path, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != wantCache {
			t.Errorf("%s: Cache-Control = %q", c.path, got)
		}
		if got := rec.Header().Get("Content-Type"); got != c.typ {
			t.Errorf("%s: Content-Type = %q, want %q", c.path, got, c.typ)
		}
		if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(c.size) {
			t.Errorf("%s: Content-Length = %q, want %d", c.path, got, c.size)
		}
	}
}

// A recording from before this change has no preview. The first request makes
// it, and parallel requests make it once.
func TestPreviewLazyCreationRunsOnce(t *testing.T) {
	e := newEnv(t)
	path, dir := uploadOne(t, e) // previewer is nil: no preview yet
	if _, err := os.Stat(filepath.Join(dir, "preview.flac")); err == nil {
		t.Fatal("preview exists before the first request")
	}
	c := &countingPreviewer{}
	e.srv.previewer = c.run
	const n = 8
	var wg sync.WaitGroup
	codes := make([]int, n)
	bodies := make([]string, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := e.get(path)
			codes[i], bodies[i] = rec.Code, rec.Body.String()
		}()
	}
	wg.Wait()
	if c.n.Load() != 1 {
		t.Errorf("encodes = %d, want 1", c.n.Load())
	}
	for i := range n {
		if codes[i] != http.StatusOK || bodies[i] != "FLAC:WAV:data" {
			t.Errorf("request %d = %d %q", i, codes[i], bodies[i])
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, en := range entries {
		if filepath.Ext(en.Name()) == ".tmp" {
			t.Errorf("temp file %q left behind", en.Name())
		}
	}
}

func TestPreviewFallsBackToMaster(t *testing.T) {
	cases := map[string]Previewer{
		"no ffmpeg":     nil,
		"encode failed": (&countingPreviewer{err: errors.New("boom")}).run,
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			path, dir := uploadOne(t, e)
			e.srv.previewer = p
			rec := e.get(path)
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/wav" || rec.Body.String() != "WAV:data" {
				t.Errorf("reply = %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
			}
			// The preview may exist later at this URL, so the browser must not keep the WAV.
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			if _, err := os.Stat(filepath.Join(dir, "preview.flac")); err == nil {
				t.Error("a failed encode left a preview file")
			}
			entries, _ := os.ReadDir(dir)
			for _, en := range entries {
				if filepath.Ext(en.Name()) == ".tmp" {
					t.Errorf("temp file %q left behind", en.Name())
				}
			}
		})
	}
}

func TestPreviewNotFound(t *testing.T) {
	e := newEnv(t)
	e.srv.previewer = (&countingPreviewer{}).run
	path, dir := uploadOne(t, e)
	id := path[len("/projects/"):][:16]
	for _, p := range []string{
		"/projects/" + id + "/recordings/0123456789abcdef/preview",       // unknown recording
		"/projects/0123456789abcdef/recordings/0123456789abcdef/preview", // unknown project
		"/projects/" + id + "/recordings/..%2f..%2fproject.json/preview", // bad ID
		"/projects/not-an-id/recordings/0123456789abcdef/preview",        // bad project ID
	} {
		if rec := e.get(p); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", p, rec.Code)
		}
	}
	// A recording folder without master.wav answers 404 too.
	if err := os.Remove(filepath.Join(dir, "master.wav")); err != nil {
		t.Fatal(err)
	}
	if rec := e.get(path); rec.Code != http.StatusNotFound {
		t.Errorf("no master: status = %d, want 404", rec.Code)
	}
}

// idsOf returns the project and recording IDs of a preview path.
func idsOf(path string) (pid, rid string) {
	parts := strings.Split(path, "/")
	return parts[2], parts[4]
}

// The encode must not stop when the request that started it ends.
func TestPreviewEncodeSurvivesRequestCancel(t *testing.T) {
	e := newEnv(t)
	path, dir := uploadOne(t, e)
	pid, rid := idsOf(path)
	ctx, cancel := context.WithCancel(context.Background())
	started, release := make(chan struct{}), make(chan struct{})
	e.srv.previewer = func(c context.Context, master, dst string) error {
		close(started)
		<-release
		if err := c.Err(); err != nil {
			return err
		}
		return os.WriteFile(dst, []byte("FLAC"), 0o644)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.srv.ensurePreview(ctx, pid, rid, dir)
		done <- err
	}()
	<-started
	cancel()
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("ensurePreview after cancel: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "preview.flac")); err != nil {
		t.Errorf("preview missing: %v", err)
	}
}

// A request that ended before it got the lock starts no encode.
func TestPreviewEndedRequestStartsNoEncode(t *testing.T) {
	e := newEnv(t)
	path, dir := uploadOne(t, e)
	pid, rid := idsOf(path)
	c := &countingPreviewer{}
	e.srv.previewer = c.run
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.srv.ensurePreview(ctx, pid, rid, dir); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if c.n.Load() != 0 {
		t.Errorf("encodes = %d, want 0", c.n.Load())
	}
}

// Requests that wait behind a failed encode send the fallback and run no new encode.
func TestPreviewFailureIsNotRetriedAtOnce(t *testing.T) {
	e := newEnv(t)
	path, _ := uploadOne(t, e)
	c := &countingPreviewer{err: errors.New("boom")}
	e.srv.previewer = c.run
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := e.get(path); rec.Code != http.StatusOK || rec.Body.String() != "WAV:data" {
				t.Errorf("reply = %d %q", rec.Code, rec.Body)
			}
		}()
	}
	wg.Wait()
	if c.n.Load() != 1 {
		t.Errorf("encodes = %d, want 1", c.n.Load())
	}
	// After the retry time, the next request tries again and can succeed.
	old := previewRetryAfter
	previewRetryAfter = 0
	defer func() { previewRetryAfter = old }()
	c.err = nil
	rec := e.get(path)
	if rec.Header().Get("Content-Type") != "audio/flac" || c.n.Load() != 2 {
		t.Errorf("retry = %q after %d encodes", rec.Header().Get("Content-Type"), c.n.Load())
	}
}

// A crash in the middle of an encode leaves a temp file. The next encode removes it.
func TestPreviewRemovesStaleTemp(t *testing.T) {
	e := newEnv(t)
	path, dir := uploadOne(t, e)
	stale := filepath.Join(dir, "preview-1.tmp")
	if err := os.WriteFile(stale, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.srv.previewer = (&countingPreviewer{}).run
	if rec := e.get(path); rec.Header().Get("Content-Type") != "audio/flac" {
		t.Fatalf("reply = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale temp file still there: %v", err)
	}
}
