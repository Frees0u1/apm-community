package api

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"voiceover-studio/internal/provider"
	"voiceover-studio/prompts"
)

const goodAnswer = `{"script":"Polished text."}`

// polishEnv makes a project that holds script and a server with the scripted LLM.
func polishEnv(t *testing.T, llm *provider.FakeLLM, script string) (*env, string) {
	t.Helper()
	e := newEnvLLM(t, "fake", llm)
	id := e.newProject(t, "P")
	if rec := e.postForm("/projects/"+id+"/script", url.Values{"script": {script}}); rec.Code != http.StatusOK {
		t.Fatalf("save status = %d", rec.Code)
	}
	return e, id
}

func storedScript(t *testing.T, e *env, id string) string {
	t.Helper()
	p, err := e.st.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return p.Script
}

// AC-1, AC-2
func TestPolishShowsBothTextsAndKeepsStore(t *testing.T) {
	llm := provider.NewScriptedLLM(provider.Reply{Text: goodAnswer})
	e, id := polishEnv(t, llm, "Original text.")
	rec := e.postForm("/projects/"+id+"/polish", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Original text.") || !strings.Contains(body, "Polished text.") {
		t.Errorf("panel misses a text: %s", body)
	}
	if got := storedScript(t, e, id); got != "Original text." {
		t.Errorf("stored script changed: %q", got)
	}
	reqs := llm.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	if reqs[0].Task != "polish" || reqs[0].System != prompts.Polish || reqs[0].User != "Original text." {
		t.Errorf("request = %+v", reqs[0])
	}
	if strings.TrimSpace(prompts.Polish) == "" {
		t.Error("embedded prompt is empty")
	}
}

func TestPolishEmptyScript(t *testing.T) {
	llm := provider.NewScriptedLLM(provider.Reply{Text: goodAnswer})
	e, id := polishEnv(t, llm, "  ")
	rec := e.postForm("/projects/"+id+"/polish", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", rec.Code)
	}
	if len(llm.Requests()) != 0 {
		t.Error("the LLM was called for an empty script")
	}
}

func TestPolishUnknownProject(t *testing.T) {
	e := newEnv(t)
	if rec := e.postForm("/projects/0123456789abcdef/polish", nil); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d", rec.Code)
	}
}

