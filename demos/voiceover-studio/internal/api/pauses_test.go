package api

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/provider"
)

// fakeEDL is the result of the fake detector: one shortened pause.
func fakeEDL() edl.EDL {
	return edl.EDL{
		Version: edl.Version, Source: 10,
		Settings: edl.Settings{MinPauseMS: 700, KeepPauseMS: 300, ThresholdDB: -40},
		Segments: []edl.Segment{
			{Start: 2, End: 4, Action: edl.ActionShorten, Keep: 0.5, Reason: edl.ReasonPause, Confidence: 1},
			{Start: 6, End: 6.2, Action: edl.ActionCut, Reason: edl.ReasonFillerCandidate, Confidence: 0.3, Suggestion: true},
		},
	}
}

// recording makes a project with one recording and returns the ids.
func (e *env) recording(t *testing.T) (pid, rid string) {
	t.Helper()
	pid = e.newProject(t, "A")
	if rec := e.do(uploadReq("/projects/"+pid+"/recordings", "audio/webm", []byte("data"))); rec.Code != http.StatusOK {
		t.Fatalf("upload status = %d", rec.Code)
	}
	p, _ := e.st.Get(pid)
	return pid, p.Recordings[0].ID
}

type sseEvent struct{ Name, Data string }

// readEvents reads events from the stream until it ends or the test times out.
func readEvents(t *testing.T, resp *http.Response) []sseEvent {
	t.Helper()
	var out []sseEvent
	var cur sseEvent
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			cur.Name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			cur.Data = strings.TrimPrefix(line, "data: ")
		case line == "" && cur.Name != "":
			out = append(out, cur)
			cur = sseEvent{}
		}
	}
	return out
}

