package api

import (
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"voiceover-studio/internal/align"
	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/provider"
	"voiceover-studio/internal/store"
)

func glossaryURL(pid string) string { return "/projects/" + pid + "/glossary/remove" }

func (e *env) glossaryPost(pid, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", glossaryURL(pid), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return e.do(req)
}

func pairs(ps ...string) []store.GlossaryPair {
	var out []store.GlossaryPair
	for i := 0; i+1 < len(ps); i += 2 {
		out = append(out, store.GlossaryPair{Old: ps[i], New: ps[i+1]})
	}
	return out
}

// AC-1: a replacement with all stores the pair, and one without all stores none.
func TestReplaceAllStoresGlossaryPair(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	seedTranscript(t, e, pid, rid, unitsOf("哈", "尔", "x", "哈", "尔"))

	if rec := e.replacePost(pid, rid, `{"start":0,"end":2,"text":"冰城","all":false}`); rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	p, _ := e.st.Get(pid)
	if len(p.Glossary) != 0 {
		t.Fatalf("glossary after a replace without all = %v", p.Glossary)
	}

	seedTranscript(t, e, pid, rid, unitsOf("哈", "尔", "x", "哈", "尔"))
	if rec := e.replacePost(pid, rid, `{"start":0,"end":2,"text":"冰城","all":true}`); rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	p, _ = e.st.Get(pid)
	if want := pairs("哈尔", "冰城"); !reflect.DeepEqual(p.Glossary, want) {
		t.Fatalf("glossary = %v, want %v", p.Glossary, want)
	}
}

// A store error stays in the log: recordGlossary neither panics nor returns it.
func TestRecordGlossaryErrorIsLogged(t *testing.T) {
	e := newEnv(t)
	var buf strings.Builder
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	// A project that does not exist makes AddGlossary fail.
	e.srv.recordGlossary("0000000000000000", "a", "b")
	if !strings.Contains(buf.String(), "add glossary") {
		t.Errorf("the error was not logged: %q", buf.String())
	}
}

// AC-3: the applyGlossary helper works in list order and never changes its input.
func TestApplyGlossary(t *testing.T) {
	in := unitsOf("哈", "尔", "x", "哈", "尔")
	orig := append([]provider.Word(nil), in...)
	tests := []struct {
		name string
		g    []store.GlossaryPair
		want []string
	}{
		{"none", nil, []string{"哈", "尔", "x", "哈", "尔"}},
		{"one pair", pairs("哈尔", "冰城"), []string{"冰", "城", "x", "冰", "城"}},
		{"list order chains", pairs("哈尔", "冰城", "冰城", "北方"), []string{"北", "方", "x", "北", "方"}},
		{"reverse order does not chain", pairs("冰城", "北方", "哈尔", "冰城"), []string{"冰", "城", "x", "冰", "城"}},
		{"no match", pairs("上海", "沪"), []string{"哈", "尔", "x", "哈", "尔"}},
		{"empty pair is skipped", pairs("", "a", "x", ""), []string{"哈", "尔", "x", "哈", "尔"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := applyGlossary(in, tc.g)
			if !reflect.DeepEqual(texts(got), tc.want) {
				t.Errorf("units = %q, want %q", texts(got), tc.want)
			}
			if !reflect.DeepEqual(in, orig) {
				t.Errorf("input changed: %+v", in)
			}
		})
	}
	// Each replaced run keeps its time range.
	got := applyGlossary(in, pairs("哈尔", "冰城"))
	if got[0].Start != 0 || got[1].End != 2 || got[3].Start != 3 || got[4].End != 5 {
		t.Errorf("times = %+v", got)
	}
}

// The unit count of the old text comes from SplitText. It must agree with the
// units that join into that text, for CJK, Latin and mixed text.
func TestGlossaryUnitCountRoundTrip(t *testing.T) {
	for _, text := range []string{"哈尔滨", "hello world", "用 Grab 打车", "OK，好的。", "GPT4 很好", "a-b c.d"} {
		parts := provider.SplitText(text)
		units := make([]provider.Word, len(parts))
		for i, p := range parts {
			units[i] = provider.Word{Text: p}
		}
		joined := align.JoinText(units)
		if got := provider.SplitText(joined); !reflect.DeepEqual(got, parts) {
			t.Errorf("%q: split(join) = %q, want %q", text, got, parts)
		}
		// A pair made from the joined text matches the same units.
		out := applyGlossary(units, pairs(joined, "Z"))
		if len(out) != 1 || out[0].Text != "Z" {
			t.Errorf("%q: applied = %+v", text, out)
		}
	}
}

