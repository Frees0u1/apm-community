package api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestProjectPageHasReviewPanel(t *testing.T) {
	e := newEnv(t)
	pid, rid := e.recording(t)
	base := "/projects/" + pid + "/recordings/" + rid
	page := e.do(httptest.NewRequest("GET", "/projects/"+pid, nil)).Body.String()
	for _, want := range []string{
		`class="review"`,
		`data-preview="` + base + `/preview"`,
		`<input type="range" class="preview-seek"`,
		`aria-label="播放位置"`,
		`class="review-playhead"`,
		`class="preview-retry`,
		`data-edl="` + base + `/edl.json"`,
		`data-decision="` + base + `/edl/decision"`,
		`data-cut="` + base + `/edl/cut"`,
		`data-restore="` + base + `/edl/restore"`,
		`class="transcript-actions"`,
		"/static/vendor/wavesurfer/wavesurfer.min.js",
		"/static/vendor/wavesurfer/regions.min.js",
		"/static/review.js",
		"/static/preview.js",
		`data-crossfade-ms="20"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page misses %q", want)
		}
	}
	// The page no longer names master.wav for the review panel: one route feeds it.
	if strings.Contains(page, `data-audio=`) {
		t.Error("the review panel still has a data-audio attribute")
	}
	// The page loads no script from another host.
	if m := regexp.MustCompile(`<script[^>]+src="(?:https?:)?//`).FindString(page); m != "" {
		t.Errorf("page loads a script from another host: %s", m)
	}
}

func TestProjectPageCrossfadeFollowsConfig(t *testing.T) {
	e := newEnv(t)
	pid, _ := e.recording(t)
	e.srv.renderSettings.CrossfadeMS = 27
	page := e.do(httptest.NewRequest("GET", "/projects/"+pid, nil)).Body.String()
	if !strings.Contains(page, `<main class="wide" data-crossfade-ms="27">`) {
		t.Errorf("page does not carry the configured crossfade")
	}
}

// The waveform must get its samples from the decoded buffer. If review.js gave
// wavesurfer a url, or read the audio itself, the page would load the recording twice.
func TestReviewWaveHasNoAudioRequest(t *testing.T) {
	e := newEnv(t)
	js := e.do(httptest.NewRequest("GET", "/static/review.js", nil)).Body.String()
	i := strings.Index(js, "WaveSurfer.create(")
	if i < 0 {
		t.Fatal("review.js does not create a waveform")
	}
	j := strings.Index(js[i:], "});")
	if j < 0 {
		t.Fatal("cannot find the end of the WaveSurfer.create options")
	}
	opts := js[i : i+j]
	if regexp.MustCompile(`\burl\s*:`).MatchString(opts) {
		t.Error("review.js creates the waveform with a url option")
	}
	for _, want := range []string{"peaks:", "duration:"} {
		if !strings.Contains(opts, want) {
			t.Errorf("review.js creates the waveform without %s", want)
		}
	}
	// The only fetch( calls of review.js read the EDL and post a decision.
	for _, bad := range []string{"master.wav", "dataset.audio", "/preview"} {
		if strings.Contains(js, bad) {
			t.Errorf("review.js names %q", bad)
		}
	}
}

// Wavesurfer scales the peaks it gets in place when one is above 1. The waveform must
// get a reduced copy, never the channel arrays that playback reads.
func TestPreviewGivesWaveformACopy(t *testing.T) {
	e := newEnv(t)
	js := e.do(httptest.NewRequest("GET", "/static/preview.js", nil)).Body.String()
	if n := strings.Count(js, "getChannelData("); n != 1 {
		t.Fatalf("preview.js calls getChannelData( %d times, want 1 (in reducePeaks)", n)
	}
	i := strings.Index(js, "function reducePeaks(")
	j := strings.Index(js, "getChannelData(")
	if i < 0 || j < i || !strings.Contains(js, "reducePeaks(buf)") {
		t.Error("getChannelData( is not used inside reducePeaks, or reducePeaks is not called")
	}
}

// The preview must make no request while it plays. The one read of the preview
// route is in loadSource, and no other call to fetch or XMLHttpRequest may appear.
func TestPreviewMakesOneRequest(t *testing.T) {
	e := newEnv(t)
	js := e.do(httptest.NewRequest("GET", "/static/preview.js", nil)).Body.String()
	if n := strings.Count(js, "fetch("); n != 1 {
		t.Fatalf("preview.js has %d calls to fetch(, want 1", n)
	}
	if strings.Contains(js, "XMLHttpRequest") {
		t.Error("preview.js uses XMLHttpRequest")
	}
	i := strings.Index(js, "function loadSource(")
	j := strings.Index(js, "fetch(")
	if i < 0 || j < i || j > i+200 {
		t.Error("the only fetch( is not inside loadSource")
	}
}

// A stop in the middle of the wave clicks. Every stop must come after a fade to 0.
func TestPreviewStopsWithFade(t *testing.T) {
	e := newEnv(t)
	js := e.do(httptest.NewRequest("GET", "/static/preview.js", nil)).Body.String()
	if strings.Contains(js, ".stop()") {
		t.Error("preview.js stops a node at once with .stop()")
	}
	if !strings.Contains(js, "linearRampToValueAtTime(0, now + xf)") || !strings.Contains(js, ".stop(now + xf)") {
		t.Error("preview.js does not fade a node to 0 before it stops it")
	}
}

func TestReviewStaticFiles(t *testing.T) {
	e := newEnv(t)
	for _, f := range []string{
		"review.js",
		"preview.js",
		"vendor/wavesurfer/wavesurfer.min.js",
		"vendor/wavesurfer/regions.min.js",
		"vendor/wavesurfer/LICENSE",
		"vendor/wavesurfer/VERSION",
	} {
		rec := e.do(httptest.NewRequest("GET", "/static/"+f, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%s status = %d", f, rec.Code)
		}
		if rec.Body.Len() == 0 {
			t.Errorf("%s is empty", f)
		}
	}
}
