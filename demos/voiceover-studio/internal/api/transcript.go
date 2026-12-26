package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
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

// matchRuns returns the runs that a replacement changes, from left to right. The
// run at sel, n units long, is always one. With all, every other run of units
// whose joined text equals old is one too (see runLen), if it overlaps no
// earlier run. The scan reads the original units only, so a run that a
// replacement makes is never matched again. A glossary has no selection: it
// passes sel = -1.
func matchRuns(units []provider.Word, sel, n int, old string, all bool) []run {
	if !all {
		return []run{{sel, n}}
	}
	var runs []run
	for i := 0; i < len(units); {
		if i == sel {
			runs = append(runs, run{i, n})
			i += n
			continue
		}
		m := runLen(units, i, old)
		if m == 0 || (i < sel && i+m > sel) { // no match, or it overlaps the selected run
			i++
			continue
		}
		runs = append(runs, run{i, m})
		i += m
	}
	return runs
}

// run is a stretch of n units that starts at index at.
type run struct{ at, n int }

// runLen returns the number of units from units[i] whose joined text equals old,
// or 0 when no such run starts at i. It works on the joined text, not on a unit
// count: a recognizer can give one unit for several characters (whisper has
// tokens of two Han characters), so the same text can be a different number of
// units in two transcripts. A longer join always starts with a shorter one, so
// the scan stops as soon as the join is no longer a prefix of old.
func runLen(units []provider.Word, i int, old string) int {
	if old == "" {
		return 0
	}
	for j := i + 1; j <= len(units); j++ {
		joined := align.JoinText(units[i:j])
		if joined == old {
			return j - i
		}
		if !strings.HasPrefix(old, joined) {
			return 0
		}
	}
	return 0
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

// replaceRuns returns a copy of units in which each run that matchRuns finds is
// replaced by the units of parts. A run keeps its time range, and a run that
// already has the texts of parts stays as it is. It never changes units.
func replaceRuns(units []provider.Word, sel, n int, old string, parts []string, all bool) []provider.Word {
	next := make([]provider.Word, 0, len(units))
	pos := 0
	for _, r := range matchRuns(units, sel, n, old, all) {
		next = append(next, units[pos:r.at]...)
		from := units[r.at : r.at+r.n]
		if sameTexts(from, parts) {
			next = append(next, from...)
		} else {
			next = append(next, spread(from[0].Start, from[r.n-1].End, parts)...)
		}
		pos = r.at + r.n
	}
	return append(next, units[pos:]...)
}

// applyGlossary applies the pairs to units in list order, so a later pair sees
// the result of an earlier one. Each pair replaces every non-overlapping run of
// units whose joined text equals the old text, from left to right, the same way
// as a replacement with all. The match is on the joined text, so a recognizer
// unit that holds several characters matches too. It never changes units.
func applyGlossary(units []provider.Word, glossary []store.GlossaryPair) []provider.Word {
	out := append([]provider.Word(nil), units...)
	for _, g := range glossary {
		parts := provider.SplitText(g.New)
		if len(parts) == 0 {
			continue
		}
		out = replaceRuns(out, -1, 0, g.Old, parts, true)
	}
	return out
}

// glossaryHints returns the new texts of the glossary, in list order.
func glossaryHints(glossary []store.GlossaryPair) []string {
	hints := make([]string, 0, len(glossary))
	for _, g := range glossary {
		hints = append(hints, g.New)
	}
	return hints
}

// recordGlossary is called once for each replacement that has all set, with the
// old and the new text. It adds the pair to the glossary of the project. A store
// error goes to the log only: the transcript is saved already, so the reply
// stays 200. A test can set s.glossary to see the calls instead.
func (s *Server) recordGlossary(pid, old, new string) {
	if s.glossary != nil {
		s.glossary(pid, old, new)
		return
	}
	if _, err := s.store.AddGlossary(pid, old, new); err != nil {
		log.Printf("add glossary %s: %v", pid, err)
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
	next := replaceRuns(t.Units, start, n, old, parts, req.All)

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