// The glossary matches on the joined text, not on a unit count. whisper has
// tokens of two Han characters, so the same text can be one unit in one
// transcript and two units in another.
func TestApplyGlossaryMatchesJoinedText(t *testing.T) {
	g := pairs("哈尔", "冰城")
	tests := []struct {
		name  string
		units []string
		want  []string
	}{
		{"one unit with two characters", []string{"嗯", "哈尔", "x"}, []string{"嗯", "冰", "城", "x"}},
		{"two units of one character", []string{"嗯", "哈", "尔", "x"}, []string{"嗯", "冰", "城", "x"}},
		{"both forms in one text", []string{"哈尔", "x", "哈", "尔"}, []string{"冰", "城", "x", "冰", "城"}},
		{"the pair is a prefix of a longer unit", []string{"哈尔滨"}, []string{"哈尔滨"}},
		{"the pair spans a longer unit", []string{"哈", "尔滨"}, []string{"哈", "尔滨"}},
		{"old text spans three units", []string{"哈", "尔", "x"}, []string{"冰", "城", "x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := unitsOf(tc.units...)
			got := applyGlossary(in, g)
			if !reflect.DeepEqual(texts(got), tc.want) {
				t.Errorf("units = %q, want %q", texts(got), tc.want)
			}
		})
	}
	// A pair with a Latin old text of two units still matches, with a space.
	got := applyGlossary(unitsOf("go", "lang", "x"), pairs("go lang", "Go"))
	if !reflect.DeepEqual(texts(got), []string{"Go", "x"}) {
		t.Errorf("latin units = %q", texts(got))
	}
}