// AC-3
func TestPolishAccept(t *testing.T) {
	e, id := polishEnv(t, &provider.FakeLLM{}, "Original text.")
	rec := e.postForm("/projects/"+id+"/polish/accept", url.Values{"script": {"Polished text."}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if got := storedScript(t, e, id); got != "Polished text." {
		t.Errorf("stored script = %q", got)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "data-polish-accepted") || !strings.Contains(body, "Polished text.") {
		t.Errorf("accepted text missing: %s", body)
	}
	// The editor element must stay: the teleprompter listens on it.
	if strings.Contains(body, "hx-swap-oob") || strings.Contains(body, `id="script"`) {
		t.Errorf("reply replaces the editor element: %s", body)
	}
}

// A script of maxScript bytes of non-ASCII text is about 3*maxScript bytes
// after form encoding. Accept must take it, as Validate takes it.
func TestPolishAcceptLargeEncodedScript(t *testing.T) {
	e, id := polishEnv(t, &provider.FakeLLM{}, "Original text.")
	big := strings.Repeat("é", maxScript/2)
	rec := e.postForm("/projects/"+id+"/polish/accept", url.Values{"script": {big}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := storedScript(t, e, id); got != big {
		t.Errorf("stored script has %d bytes", len(got))
	}
}

func TestStaticPolishJSKeepsEditor(t *testing.T) {
	e := newEnv(t)
	rec := e.get("/static/polish.js")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	for _, want := range []string{`"input"`, "data-polish-accepted", "editor.value"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("polish.js misses %q", want)
		}
	}
}

func TestPolishAcceptRefusals(t *testing.T) {
	e, id := polishEnv(t, &provider.FakeLLM{}, "Original text.")
	if rec := e.postForm("/projects/"+id+"/polish/accept", url.Values{"script": {" "}}); rec.Code != http.StatusBadRequest {
		t.Errorf("empty status = %d", rec.Code)
	}
	big := strings.Repeat("a", maxScript+1)
	if rec := e.postForm("/projects/"+id+"/polish/accept", url.Values{"script": {big}}); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("large status = %d", rec.Code)
	}
	if rec := e.postForm("/projects/0123456789abcdef/polish/accept", url.Values{"script": {"x"}}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown status = %d", rec.Code)
	}
	if got := storedScript(t, e, id); got != "Original text." {
		t.Errorf("stored script changed: %q", got)
	}
}

// AC-4
func TestPolishRejectSendsNoWrite(t *testing.T) {
	llm := provider.NewScriptedLLM(provider.Reply{Text: goodAnswer})
	e, id := polishEnv(t, llm, "Original text.")
	rec := e.postForm("/projects/"+id+"/polish", nil)
	body := rec.Body.String()
	i := strings.Index(body, "data-polish-reject")
	if i < 0 {
		t.Fatalf("reject button missing: %s", body)
	}
	start := strings.LastIndex(body[:i], "<button")
	end := i + strings.Index(body[i:], ">")
	if strings.Contains(body[start:end], "hx-post") {
		t.Errorf("reject button sends a request: %s", body[start:end])
	}
	if got := storedScript(t, e, id); got != "Original text." {
		t.Errorf("stored script changed: %q", got)
	}
}

// AC-5
func TestPolishInvalidAnswers(t *testing.T) {
	llm := provider.NewScriptedLLM(
		provider.Reply{Text: "not json at https://secret.example"},
		provider.Reply{Text: `{"script":""}`},
	)
	e, id := polishEnv(t, llm, "Original text.")
	rec := e.postForm("/projects/"+id+"/polish", nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "invalid answer") {
		t.Errorf("message missing: %s", body)
	}
	for _, leak := range []string{"secret.example", "not json", "empty", "ErrInvalid", "llm answer"} {
		if strings.Contains(body, leak) {
			t.Errorf("body leaks %q: %s", leak, body)
		}
	}
	if got := storedScript(t, e, id); got != "Original text." {
		t.Errorf("stored script changed: %q", got)
	}
}

func TestPolishTransportErrorHidesDetail(t *testing.T) {
	llm := provider.NewScriptedLLM(provider.Reply{Err: errors.New("dial tcp 10.1.2.3:11434: refused")})
	e, id := polishEnv(t, llm, "Original text.")
	rec := e.postForm("/projects/"+id+"/polish", nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "10.1.2.3") {
		t.Errorf("body leaks the host: %s", rec.Body)
	}
	if got := storedScript(t, e, id); got != "Original text." {
		t.Errorf("stored script changed: %q", got)
	}
}

// AC-6
func TestPolishWithoutServer(t *testing.T) {
	for name, llm := range map[string]provider.LLM{
		"none": mustNone(t),
		"dead": &provider.FakeLLM{ModelsErr: errors.New("down")},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnvLLM(t, name, llm)
			id := e.newProject(t, "P")
			e.postForm("/projects/"+id+"/script", url.Values{"script": {"Original text."}})

			if rec := e.get("/projects/" + id); rec.Code != http.StatusOK {
				t.Fatalf("page status = %d", rec.Code)
			}
			st := e.get("/projects/" + id + "/polish/status")
			if st.Code != http.StatusOK {
				t.Fatalf("status = %d", st.Code)
			}
			if !strings.Contains(st.Body.String(), " disabled>") || strings.Contains(st.Body.String(), "hx-post") {
				t.Errorf("button is not disabled: %s", st.Body)
			}
			rec := e.postForm("/projects/"+id+"/polish", nil)
			if rec.Code < 500 {
				t.Errorf("polish status = %d", rec.Code)
			}
			if got := storedScript(t, e, id); got != "Original text." {
				t.Errorf("stored script changed: %q", got)
			}
		})
	}
}

func TestPolishStatusEnabled(t *testing.T) {
	e, id := polishEnv(t, &provider.FakeLLM{ModelList: []string{"m"}}, "Original text.")
	st := e.get("/projects/" + id + "/polish/status")
	body := st.Body.String()
	if strings.Contains(body, " disabled>") || !strings.Contains(body, `hx-post="/projects/`+id+`/polish"`) {
		t.Errorf("button is not enabled: %s", body)
	}
}

func TestPolishStatusUnknownProject(t *testing.T) {
	e := newEnv(t)
	if rec := e.get("/projects/0123456789abcdef/polish/status"); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d", rec.Code)
	}
}

// AC-7
func TestPolishEscapesOutput(t *testing.T) {
	ans := `{"script":"<script>alert(1)</script> \"q\" <b>x</b>"}`
	llm := provider.NewScriptedLLM(provider.Reply{Text: ans})
	e, id := polishEnv(t, llm, "Original <i>text</i>.")
	body := e.postForm("/projects/"+id+"/polish", nil).Body.String()
	for _, raw := range []string{"<script>alert", "<b>x</b>", "<i>text</i>"} {
		if strings.Contains(body, raw) {
			t.Errorf("body holds raw markup %q: %s", raw, body)
		}
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("escaped output missing: %s", body)
	}
	acc := e.postForm("/projects/"+id+"/polish/accept", url.Values{"script": {"<script>alert(1)</script>"}})
	if strings.Contains(acc.Body.String(), "<script>alert") {
		t.Errorf("accept reply holds raw markup: %s", acc.Body)
	}
}

func mustNone(t *testing.T) provider.LLM {
	t.Helper()
	l, err := provider.NewLLM(provider.LLMOptions{Name: provider.NameNone})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestProjectPageHasPolishPanel(t *testing.T) {
	e, id := polishEnv(t, &provider.FakeLLM{}, "x")
	body := e.get("/projects/" + id).Body.String()
	for _, want := range []string{`hx-get="/projects/` + id + `/polish/status"`, `id="polish-panel"`, "/static/polish.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("page misses %q", want)
		}
	}
}