func post(t *testing.T, url string) *http.Response {
	t.Helper()
	resp, err := http.Post(url, "application/x-www-form-urlencoded", nil)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func wait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// AC-7: start, stream progress then done, store the EDL.
func TestPausesJobAndEvents(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	release := make(chan struct{})
	started := make(chan struct{})
	e.srv.detect = func(_ context.Context, file string, progress func(float64)) (edl.EDL, error) {
		if filepath.Base(file) != "master.wav" {
			t.Errorf("detector got %s", file)
		}
		progress(0.25)
		close(started)
		<-release
		progress(0.75)
		return fakeEDL(), nil
	}
	ts := httptest.NewServer(e.h)
	defer ts.Close()
	base := ts.URL + "/projects/" + pid + "/recordings/" + rid

	// No EDL and no job yet.
	if resp, _ := http.Get(base + "/edl.json"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("edl before detection = %d", resp.StatusCode)
	}
	if resp, _ := http.Get(base + "/pauses/events"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("events without a job = %d", resp.StatusCode)
	}

	resp := post(t, base+"/pauses")
	var body struct {
		Started bool
		State   string
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted || !body.Started || body.State != "running" {
		t.Fatalf("start = %d %+v", resp.StatusCode, body)
	}
	<-started

	ev, err := http.Get(base + "/pauses/events")
	if err != nil {
		t.Fatal(err)
	}
	defer ev.Body.Close()
	if ct := ev.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("content type = %q", ct)
	}
	go func() { time.Sleep(50 * time.Millisecond); close(release) }()
	events := readEvents(t, ev)
	if len(events) < 2 {
		t.Fatalf("events = %+v", events)
	}
	if events[0].Name != "progress" || !strings.Contains(events[0].Data, `"progress":0.25`) {
		t.Errorf("first event = %+v (a late subscriber gets the current state first)", events[0])
	}
	last := events[len(events)-1]
	if last.Name != "done" {
		t.Fatalf("last event = %+v", last)
	}
	for _, x := range events[:len(events)-1] {
		if x.Name != "progress" {
			t.Errorf("event before done = %+v", x)
		}
	}
	var sum PauseSummary
	if err := json.Unmarshal([]byte(last.Data), &sum); err != nil {
		t.Fatal(err)
	}
	// Removed: shorten 2..4 keeping 0.5 removes 1.5 s. The suggestion is not counted.
	if sum.Segments != 2 || sum.Suggestions != 1 || sum.RemovedSeconds != 1.5 || sum.SourceSeconds != 10 || sum.OutputSeconds != 8.5 {
		t.Errorf("summary = %+v", sum)
	}

	// The EDL is stored and served.
	resp, err = http.Get(base + "/edl.json")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got edl.EDL
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("edl.json = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || len(got.Segments) != 2 {
		t.Fatalf("edl = %+v, %v", got, err)
	}

	// A subscriber that joins after the end gets done at once.
	ev2, err := http.Get(base + "/pauses/events")
	if err != nil {
		t.Fatal(err)
	}
	defer ev2.Body.Close()
	if late := readEvents(t, ev2); len(late) != 1 || late[0].Name != "done" {
		t.Errorf("late events = %+v", late)
	}
}

// AC-7: a second start while a job runs does not start a second detector.
func TestPausesSecondStartDoesNotRunTwice(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	var calls atomic.Int32
	release := make(chan struct{})
	e.srv.detect = func(context.Context, string, func(float64)) (edl.EDL, error) {
		calls.Add(1)
		<-release
		return fakeEDL(), nil
	}
	ts := httptest.NewServer(e.h)
	defer ts.Close()
	url := ts.URL + "/projects/" + pid + "/recordings/" + rid + "/pauses"

	const n = 8
	var wg sync.WaitGroup
	var startedCount atomic.Int32
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp := post(t, url)
			defer resp.Body.Close()
			var body struct{ Started bool }
			_ = json.NewDecoder(resp.Body).Decode(&body)
			if resp.StatusCode != http.StatusAccepted {
				t.Errorf("status = %d", resp.StatusCode)
			}
			if body.Started {
				startedCount.Add(1)
			}
		}()
	}
	wg.Wait()
	if startedCount.Load() != 1 {
		t.Errorf("%d requests started a job, want 1", startedCount.Load())
	}
	wait(t, "detector call", func() bool { return calls.Load() >= 1 })
	close(release)
	wait(t, "job end", func() bool {
		st, _ := e.srv.jobs.get(jobKey(pid, rid)).snapshot()
		return st.State == stateDone
	})
	if calls.Load() != 1 {
		t.Errorf("detector ran %d times, want 1", calls.Load())
	}

	// After the end, a new start runs a new job.
	e.srv.detect = func(context.Context, string, func(float64)) (edl.EDL, error) {
		calls.Add(1)
		return fakeEDL(), nil
	}
	resp := post(t, url)
	resp.Body.Close()
	wait(t, "second job", func() bool { return calls.Load() == 2 })
}

// A client that leaves does not stop the job, and the stream handler ends.
func TestPausesClientDisconnect(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseJob := func() { releaseOnce.Do(func() { close(release) }) }
	e.srv.detect = func(ctx context.Context, _ string, progress func(float64)) (edl.EDL, error) {
		progress(0.5)
		select {
		case <-release:
		case <-ctx.Done():
			return edl.EDL{}, ctx.Err()
		}
		return fakeEDL(), nil
	}
	// The wrapper reports when a stream handler returns.
	handlerEnded := make(chan struct{}, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.h.ServeHTTP(w, r)
		if strings.HasSuffix(r.URL.Path, "/pauses/events") {
			handlerEnded <- struct{}{}
		}
	}))
	defer ts.Close()
	defer releaseJob() // runs before ts.Close, so a failed test does not hang
	base := ts.URL + "/projects/" + pid + "/recordings/" + rid
	post(t, base+"/pauses").Body.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", base+"/pauses/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(resp.Body)
	if line, _ := br.ReadString('\n'); !strings.HasPrefix(line, "event: progress") {
		t.Fatalf("first line = %q", line)
	}
	cancel()
	resp.Body.Close()

	// The job is still blocked, so only the disconnect can end the handler.
	select {
	case <-handlerEnded:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream handler did not end after the client left")
	}
	if st, _ := e.srv.jobs.get(jobKey(pid, rid)).snapshot(); st.State != stateRunning {
		t.Fatalf("job state after the disconnect = %q, want running", st.State)
	}

	// The job is not tied to the client: it still finishes.
	releaseJob()
	wait(t, "job end", func() bool {
		st, _ := e.srv.jobs.get(jobKey(pid, rid)).snapshot()
		return st.State == stateDone
	})
}

