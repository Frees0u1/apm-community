package api

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sync"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/store"
)

// maxReviewBody limits the JSON body of a review request.
const maxReviewBody = 4 << 10

// edlLocks holds one mutex for each recording. A review write and the save of
// a detection result take the same mutex, so one cannot replace the other's
// result with stale data.
type edlLocks struct {
	mu sync.Mutex
	m  map[string]*sync.Mutex
}

// lockEDL locks the EDL of one recording and returns the function that unlocks it.
func (s *Server) lockEDL(pid, rid string) (unlock func()) {
	key := jobKey(pid, rid)
	s.edlLocks.mu.Lock()
	if s.edlLocks.m == nil {
		s.edlLocks.m = map[string]*sync.Mutex{}
	}
	m := s.edlLocks.m[key]
	if m == nil {
		m = &sync.Mutex{}
		s.edlLocks.m[key] = m
	}
	s.edlLocks.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// decodeReview reads a JSON body with a size limit and no unknown fields.
func decodeReview(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxReviewBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
			return false
		}
		http.Error(w, "bad request body", http.StatusBadRequest)
		return false
	}
	if dec.More() {
		http.Error(w, "bad request body", http.StatusBadRequest)
		return false
	}
	return true
}

// reviewEDL runs one read-modify-write of the stored EDL under the recording lock.
// change returns the new EDL, or a status and message when it refuses. The reply
// is the new EDL as JSON. reviewEDL writes the error replies itself.
func (s *Server) reviewEDL(w http.ResponseWriter, r *http.Request, pid, rid string, change func(edl.EDL) (edl.EDL, int, string)) {
	unlock := s.lockEDL(pid, rid)
	defer unlock()

	if j := s.jobs.get(jobKey(pid, rid)); j != nil {
		if st, _ := j.snapshot(); st.State == stateRunning {
			http.Error(w, "a pause detection runs for this recording", http.StatusConflict)
			return
		}
	}
	b, err := s.store.LoadEDL(pid, rid)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "read failed", http.StatusInternalServerError)
		return
	}
	var cur edl.EDL
	if err := json.Unmarshal(b, &cur); err != nil || cur.Validate() != nil {
		http.Error(w, "the stored EDL is not valid", http.StatusUnprocessableEntity)
		return
	}
	next, code, msg := change(cur)
	if code != 0 {
		http.Error(w, msg, code)
		return
	}
	if err := next.Validate(); err != nil {
		http.Error(w, "the new EDL is not valid", http.StatusUnprocessableEntity)
		return
	}
	out, err := json.MarshalIndent(next, "", "  ")
	if err == nil {
		err = s.store.SaveEDL(pid, rid, out)
	}
	if err != nil {
		http.Error(w, "save failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out)
}

// edlDecision stores the review decision of one segment.
func (s *Server) edlDecision(w http.ResponseWriter, r *http.Request) {
	pid, rid, _, ok := s.recordingMaster(w, r)
	if !ok {
		return
	}
	// Pointers show a missing field: a plain number would decode as 0 and match segment 0.
	var req struct {
		Index    *int     `json:"index"`
		Start    *float64 `json:"start"`
		End      *float64 `json:"end"`
		Decision string   `json:"decision"`
	}
	if !decodeReview(w, r, &req) {
		return
	}
	if req.Index == nil || req.Start == nil || req.End == nil {
		http.Error(w, "index, start and end are required", http.StatusBadRequest)
		return
	}
	if req.Decision != edl.DecisionAccepted && req.Decision != edl.DecisionRejected {
		http.Error(w, "decision must be accepted or rejected", http.StatusBadRequest)
		return
	}
	i := *req.Index
	s.reviewEDL(w, r, pid, rid, func(e edl.EDL) (edl.EDL, int, string) {
		// start and end together tell the segment from a manual cut or a new
		// detection result that has the same index or the same start.
		if i < 0 || i >= len(e.Segments) || e.Segments[i].Start != *req.Start || e.Segments[i].End != *req.End {
			return e, http.StatusConflict, "the segment changed, reload the EDL"
		}
		segs := append([]edl.Segment(nil), e.Segments...)
		segs[i].Decision = req.Decision
		e.Segments = segs
		return e, 0, ""
	})
}

// edlCut stores a manual cut.
func (s *Server) edlCut(w http.ResponseWriter, r *http.Request) {
	pid, rid, _, ok := s.recordingMaster(w, r)
	if !ok {
		return
	}
	var req struct {
		Start *float64 `json:"start"`
		End   *float64 `json:"end"`
	}
	if !decodeReview(w, r, &req) {
		return
	}
	if req.Start == nil || req.End == nil {
		http.Error(w, "start and end are required", http.StatusBadRequest)
		return
	}
	start, end := *req.Start, *req.End
	if math.IsNaN(start) || math.IsInf(start, 0) || math.IsNaN(end) || math.IsInf(end, 0) || !(start < end) {
		http.Error(w, "start must be a number below end", http.StatusBadRequest)
		return
	}
	s.reviewEDL(w, r, pid, rid, func(e edl.EDL) (edl.EDL, int, string) {
		// Merge clips an added segment without an error, so check the range here.
		if start < 0 || end > e.Source {
			return e, http.StatusBadRequest, "the range is outside the recording"
		}
		return edl.Merge(e, []edl.Segment{{
			Start: start, End: end, Action: edl.ActionCut,
			Reason: edl.ReasonManual, Confidence: 1,
		}}), 0, ""
	})
}
