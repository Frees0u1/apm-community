package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"voiceover-studio/internal/align"
	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/provider"
)

func replaceURL(pid, rid string) string {
	return "/projects/" + pid + "/recordings/" + rid + "/transcript/replace"
}

func (e *env) replacePost(pid, rid, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", replaceURL(pid, rid), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return e.do(req)
}

// seedTranscript stores a transcript with the units, and an EDL.
func seedTranscript(t *testing.T, e *env, pid, rid string, units []provider.Word) {
	t.Helper()
	saveEDL(t, e, pid, rid, fakeEDL())
	b, err := json.Marshal(transcriptFile{Units: units, Text: "x", ASRSkipped: "kept"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SaveTranscript(pid, rid, b); err != nil {
		t.Fatal(err)
	}
}

func readTranscript(t *testing.T, e *env, pid, rid string) transcriptFile {
	t.Helper()
	b, err := e.st.LoadTranscript(pid, rid)
	if err != nil {
		t.Fatal(err)
	}
	var tr transcriptFile
	if err := json.Unmarshal(b, &tr); err != nil {
		t.Fatal(err)
	}
	return tr
}

func texts(units []provider.Word) []string {
	var out []string
	for _, u := range units {
		out = append(out, u.Text)
	}
	return out
}

// AC-1: a replacement stores the new units and the joined text, and the reply
// is the new transcript.
func TestReplaceTranscript(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	seedTranscript(t, e, pid, rid, whisperZhUnits())

	rec := e.replacePost(pid, rid, `{"start":1,"end":4,"text":"换成 OK","all":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type = %q", ct)
	}
	var got transcriptFile
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []string{"嗯，", "换", "成", "OK", "演", "示。"}
	if !reflect.DeepEqual(texts(got.Units), want) {
		t.Errorf("units = %q, want %q", texts(got.Units), want)
	}
	if got.Text != "嗯，换成 OK 演示。" {
		t.Errorf("text = %q", got.Text)
	}
	if got.ASRSkipped != "kept" {
		t.Errorf("asr_skipped = %q", got.ASRSkipped)
	}
	if stored := readTranscript(t, e, pid, rid); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored = %+v, reply = %+v", stored, got)
	}
	// AC-3 on the stored data: the old range 0.8 to 1.6 is kept exactly.
	if got.Units[1].Start != 0.8 || got.Units[3].End != 1.6 {
		t.Errorf("range = %v to %v", got.Units[1].Start, got.Units[3].End)
	}
}

// AC-3: the spread keeps the boundaries, never goes back and handles a zero range.
func TestSpread(t *testing.T) {
	parts := []string{"a", "bcd", "ef"}
	got := spread(1, 4, parts)
	if got[0].Start != 1 || got[2].End != 4 {
		t.Errorf("boundaries = %v, %v", got[0].Start, got[2].End)
	}
	for i, w := range got {
		if w.End < w.Start {
			t.Errorf("unit %d goes back: %+v", i, w)
		}
		if i > 0 && w.Start != got[i-1].End {
			t.Errorf("unit %d starts at %v, the one before ends at %v", i, w.Start, got[i-1].End)
		}
		if i > 0 && !(w.Start > got[i-1].Start) {
			t.Errorf("starts do not increase: %+v", got)
		}
	}
	// Shares follow the rune count: 1, 3 and 2 of 6 runes.
	if got[0].End != 1.5 || got[1].End != 3 {
		t.Errorf("shares = %+v", got)
	}
	for _, w := range spread(2.5, 2.5, parts) {
		if w.Start != 2.5 || w.End != 2.5 {
			t.Errorf("zero range gives %+v", w)
		}
	}
	if got := spread(0, 1, []string{"一"}); got[0].Start != 0 || got[0].End != 1 {
		t.Errorf("one unit = %+v", got)
	}
}

func unitsOf(texts ...string) []provider.Word {
	var out []provider.Word
	for i, s := range texts {
		out = append(out, provider.Word{Text: s, Start: float64(i), End: float64(i + 1)})
	}
	return out
}

// AC-4: with all, every other run with the same text is replaced.
func TestReplaceTranscriptAll(t *testing.T) {
	tests := []struct {
		name       string
		units      []string
		start, end int
		text       string
		all        bool
		want       []string
	}{
		{"without all", []string{"哈", "尔", "x", "哈", "尔"}, 0, 2, "冰城", false, []string{"冰", "城", "x", "哈", "尔"}},
		{"all", []string{"哈", "尔", "x", "哈", "尔"}, 0, 2, "冰城", true, []string{"冰", "城", "x", "冰", "城"}},
		{"match before the selection", []string{"哈", "尔", "x", "哈", "尔"}, 3, 5, "冰城", true, []string{"冰", "城", "x", "冰", "城"}},
		{"adjacent runs", []string{"哈", "尔", "哈", "尔", "哈", "尔"}, 2, 4, "冰城", true, []string{"冰", "城", "冰", "城", "冰", "城"}},
		{"run equals the new text", []string{"哈", "尔", "x", "冰", "城", "哈", "尔"}, 0, 2, "冰城", true, []string{"冰", "城", "x", "冰", "城", "冰", "城"}},
		{"no overlap with the selection", []string{"a", "a", "a"}, 1, 2, "b", true, []string{"b", "b", "b"}},
		{"result is not matched again", []string{"a", "b", "a", "b"}, 0, 1, "a b", true, []string{"a", "b", "b", "a", "b", "b"}},
		{"text with more units", []string{"x", "y"}, 0, 1, "p q r", true, []string{"p", "q", "r", "y"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			pid, rid := e.recording(t)
			seedTranscript(t, e, pid, rid, unitsOf(tc.units...))
			var calls [][2]string
			e.srv.glossary = func(_, old, new string) { calls = append(calls, [2]string{old, new}) }
			body, _ := json.Marshal(map[string]any{"start": tc.start, "end": tc.end, "text": tc.text, "all": tc.all})
			rec := e.replacePost(pid, rid, string(body))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body)
			}
			got := readTranscript(t, e, pid, rid)
			if !reflect.DeepEqual(texts(got.Units), tc.want) {
				t.Fatalf("units = %q, want %q", texts(got.Units), tc.want)
			}
			// The glossary hook runs once with (old, new) when all is set, never otherwise.
			if !tc.all && len(calls) != 0 {
				t.Errorf("hook calls without all: %v", calls)
			}
			if tc.all {
				old := align.JoinText(unitsOf(tc.units...)[tc.start:tc.end])
				newText := align.JoinText(spread(0, 1, provider.SplitText(tc.text)))
				if !reflect.DeepEqual(calls, [][2]string{{old, newText}}) {
					t.Errorf("hook calls = %v, want one (%q, %q)", calls, old, newText)
				}
			}
			// Times never go back.
			for i := 1; i < len(got.Units); i++ {
				if got.Units[i].Start < got.Units[i-1].Start {
					t.Errorf("times go back at %d: %+v", i, got.Units)
				}
			}
		})
	}
}

// AC-4: each matched run gets its own time range, and a run that equals the new
// text keeps its own times.
func TestReplaceTranscriptAllTimes(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	units := []provider.Word{
		{Text: "哈", Start: 0, End: 1}, {Text: "尔", Start: 1, End: 2},
		{Text: "冰", Start: 2.1, End: 2.5}, {Text: "城", Start: 2.5, End: 3},
		{Text: "哈", Start: 4, End: 5}, {Text: "尔", Start: 5, End: 8},
	}
	seedTranscript(t, e, pid, rid, units)
	rec := e.replacePost(pid, rid, `{"start":0,"end":2,"text":"冰城","all":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	got := readTranscript(t, e, pid, rid).Units
	want := []provider.Word{
		{Text: "冰", Start: 0, End: 1}, {Text: "城", Start: 1, End: 2},
		{Text: "冰", Start: 2.1, End: 2.5}, {Text: "城", Start: 2.5, End: 3},
		{Text: "冰", Start: 4, End: 6}, {Text: "城", Start: 6, End: 8},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("units = %+v\nwant %+v", got, want)
	}
}

// AC-5: each error code.
func TestReplaceTranscriptErrors(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)

	// 404: no transcript yet.
	if rec := e.replacePost(pid, rid, `{"start":0,"end":1,"text":"a"}`); rec.Code != http.StatusNotFound {
		t.Errorf("no transcript: status = %d, want 404", rec.Code)
	} else {
		var nf notFoundBody
		if err := json.Unmarshal(rec.Body.Bytes(), &nf); err != nil || nf.Error == "" {
			t.Errorf("404 body = %q", rec.Body)
		}
	}
	// 404: a transcript with no units.
	b, _ := json.Marshal(transcriptFile{Units: []provider.Word{}, ASRSkipped: "none"})
	if err := e.st.SaveTranscript(pid, rid, b); err != nil {
		t.Fatal(err)
	}
	if rec := e.replacePost(pid, rid, `{"start":0,"end":1,"text":"a"}`); rec.Code != http.StatusNotFound {
		t.Errorf("no units: status = %d, want 404", rec.Code)
	}
	// 404: an unknown recording.
	if rec := e.replacePost(pid, "0123456789abcdef", `{"start":0,"end":1,"text":"a"}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown recording: status = %d, want 404", rec.Code)
	}

	seedTranscript(t, e, pid, rid, whisperZhUnits())
	before, _ := e.st.LoadTranscript(pid, rid)
	for name, body := range map[string]string{
		"not json":      `nope`,
		"unknown field": `{"start":0,"end":1,"text":"a","extra":1}`,
		"no start":      `{"end":1,"text":"a"}`,
		"no end":        `{"start":0,"text":"a"}`,
		"negative":      `{"start":-1,"end":1,"text":"a"}`,
		"empty range":   `{"start":2,"end":2,"text":"a"}`,
		"reversed":      `{"start":3,"end":2,"text":"a"}`,
		"past the end":  `{"start":0,"end":7,"text":"a"}`,
		"no units":      `{"start":0,"end":1,"text":" \n"}`,
		"empty text":    `{"start":0,"end":1,"text":""}`,
		"trailing data": `{"start":0,"end":1,"text":"a"} {}`,
		"string index":  `{"start":"0","end":1,"text":"a"}`,
	} {
		if rec := e.replacePost(pid, rid, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rec.Code)
		}
	}
	// 413: a body over 4 KiB.
	big := `{"start":0,"end":1,"text":"` + strings.Repeat("a", 5000) + `"}`
	if rec := e.replacePost(pid, rid, big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("big body: status = %d, want 413", rec.Code)
	}
	after, _ := e.st.LoadTranscript(pid, rid)
	if !bytes.Equal(before, after) {
		t.Error("an error changed the transcript")
	}
}

// AC-5: 409 while a detection runs, with the file unchanged. A replacement works
// again after the job ends.
func TestReplaceTranscriptConflictsWithDetection(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	seedTranscript(t, e, pid, rid, whisperZhUnits())
	before, _ := e.st.LoadTranscript(pid, rid)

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
	if rec := e.replacePost(pid, rid, `{"start":0,"end":1,"text":"好"}`); rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", rec.Code)
	}
	if after, _ := e.st.LoadTranscript(pid, rid); !bytes.Equal(before, after) {
		t.Error("a 409 changed the transcript")
	}
	close(release)
	wait(t, "job end", func() bool {
		st, _ := e.srv.jobs.get(jobKey(pid, rid)).snapshot()
		return st.State == stateDone
	})
}

// AC-6: edl.json and master.wav stay byte-identical.
func TestReplaceTranscriptKeepsEDLAndMaster(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	seedTranscript(t, e, pid, rid, whisperZhUnits())
	dir, _ := e.st.RecordingDir(pid, rid)
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	edlBefore, masterBefore := read("edl.json"), read("master.wav")
	if rec := e.replacePost(pid, rid, `{"start":0,"end":2,"text":"你好","all":true}`); rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !bytes.Equal(edlBefore, read("edl.json")) {
		t.Error("edl.json changed")
	}
	if !bytes.Equal(masterBefore, read("master.wav")) {
		t.Error("master.wav changed")
	}
}

// Reviewer finding 1: a request with the "old" text answers 409 when the units
// at start:end are no longer the ones that the client saw, and it changes
// nothing, also with all set. A matching "old" text works.
func TestReplaceTranscriptStaleRequest(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	seedTranscript(t, e, pid, rid, unitsOf("a", "b", "c", "d"))
	var calls int
	e.srv.glossary = func(_, _, _ string) { calls++ }

	// Tab A replaced "b" with three units, so "d" moved from index 3 to 5. Tab B
	// still asks for index 3, and the unit there is now "c" (the second of the three).
	if rec := e.replacePost(pid, rid, `{"start":1,"end":2,"text":"x y z"}`); rec.Code != http.StatusOK {
		t.Fatalf("tab A status = %d", rec.Code)
	}
	before, _ := e.st.LoadTranscript(pid, rid)
	for _, all := range []string{"false", "true"} {
		rec := e.replacePost(pid, rid, `{"start":3,"end":4,"text":"q","all":`+all+`,"old":"d"}`)
		if rec.Code != http.StatusConflict {
			t.Errorf("all=%s: stale status = %d, want 409", all, rec.Code)
		}
	}
	if after, _ := e.st.LoadTranscript(pid, rid); !bytes.Equal(before, after) {
		t.Error("a stale request changed the transcript")
	}
	if calls != 0 {
		t.Errorf("the glossary hook ran %d times for a stale request", calls)
	}
	// The same index with the text that the client now sees works.
	if rec := e.replacePost(pid, rid, `{"start":3,"end":4,"text":"q","old":"z"}`); rec.Code != http.StatusOK {
		t.Errorf("fresh status = %d, want 200", rec.Code)
	}
	if got := texts(readTranscript(t, e, pid, rid).Units); !reflect.DeepEqual(got, []string{"a", "x", "y", "q", "c", "d"}) {
		t.Errorf("units = %q", got)
	}
}

// Reviewer finding 2: when the write fails, the route answers 500 and the stored
// transcript stays byte-identical. The replacement makes the file larger than the
// store limit (16 MiB), so SaveTranscript refuses it. A route that removed the
// file after a failed write, as saveTranscript does, fails this test.
func TestReplaceTranscriptFailedWriteKeepsFile(t *testing.T) {
	const limit = 16 << 20
	e := newEnv(t)
	pid, rid := e.recording(t)
	size := func(pad int) int {
		b, err := json.Marshal(transcriptFile{Units: unitsOf("a", strings.Repeat("p", pad)), Text: "x", ASRSkipped: "kept"})
		if err != nil {
			t.Fatal(err)
		}
		return len(b)
	}
	// Pad the second unit so the file is 100 bytes under the limit.
	pad := limit - 100 - size(0)
	if got := size(pad); got != limit-100 {
		t.Fatalf("size = %d, want %d", got, limit-100)
	}
	seedTranscript(t, e, pid, rid, unitsOf("a", strings.Repeat("p", pad)))
	before, err := e.st.LoadTranscript(pid, rid)
	if err != nil {
		t.Fatal(err)
	}
	rec := e.replacePost(pid, rid, `{"start":0,"end":1,"text":"`+strings.Repeat("b", 200)+`"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	after, err := e.st.LoadTranscript(pid, rid)
	if err != nil {
		t.Fatalf("the transcript is gone: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Error("a failed write changed the transcript")
	}
}