// The job has one time limit. When it runs out, the user gets the message
// for a timeout, not the one for a failed run.
func TestPausesJobTimeout(t *testing.T) {
	e := newEnv(t)
	e.srv.jobTimeout = 50 * time.Millisecond
	pid, rid := e.recording(t)
	e.srv.detect = func(ctx context.Context, _ string, _ func(float64)) (edl.EDL, error) {
		<-ctx.Done()
		return edl.EDL{}, ctx.Err()
	}
	ts := httptest.NewServer(e.h)
	defer ts.Close()
	base := ts.URL + "/projects/" + pid + "/recordings/" + rid
	post(t, base+"/pauses").Body.Close()
	wait(t, "job end", func() bool {
		st, _ := e.srv.jobs.get(jobKey(pid, rid)).snapshot()
		return st.State == stateError
	})
	ev, err := http.Get(base + "/pauses/events")
	if err != nil {
		t.Fatal(err)
	}
	defer ev.Body.Close()
	events := readEvents(t, ev)
	if len(events) != 1 || events[0].Name != "error" || !strings.Contains(events[0].Data, "用时过长") {
		t.Fatalf("events = %+v", events)
	}
}

func TestPausesDetectorError(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	e.srv.detect = func(context.Context, string, func(float64)) (edl.EDL, error) {
		return edl.EDL{}, errors.New("secret path " + e.data)
	}
	ts := httptest.NewServer(e.h)
	defer ts.Close()
	base := ts.URL + "/projects/" + pid + "/recordings/" + rid
	post(t, base+"/pauses").Body.Close()
	wait(t, "job end", func() bool {
		st, _ := e.srv.jobs.get(jobKey(pid, rid)).snapshot()
		return st.State == stateError
	})
	ev, err := http.Get(base + "/pauses/events")
	if err != nil {
		t.Fatal(err)
	}
	defer ev.Body.Close()
	events := readEvents(t, ev)
	if len(events) != 1 || events[0].Name != "error" {
		t.Fatalf("events = %+v", events)
	}
	if strings.Contains(events[0].Data, e.data) {
		t.Errorf("error event leaks the data folder: %s", events[0].Data)
	}
	if resp, _ := http.Get(base + "/edl.json"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("edl after an error = %d", resp.StatusCode)
	}
}

func TestPausesDetectorPanic(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	e.srv.detect = func(context.Context, string, func(float64)) (edl.EDL, error) { panic("boom") }
	ts := httptest.NewServer(e.h)
	defer ts.Close()
	post(t, ts.URL+"/projects/"+pid+"/recordings/"+rid+"/pauses").Body.Close()
	wait(t, "job end", func() bool {
		st, _ := e.srv.jobs.get(jobKey(pid, rid)).snapshot()
		return st.State == stateError
	})
	// The slot is free again.
	wait(t, "slot release", func() bool { return len(e.srv.jobs.slot) == 0 })
}

func TestPausesRefusals(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	e.srv.detect = func(context.Context, string, func(float64)) (edl.EDL, error) { return fakeEDL(), nil }

	for _, bad := range []string{"not-an-id", "0123456789abcdef", "ABCDEF0123456789"} {
		if rec := e.do(httptest.NewRequest("POST", "/projects/"+pid+"/recordings/"+bad+"/pauses", nil)); rec.Code != http.StatusNotFound {
			t.Errorf("start with rid %q = %d", bad, rec.Code)
		}
		if rec := e.do(httptest.NewRequest("GET", "/projects/"+pid+"/recordings/"+bad+"/pauses/events", nil)); rec.Code != http.StatusNotFound {
			t.Errorf("events with rid %q = %d", bad, rec.Code)
		}
		if rec := e.do(httptest.NewRequest("GET", "/projects/"+pid+"/recordings/"+bad+"/edl.json", nil)); rec.Code != http.StatusNotFound {
			t.Errorf("edl with rid %q = %d", bad, rec.Code)
		}
		if rec := e.do(httptest.NewRequest("POST", "/projects/"+bad+"/recordings/"+rid+"/pauses", nil)); rec.Code != http.StatusNotFound {
			t.Errorf("start with pid %q = %d", bad, rec.Code)
		}
	}

	e.srv.detect = nil
	if rec := e.do(httptest.NewRequest("POST", "/projects/"+pid+"/recordings/"+rid+"/pauses", nil)); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("start without ffprobe = %d", rec.Code)
	}
}

