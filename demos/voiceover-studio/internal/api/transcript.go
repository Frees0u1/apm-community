package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"unicode/utf8"

	"voiceover-studio/internal/align"
	"voiceover-studio/internal/provider"
	"voiceover-studio/internal/store"
)

// spread gives the units in parts a share of [t0, t1] in proportion to their
// rune count. The first start is t0, the last end is t1, and each start is the
// end of the unit before it. When t1 > t0, the starts increase strictly. When
// t1 == t0, every unit gets [t0, t0].
func spread(t0, t1 float64, parts []string) []provider.Word {
	total := 0
	for _, p := range parts {
		total += utf8.RuneCountInString(p)
	}
	out := make([]provider.Word, len(parts))
	cum := 0
	prev := t0
	for i, p := range parts {
		cum += utf8.RuneCountInString(p)
		end := t0 + (t1-t0)*float64(cum)/float64(total)
		if i == len(parts)-1 {
			end = t1
		}
		out[i] = provider.Word{Text: p, Start: prev, End: end}
		prev = end
	}
	return out
}

// matchRuns returns the start indices of the runs that a replacement changes,
// from left to right. The run at sel is always one. With all, every other run of
// n units whose joined text equals old is one too, if it overlaps no earlier
// run. The scan reads the original units only, so a run that a replacement
// makes is never matched again.
func matchRuns(units []provider.Word, sel, n int, old string, all bool) []int {
	if !all {
		return []int{sel}
	}
	var runs []int
	for i := 0; i < len(units); {
		switch {
		case i == sel:
			runs = append(runs, i)
			i += n
		case i < sel && i+n > sel:
			i++ // overlaps the selected run
		case i+n <= len(units) && align.JoinText(units[i:i+n]) == old:
			runs = append(runs, i)
			i += n
		default:
			i++
		}
	}
	return runs
}

// sameTexts reports whether the units have exactly the texts in parts.
func sameTexts(units []provider.Word, parts []string) bool {
	if len(units) != len(parts) {
		return false
	}
	for i := range units {
		if units[i].Text != parts[i] {
			return false
		}
	}
	return true
}

// recordGlossary is called once for each replacement that has all set, with the
// old and the new text. It does nothing yet: the glossary of a project fills it
// in later. Until then it does nothing unless a test sets s.glossary.
func (s *Server) recordGlossary(pid, old, new string) {
	if s.glossary != nil {
		s.glossary(pid, old, new)
	}
}

// replaceTranscript replaces a run of units of transcript.json with the units of
// a text. The new units share the time range of the old run. With all, it also
// replaces every other run that has the same text. It changes no other file.
func (s *Server) replaceTranscript(w http.ResponseWriter, r *http.Request) {
	pid, rid := r.PathValue("id"), r.PathValue("rid")
	// Pointers show a missing field: a plain number would decode as 0.
	var req struct {
		Start *int   `json:"start"`
		End   *int   `json:"end"`
		Text  string `json:"text"`
		All   bool   `json:"all"`
		// Old is the joined text that the client saw for units[start:end]. When it
		// is set and the units are no longer the same, the route answers 409.
		Old *string `json:"old"`
	}
	if !decodeReview(w, r, &req) {
		return
	}
	if req.Start == nil || req.End == nil {
		http.Error(w, "start 和 end 是必填项", http.StatusBadRequest)
		return
	}
	start, end := *req.Start, *req.End
	parts := provider.SplitText(req.Text)
	if start < 0 || start >= end || len(parts) == 0 {
		http.Error(w, "范围或文本无效", http.StatusBadRequest)
		return
	}

	unlock := s.lockEDL(pid, rid)
	defer unlock()
	if j := s.jobs.get(jobKey(pid, rid)); j != nil {
		if st, _ := j.snapshot(); st.State == stateRunning {
			http.Error(w, "这段录音正在检测停顿", http.StatusConflict)
			return
		}
	}
	notFound := func() {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "没有识别文本", "reason": ""})
	}
	b, err := s.store.LoadTranscript(pid, rid)
	if errors.Is(err, store.ErrNotFound) {
		notFound()
		return
	}
	if err != nil {
		http.Error(w, "读取失败", http.StatusInternalServerError)
		return
	}
	var t transcriptFile
	if err := json.Unmarshal(b, &t); err != nil {
		log.Printf("parse transcript: %v", err)
		http.Error(w, "读取失败", http.StatusInternalServerError)
		return
	}
	if len(t.Units) == 0 {
		notFound()
		return
	}
	if end > len(t.Units) {
		http.Error(w, "范围超出识别文本", http.StatusBadRequest)
		return
	}

	n := end - start
	old := align.JoinText(t.Units[start:end])
	if req.Old != nil && *req.Old != old {
		http.Error(w, "识别文本已变化,请刷新后再试", http.StatusConflict)
		return
	}
	runs := matchRuns(t.Units, start, n, old, req.All)
	next := make([]provider.Word, 0, len(t.Units))
	pos := 0
	for _, at := range runs {
		next = append(next, t.Units[pos:at]...)
		run := t.Units[at : at+n]
		if sameTexts(run, parts) {
			next = append(next, run...)
		} else {
			next = append(next, spread(run[0].Start, run[n-1].End, parts)...)
		}
		pos = at + n
	}
	next = append(next, t.Units[pos:]...)

	t.Units = next
	t.Text = align.JoinText(next)
	// Write the file directly. saveTranscript removes the old file when a write
	// fails, which is right for a new detection but wrong for an edit.
	out, err := json.Marshal(t)
	if err == nil {
		err = s.store.SaveTranscript(pid, rid, out)
	}
	if err != nil {
		log.Printf("save transcript %s/%s: %v", pid, rid, err)
		http.Error(w, "保存失败", http.StatusInternalServerError)
		return
	}
	if req.All {
		s.recordGlossary(pid, old, align.JoinText(spread(0, 1, parts)))
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out)
}
