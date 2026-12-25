package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"voiceover-studio/internal/edl"
)

func (f *fakeRenderer) lastKept() []edl.Interval {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.kept
}

func (e *env) reviewPost(pid, rid, route, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/projects/"+pid+"/recordings/"+rid+"/edl/"+route, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return e.do(req)
}

func storedEDL(t *testing.T, e *env, pid, rid string) edl.EDL {
	t.Helper()
	b, err := e.st.LoadEDL(pid, rid)
	if err != nil {
		t.Fatal(err)
	}
	var d edl.EDL
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func replyEDL(t *testing.T, rec *httptest.ResponseRecorder) edl.EDL {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	var d edl.EDL
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// AC-2: both endpoints store their change in edl.json and return the new EDL.
func TestReviewStoresDecisionsAndCut(t *testing.T) {
	e, _, pid, rid := renderEnv(t)

	// Segment 1 is the filler-candidate suggestion at 6-6.2 s.
	got := replyEDL(t, e.reviewPost(pid, rid, "decision", `{"index":1,"start":6,"end":6.2,"decision":"accepted"}`))
	if got.Segments[1].Decision != edl.DecisionAccepted {
		t.Errorf("reply decision = %q", got.Segments[1].Decision)
	}
	got = replyEDL(t, e.reviewPost(pid, rid, "decision", `{"index":0,"start":2,"end":4,"decision":"rejected"}`))
	if got.Segments[0].Decision != edl.DecisionRejected {
		t.Errorf("reply decision = %q", got.Segments[0].Decision)
	}
	got = replyEDL(t, e.reviewPost(pid, rid, "cut", `{"start":8,"end":9}`))

	stored := storedEDL(t, e, pid, rid)
	if !reflect.DeepEqual(stored, got) {
		t.Errorf("stored EDL differs from the reply:\n%v\n%v", stored, got)
	}
	want := []edl.Segment{
		{Start: 2, End: 4, Action: edl.ActionShorten, Keep: 0.5, Reason: edl.ReasonPause, Confidence: 1, Decision: edl.DecisionRejected},
		{Start: 6, End: 6.2, Action: edl.ActionCut, Reason: edl.ReasonFillerCandidate, Confidence: 0.3, Suggestion: true, Decision: edl.DecisionAccepted},
		{Start: 8, End: 9, Action: edl.ActionCut, Reason: edl.ReasonManual, Confidence: 1},
	}
	if !reflect.DeepEqual(stored.Segments, want) {
		t.Errorf("segments = %+v\nwant %+v", stored.Segments, want)
	}
}

// AC-3: a stale index or start gives 409 and changes nothing.
func TestReviewDecisionStale(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	for _, body := range []string{
		`{"index":1,"start":2,"end":4,"decision":"accepted"}`,   // start of another segment
		`{"index":0,"start":2.5,"end":4,"decision":"accepted"}`, // wrong start
		`{"index":0,"start":2,"end":3,"decision":"accepted"}`,   // wrong end
		`{"index":2,"start":6,"end":6.2,"decision":"accepted"}`, // index out of range
		`{"index":-1,"start":2,"end":4,"decision":"accepted"}`,
	} {
		if rec := e.reviewPost(pid, rid, "decision", body); rec.Code != http.StatusConflict {
			t.Errorf("%s: status = %d, want 409", body, rec.Code)
		}
	}
	if got := storedEDL(t, e, pid, rid); !reflect.DeepEqual(got, fakeEDL()) {
		t.Errorf("EDL changed: %+v", got)
	}
}

// A manual cut that starts where a segment starts takes over that segment's
// index and start. A stale decision for the old segment must give 409 and
// must not change the manual cut.
func TestReviewDecisionStaleAfterCutAtSameStart(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	// The pause [2,4] is at index 0. The cut [2,2.5] takes index 0 and start 2.
	replyEDL(t, e.reviewPost(pid, rid, "cut", `{"start":2,"end":2.5}`))
	before := storedEDL(t, e, pid, rid)
	if s := before.Segments[0]; s.Reason != edl.ReasonManual || s.Start != 2 {
		t.Fatalf("setup: segment 0 = %+v", s)
	}
	if rec := e.reviewPost(pid, rid, "decision", `{"index":0,"start":2,"end":4,"decision":"rejected"}`); rec.Code != http.StatusConflict {
		t.Errorf("stale decision: status = %d, want 409", rec.Code)
	}
	if got := storedEDL(t, e, pid, rid); !reflect.DeepEqual(got, before) {
		t.Errorf("EDL changed: %+v", got)
	}
	// The same cut with its real range works.
	got := replyEDL(t, e.reviewPost(pid, rid, "decision", `{"index":0,"start":2,"end":2.5,"decision":"rejected"}`))
	if got.Segments[0].Decision != edl.DecisionRejected {
		t.Errorf("decision = %q", got.Segments[0].Decision)
	}
}

// AC-4: invalid bodies and ranges give a 4xx reply.
func TestReviewInvalidInput(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	cases := []struct{ route, body string }{
		{"decision", `not json`},
		{"decision", `{"index":0,"start":2,"end":4,"decision":"accepted","extra":1}`},
		{"decision", `{"index":0,"start":2,"end":4,"decision":"maybe"}`},
		{"decision", `{"index":0,"start":2,"end":4,"decision":""}`},
		{"decision", `{"index":0,"start":2,"end":4,"decision":"accepted"} {}`},
		// A missing field is an error. It must not default to 0 and match segment 0.
		{"decision", `{"decision":"accepted"}`},
		{"decision", `{"start":2,"end":4,"decision":"accepted"}`},
		{"decision", `{"index":0,"end":4,"decision":"accepted"}`},
		{"decision", `{"index":0,"start":2,"decision":"accepted"}`},
		{"cut", `{}`},
		{"cut", `{"end":5}`},
		{"cut", `{"start":1}`},
		{"cut", `not json`},
		{"cut", `{"start":1,"end":2,"extra":1}`},
		{"cut", `{"start":3,"end":3}`},
		{"cut", `{"start":4,"end":3}`},
		{"cut", `{"start":-1,"end":3}`},
		{"cut", `{"start":8,"end":10.5}`},
		{"cut", `{"start":11,"end":12}`},
		{"cut", `{"start":1e999,"end":2}`},
	}
	for _, c := range cases {
		rec := e.reviewPost(pid, rid, c.route, c.body)
		if rec.Code < 400 || rec.Code >= 500 {
			t.Errorf("%s %s: status = %d, want 4xx", c.route, c.body, rec.Code)
		}
	}
	if got := storedEDL(t, e, pid, rid); !reflect.DeepEqual(got, fakeEDL()) {
		t.Errorf("EDL changed: %+v", got)
	}
}

func TestReviewBodyTooLarge(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	body := `{"start":1,"end":2,"pad":"` + strings.Repeat("x", 5<<10) + `"}`
	if rec := e.reviewPost(pid, rid, "cut", body); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", rec.Code)
	}
}

func TestReviewMissingAndInvalidEDL(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	if rec := e.reviewPost(pid, rid, "cut", `{"start":1,"end":2}`); rec.Code != http.StatusNotFound {
		t.Errorf("no edl.json: status = %d, want 404", rec.Code)
	}
	if err := e.st.SaveEDL(pid, rid, []byte(`{"version":1,"source_duration":0}`)); err != nil {
		t.Fatal(err)
	}
	if rec := e.reviewPost(pid, rid, "cut", `{"start":1,"end":2}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("invalid EDL: status = %d, want 422", rec.Code)
	}
	if rec := e.reviewPost(pid, "0123456789abcdef", "cut", `{"start":1,"end":2}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown recording: status = %d, want 404", rec.Code)
	}
}

// AC-3: both endpoints give 409 while a detection runs, and AC-6: the detection
// save and a review write do not lose each other's data.
func TestReviewConflictsWithDetection(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	release := make(chan struct{})
	started := make(chan struct{})
	e.srv.detect = func(context.Context, string, func(float64)) (edl.EDL, error) {
		close(started)
		<-release
		return fakeEDL(), nil
	}
	if rec := e.do(httptest.NewRequest("POST", "/projects/"+pid+"/recordings/"+rid+"/pauses", nil)); rec.Code != http.StatusAccepted {
		t.Fatalf("start status = %d", rec.Code)
	}
	<-started
	if rec := e.reviewPost(pid, rid, "decision", `{"index":0,"start":2,"end":4,"decision":"accepted"}`); rec.Code != http.StatusConflict {
		t.Errorf("decision status = %d, want 409", rec.Code)
	}
	if rec := e.reviewPost(pid, rid, "cut", `{"start":8,"end":9}`); rec.Code != http.StatusConflict {
		t.Errorf("cut status = %d, want 409", rec.Code)
	}
	close(release)
	wait(t, "job end", func() bool {
		st, _ := e.srv.jobs.get(jobKey(pid, rid)).snapshot()
		return st.State == stateDone
	})
	// After the job ends, a review works again.
	replyEDL(t, e.reviewPost(pid, rid, "decision", `{"index":0,"start":2,"end":4,"decision":"accepted"}`))
}

// The detection save waits for a review write that holds the lock.
func TestDetectionSaveTakesTheLock(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	unlock := e.srv.lockEDL(pid, rid)
	e.srv.detect = func(context.Context, string, func(float64)) (edl.EDL, error) { return fakeEDL(), nil }
	if rec := e.do(httptest.NewRequest("POST", "/projects/"+pid+"/recordings/"+rid+"/pauses", nil)); rec.Code != http.StatusAccepted {
		t.Fatalf("start status = %d", rec.Code)
	}
	j := e.srv.jobs.get(jobKey(pid, rid))
	// The detector has returned, but the save waits for the lock.
	for i := 0; i < 20; i++ {
		if st, _ := j.snapshot(); st.State != stateRunning {
			t.Fatalf("job ended while the lock was held: %s", st.State)
		}
		time.Sleep(5 * time.Millisecond)
	}
	unlock()
	wait(t, "job end", func() bool {
		st, _ := j.snapshot()
		return st.State == stateDone
	})
}

// AC-5: a render after a review uses the changed EDL.
func TestRenderAfterReview(t *testing.T) {
	e, f, pid, rid := renderEnv(t)
	first := renderID(t, e.renderPost(pid, rid).Body.String())
	before := f.lastKept()

	replyEDL(t, e.reviewPost(pid, rid, "decision", `{"index":1,"start":6,"end":6.2,"decision":"accepted"}`))
	second := renderID(t, e.renderPost(pid, rid).Body.String())
	if second == first {
		t.Fatal("render ID did not change after an accepted suggestion")
	}
	want := []edl.Interval{{Start: 0, End: 2.25}, {Start: 3.75, End: 6}, {Start: 6.2, End: 10}}
	if got := f.lastKept(); !reflect.DeepEqual(got, want) || reflect.DeepEqual(got, before) {
		t.Errorf("kept = %v, want %v (before %v)", got, want, before)
	}

	replyEDL(t, e.reviewPost(pid, rid, "decision", `{"index":0,"start":2,"end":4,"decision":"rejected"}`))
	third := renderID(t, e.renderPost(pid, rid).Body.String())
	want = []edl.Interval{{Start: 0, End: 6}, {Start: 6.2, End: 10}}
	if got := f.lastKept(); third == second || !reflect.DeepEqual(got, want) {
		t.Errorf("after reject: id changed = %v, kept = %v, want %v", third != second, got, want)
	}

	replyEDL(t, e.reviewPost(pid, rid, "cut", `{"start":8,"end":9}`))
	fourth := renderID(t, e.renderPost(pid, rid).Body.String())
	want = []edl.Interval{{Start: 0, End: 6}, {Start: 6.2, End: 8}, {Start: 9, End: 10}}
	if got := f.lastKept(); fourth == third || !reflect.DeepEqual(got, want) {
		t.Errorf("after cut: id changed = %v, kept = %v, want %v", fourth != third, got, want)
	}
}
