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
		`data-audio="` + base + `/master.wav"`,
		`data-edl="` + base + `/edl.json"`,
		`data-decision="` + base + `/edl/decision"`,
		`data-cut="` + base + `/edl/cut"`,
		"/static/vendor/wavesurfer/wavesurfer.min.js",
		"/static/vendor/wavesurfer/regions.min.js",
		"/static/review.js",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page misses %q", want)
		}
	}
	// The page loads no script from another host.
	if m := regexp.MustCompile(`<script[^>]+src="(?:https?:)?//`).FindString(page); m != "" {
		t.Errorf("page loads a script from another host: %s", m)
	}
}

func TestReviewStaticFiles(t *testing.T) {
	e := newEnv(t)
	for _, f := range []string{
		"review.js",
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
