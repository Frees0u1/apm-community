package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"voiceover-studio/internal/provider"
)

// whisperZhUnits are the units that the whisper provider returns for
// internal/provider/testdata/whisper_zh.json (see TestParseWhisperJSONChinese).
func whisperZhUnits() []provider.Word {
	return []provider.Word{
		{Text: "嗯，", Start: 0.3, End: 0.8},
		{Text: "欢", Start: 0.8, End: 1.0},
		{Text: "迎", Start: 1.0, End: 1.2},
		{Text: "来到", Start: 1.2, End: 1.6},
		{Text: "演", Start: 1.6, End: 1.9},
		{Text: "示。", Start: 1.9, End: 2.2},
	}
}

func transcriptURL(pid, rid string) string {
	return "/projects/" + pid + "/recordings/" + rid + "/transcript.json"
}

type notFoundBody struct {
	Error  string `json:"error"`
	Reason string `json:"reason"`
}

// AC-1, AC-3: a detection with the speech stage stores the units and the joined
// text, the route returns them, and a second detection replaces the file.
func TestTranscriptStoredAndServed(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	e.runPauses(t, pid, rid, provider.NameFake, &countingASR{words: whisperZhUnits()})

	rec := e.get(transcriptURL(pid, rid))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var got transcriptFile
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Units, whisperZhUnits()) || got.Text != "嗯，欢迎来到演示。" {
		t.Errorf("transcript = %+v", got)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type = %q", ct)
	}
	// The file sits next to edl.json in the recording folder.
	dir, _ := e.st.RecordingDir(pid, rid)
	if _, err := os.Stat(filepath.Join(dir, "transcript.json")); err != nil {
		t.Error(err)
	}

	// A second detection replaces it.
	e.runPauses(t, pid, rid, provider.NameFake, &countingASR{words: []provider.Word{{Text: "Hi", Start: 0, End: 1}}})
	if err := json.Unmarshal(e.get(transcriptURL(pid, rid)).Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Text != "Hi" || len(got.Units) != 1 {
		t.Errorf("transcript after second detection = %+v", got)
	}
}

// AC-2, AC-3, AC-8: a detection without the speech stage replaces the old transcript
// with a reason. The route then answers 404 with that reason.
func TestTranscriptReplacedWithReason(t *testing.T) {
	cases := []struct {
		name    string
		asrName string
		asr     provider.ASR
		reason  string
	}{
		{"off", provider.NameNone, nil, asrOffText},
		{"not configured", provider.NameFake, nil, asrNotConfiguredText},
		{"failed", provider.NameFake, &countingASR{err: os.ErrInvalid}, asrFailedText},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			pid, rid := e.recording(t)
			e.runPauses(t, pid, rid, provider.NameFake, &countingASR{words: whisperZhUnits()})
			if e.get(transcriptURL(pid, rid)).Code != http.StatusOK {
				t.Fatal("no transcript after the first detection")
			}
			sum, _ := e.runPauses(t, pid, rid, tc.asrName, tc.asr)
			rec := e.get(transcriptURL(pid, rid))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
			}
			var body notFoundBody
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Reason != tc.reason || body.Error == "" {
				t.Errorf("body = %+v, want reason %q", body, tc.reason)
			}
			// The same fixed text as the detection summary.
			if tc.reason != sum.ASRSkipped && tc.reason != sum.ASRError {
				t.Errorf("reason %q differs from the summary %+v", tc.reason, sum)
			}
		})
	}
}

// AC-3: no file gives 404 with an empty reason. A malformed ID gives 404 too.
func TestTranscriptNotFound(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	for _, url := range []string{
		transcriptURL(pid, rid),
		transcriptURL(pid, "zzzz"),
		transcriptURL("zzzz", rid),
		transcriptURL("0123456789abcdef", rid),
		transcriptURL(pid, "0123456789abcdef"),
	} {
		rec := e.get(url)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d", url, rec.Code)
			continue
		}
		var body notFoundBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err == nil && body.Reason != "" {
			t.Errorf("%s: reason = %q", url, body.Reason)
		}
	}
}

// The recognizer heard nothing: no units and no reason. The route answers 404.
func TestTranscriptEmptyRecognition(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	e.runPauses(t, pid, rid, provider.NameFake, &countingASR{})
	rec := e.get(transcriptURL(pid, rid))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
}