// A replacement with all matches units that hold several characters too, and
// the stored pair then applies to the next transcript.
func TestReplaceAllMatchesMultiCharacterUnit(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	seedTranscript(t, e, pid, rid, unitsOf("哈尔", "x", "哈", "尔"))
	rec := e.replacePost(pid, rid, `{"start":0,"end":1,"text":"冰城","all":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	got := readTranscript(t, e, pid, rid)
	if want := []string{"冰", "城", "x", "冰", "城"}; !reflect.DeepEqual(texts(got.Units), want) {
		t.Errorf("units = %q, want %q", texts(got.Units), want)
	}
	// The recognizer gives the pair "哈尔" as one unit again: the pair applies.
	p, _ := e.st.Get(pid)
	if !reflect.DeepEqual(p.Glossary, pairs("哈尔", "冰城")) {
		t.Fatalf("glossary = %v", p.Glossary)
	}
	again := applyGlossary(unitsOf("哈尔"), p.Glossary)
	if !reflect.DeepEqual(texts(again), []string{"冰", "城"}) {
		t.Errorf("next stage = %q", texts(again))
	}
}

// startRun runs a detection with a FakeASR that records its hints.
func (e *env) glossaryRun(t *testing.T, words []provider.Word, g ...string) (provider.FakeASR, string, string) {
	t.Helper()
	pid, rid := e.recording(t)
	for i := 0; i+1 < len(g); i += 2 {
		if _, err := e.st.AddGlossary(pid, g[i], g[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	asr := provider.FakeASR{Words: words, Calls: &provider.Recorder{}}
	e.runPauses(t, pid, rid, provider.NameFake, asr)
	return asr, pid, rid
}

// AC-3 and AC-4: a new speech stage applies the pairs in list order to the units
// and the text, passes the new texts as hints, and keeps edl.json on the raw words.
func TestSpeechStageAppliesGlossary(t *testing.T) {
	words := []provider.Word{
		{Text: "哈", Start: 0, End: 0.4}, {Text: "尔", Start: 0.4, End: 0.8},
		{Text: "嗯", Start: 1.0, End: 1.4},
		{Text: "哈", Start: 2.0, End: 2.4}, {Text: "尔", Start: 2.4, End: 2.8},
	}
	e := newEnv(t)
	asr, pid, rid := e.glossaryRun(t, words, "哈尔", "冰城", "冰城", "北方")
	tr := readTranscript(t, e, pid, rid)
	if want := []string{"北", "方", "嗯", "北", "方"}; !reflect.DeepEqual(texts(tr.Units), want) {
		t.Errorf("units = %q, want %q", texts(tr.Units), want)
	}
	if tr.Text != "北方嗯北方" {
		t.Errorf("text = %q", tr.Text)
	}
	if tr.Units[0].Start != 0 || tr.Units[1].End != 0.8 {
		t.Errorf("times = %+v", tr.Units)
	}
	calls := asr.Calls.All()
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].Hints, []string{"冰城", "北方"}) {
		t.Errorf("hints = %+v", calls)
	}

	// edl.json is the same as for a run with no glossary: it comes from the raw words.
	e2 := newEnv(t)
	asr2, pid2, rid2 := e2.glossaryRun(t, words)
	if c := asr2.Calls.All(); len(c) != 1 || len(c[0].Hints) != 0 {
		t.Errorf("hints without glossary = %+v", c)
	}
	b1, err := e.st.LoadEDL(pid, rid)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := e2.st.LoadEDL(pid2, rid2)
	if err != nil {
		t.Fatal(err)
	}
	var a, b edl.EDL
	if err := json.Unmarshal(b1, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b2, &b); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("edl differs with a glossary:\n%+v\n%+v", a, b)
	}
	tr2 := readTranscript(t, e2, pid2, rid2)
	if want := []string{"哈", "尔", "嗯", "哈", "尔"}; !reflect.DeepEqual(texts(tr2.Units), want) {
		t.Errorf("units without glossary = %q", texts(tr2.Units))
	}
}

// AC-6: the project page lists the pairs with the text escaped.
func TestProjectPageListsGlossary(t *testing.T) {
	e := newEnv(t)
	pid := e.newProject(t, "demo")
	body := e.get("/projects/" + pid).Body.String()
	if !strings.Contains(body, "glossary-empty") || strings.Contains(body, `class="glossary-empty muted" hidden`) {
		t.Errorf("an empty glossary must show the note")
	}
	if _, err := e.st.AddGlossary(pid, `<b>"x"</b>`, `a & b`); err != nil {
		t.Fatal(err)
	}
	rec := e.get("/projects/" + pid)
	body = rec.Body.String()
	if strings.Contains(body, "<b>") {
		t.Errorf("the page holds unescaped user text")
	}
	if !strings.Contains(body, "&lt;b&gt;") || !strings.Contains(body, "a &amp; b") {
		t.Errorf("the page does not list the pair: %s", body)
	}
	if !strings.Contains(body, `class="glossary-empty muted" hidden`) {
		t.Errorf("the empty note must be hidden when pairs exist")
	}
	if !strings.Contains(body, glossaryURL(pid)) {
		t.Errorf("the page lacks the remove URL")
	}
}

// AC-6: the remove route.
func TestRemoveGlossaryRoute(t *testing.T) {
	e := newEnv(t)
	pid := e.newProject(t, "demo")
	if _, err := e.st.AddGlossary(pid, "a", "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddGlossary(pid, "c", "d"); err != nil {
		t.Fatal(err)
	}

	rec := e.glossaryPost(pid, `{"old":"a","new":"b"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type = %q", ct)
	}
	var got struct {
		Glossary []store.GlossaryPair `json:"glossary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if want := pairs("c", "d"); !reflect.DeepEqual(got.Glossary, want) {
		t.Errorf("reply = %v, want %v", got.Glossary, want)
	}
	if p, _ := e.st.Get(pid); !reflect.DeepEqual(p.Glossary, pairs("c", "d")) {
		t.Errorf("stored = %v", p.Glossary)
	}
	// Removing an absent pair is a 200 that changes nothing.
	rec = e.glossaryPost(pid, `{"old":"a","new":"b"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"c"`) {
		t.Errorf("repeat = %d %s", rec.Code, rec.Body)
	}
	// An empty list is [], not null.
	e.glossaryPost(pid, `{"old":"c","new":"d"}`)
	rec = e.glossaryPost(pid, `{"old":"c","new":"d"}`)
	if !strings.Contains(rec.Body.String(), `"glossary":[]`) {
		t.Errorf("empty list = %s", rec.Body)
	}
}

func TestRemoveGlossaryErrors(t *testing.T) {
	e := newEnv(t)
	pid := e.newProject(t, "demo")
	for name, body := range map[string]string{
		"not json":      `x`,
		"unknown field": `{"old":"a","new":"b","x":1}`,
		"two objects":   `{"old":"a","new":"b"}{}`,
	} {
		if rec := e.glossaryPost(pid, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d", name, rec.Code)
		}
	}
	if rec := e.glossaryPost("0000000000000000", `{"old":"a","new":"b"}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown project: status = %d", rec.Code)
	}
	if rec := e.glossaryPost("bad", `{"old":"a","new":"b"}`); rec.Code != http.StatusNotFound {
		t.Errorf("bad id: status = %d", rec.Code)
	}
	big, _ := json.Marshal(map[string]string{"old": strings.Repeat("a", 5000), "new": "b"})
	if rec := e.glossaryPost(pid, string(big)); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("big body: status = %d", rec.Code)
	}
}