// The server limit: more running jobs than slots return 503.
func TestPausesServerLimit(t *testing.T) {
	e := newEnv(t)
	release := make(chan struct{})
	e.srv.detect = func(context.Context, string, func(float64)) (edl.EDL, error) {
		<-release
		return fakeEDL(), nil
	}
	defer close(release)
	var codes []int
	for i := 0; i < maxJobs+1; i++ {
		pid, rid := e.recording(t)
		rec := e.do(httptest.NewRequest("POST", "/projects/"+pid+"/recordings/"+rid+"/pauses", nil))
		codes = append(codes, rec.Code)
	}
	for i, c := range codes {
		want := http.StatusAccepted
		if i == maxJobs {
			want = http.StatusServiceUnavailable
		}
		if c != want {
			t.Errorf("start %d = %d, want %d", i, c, want)
		}
	}
}

// AC-6 at the API level: detection leaves master.wav and the original unchanged.
func TestPausesLeaveFilesUnchanged(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	dir := filepath.Join(e.data, "projects", pid, "recordings", rid)
	sum := func() [2][32]byte {
		var out [2][32]byte
		for i, n := range []string{"master.wav", "original.webm"} {
			b, err := os.ReadFile(filepath.Join(dir, n))
			if err != nil {
				t.Fatal(err)
			}
			out[i] = sha256.Sum256(b)
		}
		return out
	}
	before := sum()
	e.srv.detect = func(context.Context, string, func(float64)) (edl.EDL, error) { return fakeEDL(), nil }
	ts := httptest.NewServer(e.h)
	defer ts.Close()
	post(t, ts.URL+"/projects/"+pid+"/recordings/"+rid+"/pauses").Body.Close()
	wait(t, "edl file", func() bool { _, err := os.Stat(filepath.Join(dir, "edl.json")); return err == nil })
	if sum() != before {
		t.Error("detection changed master.wav or the original")
	}
}

func TestProjectPageHasFindPauses(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	page := e.do(httptest.NewRequest("GET", "/projects/"+pid, nil)).Body.String()
	for _, want := range []string{"查找停顿", "/projects/" + pid + "/recordings/" + rid + "/pauses", "/static/pauses.js"} {
		if !strings.Contains(page, want) {
			t.Errorf("page misses %q", want)
		}
	}
	if rec := e.do(httptest.NewRequest("GET", "/static/pauses.js", nil)); rec.Code != http.StatusOK {
		t.Errorf("pauses.js status = %d", rec.Code)
	}
}

// countingASR counts the calls and returns fixed words or an error.
type countingASR struct {
	calls atomic.Int32
	words []provider.Word
	err   error
}

func (c *countingASR) Transcribe(context.Context, string, provider.TranscribeOptions) ([]provider.Word, error) {
	c.calls.Add(1)
	return c.words, c.err
}

// level1 makes a server with a fake detector and the given ASR. It starts the
// detection of a recording whose project has script, and returns the summary
// of the finished job and the stored EDL.
func (e *env) level1(t *testing.T, name string, asr provider.ASR, script string) (PauseSummary, edl.EDL) {
	t.Helper()
	pid, rid := e.recording(t)
	if script != "" {
		if _, err := e.st.SaveScript(pid, script); err != nil {
			t.Fatal(err)
		}
	}
	return e.runPauses(t, pid, rid, name, asr)
}

