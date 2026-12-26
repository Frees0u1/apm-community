package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"voiceover-studio/internal/edl"
)

// AC-2: edl/restore stores its change and returns the new EDL.
func TestRestoreRoute(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	// fakeEDL has a shorten pause at 2-4 (keep 0.5) and a suggestion at 6-6.2.
	got := replyEDL(t, e.reviewPost(pid, rid, "restore", `{"start":3,"end":5}`))
	want := []edl.Segment{
		{Start: 2, End: 3, Action: edl.ActionShorten, Keep: 0.5, Reason: edl.ReasonPause, Confidence: 1},
		{Start: 3, End: 4, Action: edl.ActionShorten, Keep: 0.5, Reason: edl.ReasonPause, Confidence: 1, Decision: edl.DecisionRejected},
		{Start: 6, End: 6.2, Action: edl.ActionCut, Reason: edl.ReasonFillerCandidate, Confidence: 0.3, Suggestion: true},
	}
	if !reflect.DeepEqual(got.Segments, want) {
		t.Errorf("segments = %+v\nwant %+v", got.Segments, want)
	}
	if stored := storedEDL(t, e, pid, rid); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored EDL differs from the reply:\n%v\n%v", stored, got)
	}
	// A range with no segment changes nothing.
	again := replyEDL(t, e.reviewPost(pid, rid, "restore", `{"start":7,"end":9}`))
	if !reflect.DeepEqual(again, got) {
		t.Errorf("EDL changed: %+v", again.Segments)
	}
}

// AC-2: the same checks as edl/cut.
func TestRestoreInvalidInput(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	for _, body := range []string{
		`{}`, `{"end":5}`, `{"start":1}`, `not json`, `{"start":1,"end":2,"extra":1}`,
		`{"start":1,"end":2} {}`, `{"start":3,"end":3}`, `{"start":4,"end":3}`,
		`{"start":-1,"end":3}`, `{"start":8,"end":10.5}`, `{"start":1e999,"end":2}`,
		`{"start":1,"end":2,"snap":"yes"}`,
	} {
		if rec := e.reviewPost(pid, rid, "restore", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", body, rec.Code)
		}
	}
	if got := storedEDL(t, e, pid, rid); !reflect.DeepEqual(got, fakeEDL()) {
		t.Errorf("EDL changed: %+v", got)
	}
}

func TestRestoreBodyTooLarge(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	body := `{"start":1,"end":2,"pad":"` + strings.Repeat("x", 5<<10) + `"}`
	if rec := e.reviewPost(pid, rid, "restore", body); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", rec.Code)
	}
}

func TestRestoreMissingAndInvalidEDL(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	if rec := e.reviewPost(pid, rid, "restore", `{"start":1,"end":2}`); rec.Code != http.StatusNotFound {
		t.Errorf("no edl.json: status = %d, want 404", rec.Code)
	}
	if err := e.st.SaveEDL(pid, rid, []byte(`{"version":1,"source_duration":0}`)); err != nil {
		t.Fatal(err)
	}
	if rec := e.reviewPost(pid, rid, "restore", `{"start":1,"end":2}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("invalid EDL: status = %d, want 422", rec.Code)
	}
	if rec := e.reviewPost(pid, "0123456789abcdef", "restore", `{"start":1,"end":2}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown recording: status = %d, want 404", rec.Code)
	}
}

func TestRestoreConflictsWithDetection(t *testing.T) {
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
	if rec := e.reviewPost(pid, rid, "restore", `{"start":2,"end":3}`); rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", rec.Code)
	}
	close(release)
	wait(t, "job end", func() bool {
		st, _ := e.srv.jobs.get(jobKey(pid, rid)).snapshot()
		return st.State == stateDone
	})
}

// The render after a restore keeps the restored audio.
func TestRenderAfterRestore(t *testing.T) {
	e, f, pid, rid := renderEnv(t)
	e.renderPost(pid, rid)
	replyEDL(t, e.reviewPost(pid, rid, "restore", `{"start":2,"end":4}`))
	e.renderPost(pid, rid)
	if got, want := f.lastKept(), []edl.Interval{{Start: 0, End: 10}}; !reflect.DeepEqual(got, want) {
		t.Errorf("kept = %v, want %v", got, want)
	}
}