// runPauses runs the detection of a recording and returns the summary of the
// finished job and the stored EDL.
func (e *env) runPauses(t *testing.T, pid, rid, name string, asr provider.ASR) (PauseSummary, edl.EDL) {
	t.Helper()
	e.srv.asr, e.srv.asrP = name, asr
	e.srv.detect = func(_ context.Context, _ string, progress func(float64)) (edl.EDL, error) {
		progress(1)
		return fakeEDL(), nil
	}
	rec := e.do(httptest.NewRequest("POST", "/projects/"+pid+"/recordings/"+rid+"/pauses", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start = %d", rec.Code)
	}
	j := e.srv.jobs.get(jobKey(pid, rid))
	wait(t, "job end", func() bool { st, _ := j.snapshot(); return st.State != stateRunning })
	st, _ := j.snapshot()
	if st.State != stateDone {
		t.Fatalf("job state = %s (%s)", st.State, st.Err)
	}
	b, err := e.st.LoadEDL(pid, rid)
	if err != nil {
		t.Fatal(err)
	}
	var got edl.EDL
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	return *st.Result, got
}

func storedWords(t *testing.T) ([]provider.Word, string) {
	t.Helper()
	dir := filepath.Join("..", "align", "testdata")
	f, err := os.Open(filepath.Join(dir, "en_words.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	words, err := provider.LoadWords(f)
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join(dir, "en_script.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return words, string(script)
}

// AC-2: the job merges the segments and missing lines of the alignment.
func TestDetectionWithASRMergesAlignment(t *testing.T) {
	words, script := storedWords(t)
	asr := &countingASR{words: words}
	sum, saved := newEnv(t).level1(t, provider.NameFake, asr, script)
	if asr.calls.Load() != 1 {
		t.Fatalf("asr calls = %d", asr.calls.Load())
	}
	for _, reason := range []string{edl.ReasonFiller, edl.ReasonRetake} {
		if sum.ByReason[reason] == 0 {
			t.Errorf("by_reason lacks %s: %v", reason, sum.ByReason)
		}
	}
	if sum.ByReason[edl.ReasonPause] == 0 {
		t.Errorf("the pause segment is gone: %v", sum.ByReason)
	}
	total := 0
	for _, n := range sum.ByReason {
		total += n
	}
	if total != sum.Segments {
		t.Errorf("by_reason sums to %d, segments = %d", total, sum.Segments)
	}
	if len(sum.MissingLines) != 1 || sum.MissingLines[0].Index != 3 {
		t.Errorf("missing lines = %+v", sum.MissingLines)
	}
	if sum.ASRError != "" {
		t.Errorf("asr_error = %q", sum.ASRError)
	}
	// The stored file holds the same merged result.
	if len(saved.MissingLines) != 1 || len(saved.Segments) != sum.Segments {
		t.Errorf("saved edl: %d segments, missing %+v", len(saved.Segments), saved.MissingLines)
	}
	if err := saved.Validate(); err != nil {
		t.Error(err)
	}
	reasons := map[string]bool{}
	for _, s := range saved.Segments {
		reasons[s.Reason] = true
	}
	if !reasons[edl.ReasonFiller] || !reasons[edl.ReasonRetake] {
		t.Errorf("saved reasons = %v", reasons)
	}
}

// AC-3: a failing ASR keeps the pause EDL and sets asr_error. The text holds no detail.
func TestDetectionASRFailureKeepsPauses(t *testing.T) {
	asr := &countingASR{err: errors.New("whisper-cli: exit 3: /private/path/model.bin not found")}
	sum, saved := newEnv(t).level1(t, provider.NameFake, asr, "Hello there.")
	if asr.calls.Load() != 1 {
		t.Fatalf("asr calls = %d", asr.calls.Load())
	}
	if sum.ASRError == "" {
		t.Fatal("asr_error is empty")
	}
	if strings.Contains(sum.ASRError, "private") || strings.Contains(sum.ASRError, "whisper-cli") {
		t.Errorf("asr_error leaks detail: %q", sum.ASRError)
	}
	if !reflect.DeepEqual(saved.Segments, fakeEDL().Segments) || len(saved.MissingLines) != 0 {
		t.Errorf("saved edl is not the pause EDL: %+v", saved)
	}
	if sum.Segments != 2 || sum.ByReason[edl.ReasonPause] != 1 {
		t.Errorf("summary = %+v", sum)
	}
}

// AC-2: with provider none the job makes no ASR call and gives the reason.
func TestDetectionWithoutASRCall(t *testing.T) {
	words, script := storedWords(t)
	asr := &countingASR{words: words}
	sum, saved := newEnv(t).level1(t, provider.NameNone, asr, script)
	if n := asr.calls.Load(); n != 0 {
		t.Errorf("asr calls = %d", n)
	}
	if !reflect.DeepEqual(saved.Segments, fakeEDL().Segments) || sum.ASRError != "" || len(sum.MissingLines) != 0 {
		t.Errorf("result changed: %+v", sum)
	}
	if sum.ASRSkipped != asrOffText {
		t.Errorf("asr_skipped = %q, want %q", sum.ASRSkipped, asrOffText)
	}
}

// AC-2: a provider that is set but has no implementation gives its own reason.
func TestDetectionASRNotConfigured(t *testing.T) {
	sum, _ := newEnv(t).level1(t, provider.NameFake, nil, "")
	if sum.ASRSkipped != asrNotConfiguredText {
		t.Errorf("asr_skipped = %q, want %q", sum.ASRSkipped, asrNotConfiguredText)
	}
}

// AC-2: when the project cannot be read, the speech stage does not run and the
// summary gives the reason.
func TestDetectionProjectUnreadable(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	if err := os.WriteFile(filepath.Join(e.data, "projects", pid, "project.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	asr := &countingASR{words: zhUnits()}
	sum, _ := e.runPauses(t, pid, rid, provider.NameFake, asr)
	if n := asr.calls.Load(); n != 0 {
		t.Errorf("asr calls = %d", n)
	}
	if sum.ASRSkipped != asrNoProjectText {
		t.Errorf("asr_skipped = %q, want %q", sum.ASRSkipped, asrNoProjectText)
	}
}

// zhUnits are per-character Chinese units, as the whisper provider returns them.
func zhUnits() []provider.Word {
	w := func(text string, start, end float64) provider.Word {
		return provider.Word{Text: text, Start: start, End: end}
	}
	return []provider.Word{
		w("嗯", 0.0, 0.3),
		w("大", 0.4, 0.5), w("家", 0.5, 0.6), w("好", 0.6, 0.7),
		w("那", 0.9, 1.0), w("个", 1.0, 1.1),
		w("我", 7.0, 7.1), w("们", 7.1, 7.2),
		w("就", 8.0, 8.1), w("是", 8.1, 8.2),
		w("啊", 9.0, 9.2),
	}
}

// AC-1, AC-4: with no script the job still runs ASR and finds fillers only.
func TestDetectionNoScriptFindsFillers(t *testing.T) {
	for name, script := range map[string]string{"empty script": "", "blank script": " \n\t\n"} {
		t.Run(name, func(t *testing.T) {
			asr := &countingASR{words: zhUnits()}
			e := newEnv(t)
			pid, rid := e.recording(t)
			if script != "" {
				if _, err := e.st.SaveScript(pid, script); err != nil {
					t.Fatal(err)
				}
			}
			sum, _ := e.runPauses(t, pid, rid, provider.NameFake, asr)
			if asr.calls.Load() != 1 {
				t.Fatalf("asr calls = %d", asr.calls.Load())
			}
			for _, reason := range []string{edl.ReasonFalseStart, edl.ReasonRetake} {
				if sum.ByReason[reason] != 0 {
					t.Errorf("%s segments = %d", reason, sum.ByReason[reason])
				}
			}
			if len(sum.MissingLines) != 0 || sum.ASRError != "" || sum.ASRSkipped != "" {
				t.Errorf("summary = %+v", sum)
			}
			type got struct {
				start, end float64
				suggestion bool
			}
			var fillers []got
			for _, s := range sum.Items {
				if s.Reason == edl.ReasonFiller {
					fillers = append(fillers, got{s.Start, s.End, s.Suggestion})
				}
			}
			want := []got{{0.0, 0.3, false}, {0.9, 1.1, true}, {8.0, 8.2, true}, {9.0, 9.2, true}}
			if !reflect.DeepEqual(fillers, want) {
				t.Errorf("fillers = %+v, want %+v", fillers, want)
			}
		})
	}
}
