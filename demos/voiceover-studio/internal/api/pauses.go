package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"voiceover-studio/internal/align"
	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/provider"
	"voiceover-studio/internal/store"
)

const (
	// maxJobs limits the pause detections that run at the same time on the server.
	maxJobs = 2
	// defaultJobTimeout limits one detection job. It is the only time limit of a run.
	defaultJobTimeout = 10 * time.Minute
	// heartbeat is the time between comment lines on an idle event stream.
	heartbeat = 15 * time.Second
)

// Detector finds the pauses in the master file and returns the EDL.
// progress gets values from 0 to 1.
type Detector func(ctx context.Context, file string, progress func(float64)) (edl.EDL, error)

// Job states.
const (
	stateRunning = "running"
	stateDone    = "done"
	stateError   = "error"
)

// PauseSummary is the result of a finished detection.
type PauseSummary struct {
	Segments       int           `json:"segments"`
	Suggestions    int           `json:"suggestions"`
	RemovedSeconds float64       `json:"removed_seconds"`
	SourceSeconds  float64       `json:"source_seconds"`
	OutputSeconds  float64       `json:"output_seconds"`
	Items          []edl.Segment `json:"items"`
	// ByReason counts the segments for each reason.
	ByReason map[string]int `json:"by_reason"`
	// MissingLines are the script lines that the speaker did not read (level 1).
	MissingLines []edl.MissingLine `json:"missing_lines,omitempty"`
	// ASRError is a fixed text. It is set when speech recognition failed and the
	// result holds the pauses only. Details go to the server log.
	ASRError string `json:"asr_error,omitempty"`
	// ASRSkipped is a fixed text. It is set when the speech stage did not run
	// because it is off or not configured.
	ASRSkipped string `json:"asr_skipped,omitempty"`
}

func summarize(e edl.EDL) PauseSummary {
	m := e.Map()
	sum := PauseSummary{
		Segments:       len(e.Segments),
		RemovedSeconds: m.RemovedTotal(),
		SourceSeconds:  e.Source,
		OutputSeconds:  m.OutputDuration(),
		Items:          e.Segments,
		ByReason:       map[string]int{},
		MissingLines:   e.MissingLines,
	}
	for _, s := range e.Segments {
		if s.Suggestion {
			sum.Suggestions++
		}
		sum.ByReason[s.Reason]++
	}
	return sum
}

// Fixed texts of ASRError.
const (
	asrFailedText  = "语音识别失败,结果只包含停顿"
	asrTimeoutText = "语音识别用时过长,结果只包含停顿"
)

// Fixed texts of ASRSkipped.
const (
	asrOffText           = "语音识别已关闭(asr.provider 为 none),结果只包含停顿"
	asrNotConfiguredText = "语音识别未配置,结果只包含停顿"
	asrNoProjectText     = "无法读取项目,未运行语音识别,结果只包含停顿"
)

type jobState struct {
	State    string
	Progress float64
	Err      string
	Result   *PauseSummary
}

// job is one detection run. Subscribers read its state; they hold no state of their own,
// so a subscriber that leaves cannot leak a goroutine or block the job.
type job struct {
	mu      sync.Mutex
	st      jobState
	changed chan struct{} // closed and replaced at each change
}

func newJob() *job {
	return &job{st: jobState{State: stateRunning}, changed: make(chan struct{})}
}

func (j *job) update(f func(*jobState)) {
	j.mu.Lock()
	f(&j.st)
	close(j.changed)
	j.changed = make(chan struct{})
	j.mu.Unlock()
}

// snapshot returns the current state and a channel that closes at the next change.
func (j *job) snapshot() (jobState, <-chan struct{}) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.st, j.changed
}

var errBusy = errors.New("too many detections are running")

// registry keeps one job for each recording and limits the number of running jobs.
type registry struct {
	mu   sync.Mutex
	jobs map[string]*job
	slot chan struct{}
}

func newRegistry(limit int) *registry {
	return &registry{jobs: map[string]*job{}, slot: make(chan struct{}, limit)}
}

func (r *registry) get(key string) *job {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.jobs[key]
}

// start runs run in the background, unless a job for key is already running.
// It returns the job and whether this call started it. A finished job for the
// same key is replaced.
func (r *registry) start(key string, run func(*job)) (*job, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j := r.jobs[key]; j != nil {
		if st, _ := j.snapshot(); st.State == stateRunning {
			return j, false, nil
		}
	}
	select {
	case r.slot <- struct{}{}:
	default:
		return nil, false, errBusy
	}
	j := newJob()
	r.jobs[key] = j
	go func() {
		defer func() { <-r.slot }()
		defer func() {
			if p := recover(); p != nil {
				log.Printf("pause detection panic: %v", p)
				j.update(func(s *jobState) { s.State, s.Err = stateError, "检测失败" })
			}
		}()
		run(j)
	}()
	return j, true, nil
}

func jobKey(pid, rid string) string { return pid + "/" + rid }

// recordingMaster returns the master file of the recording named in the URL.
// It writes the error reply itself.
func (s *Server) recordingMaster(w http.ResponseWriter, r *http.Request) (pid, rid, file string, ok bool) {
	pid, rid = r.PathValue("id"), r.PathValue("rid")
	dir, err := s.store.RecordingDir(pid, rid)
	if err != nil {
		http.NotFound(w, r)
		return "", "", "", false
	}
	file = filepath.Join(dir, "master.wav")
	if _, err := os.Stat(file); err != nil {
		http.NotFound(w, r)
		return "", "", "", false
	}
	return pid, rid, file, true
}

// startPauses starts a detection job for one recording, or reports the job that runs.
func (s *Server) startPauses(w http.ResponseWriter, r *http.Request) {
	pid, rid, file, ok := s.recordingMaster(w, r)
	if !ok {
		return
	}
	if s.detect == nil {
		http.Error(w, "服务器没有安装 ffmpeg", http.StatusServiceUnavailable)
		return
	}
	j, started, err := s.jobs.start(jobKey(pid, rid), func(j *job) { s.runDetection(j, pid, rid, file) })
	if errors.Is(err, errBusy) {
		http.Error(w, "正在运行的检测太多,请稍后再试", http.StatusServiceUnavailable)
		return
	}
	st, _ := j.snapshot()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"started": started, "state": st.State})
}

// runDetection runs in the background. Its context does not depend on the request.
func (s *Server) runDetection(j *job, pid, rid, file string) {
	ctx, cancel := context.WithTimeout(context.Background(), s.jobTimeout)
	defer cancel()
	fail := func(msg string) { j.update(func(st *jobState) { st.State, st.Err = stateError, msg }) }

	// Level 1 needs the speech recognizer. A script is optional: with no
	// script, the job finds fillers only.
	withASR := s.asr != provider.NameNone && s.asrP != nil
	skipped := ""
	switch {
	case s.asr == provider.NameNone:
		skipped = asrOffText
	case s.asrP == nil:
		skipped = asrNotConfiguredText
	}
	var script string
	var glossary []store.GlossaryPair
	if withASR {
		p, err := s.store.Get(pid)
		if err != nil {
			// Without the project, the job cannot tell a script from none.
			log.Printf("read project %s: %v", pid, err)
			withASR = false
			skipped = asrNoProjectText
		} else {
			if strings.TrimSpace(p.Script) != "" {
				script = p.Script
			}
			glossary = p.Glossary
		}
	}
	// The pause stage fills the first half of the bar when the ASR stage follows.
	scale := 1.0
	if withASR {
		scale = 0.5
	}

	e, err := s.detect(ctx, file, func(p float64) { j.update(func(st *jobState) { st.Progress = p * scale }) })
	if err != nil {
		log.Printf("pause detection %s/%s: %v", pid, rid, err)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			fail("检测用时过长")
			return
		}
		fail("检测失败")
		return
	}
	asrError := ""
	var words []provider.Word
	if withASR {
		j.update(func(st *jobState) { st.Progress = 0.5 })
		merged, w, err := s.alignSpeech(ctx, file, script, glossary, e)
		if err != nil {
			log.Printf("speech recognition %s/%s: %v", pid, rid, err)
			asrError = asrFailedText
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				asrError = asrTimeoutText
			}
		} else {
			e = merged
			// Only the transcript gets the glossary. The EDL came from the raw words.
			words = applyGlossary(w, glossary)
		}
	}
	b, err := json.MarshalIndent(e, "", "  ")
	if err == nil {
		unlock := s.lockEDL(pid, rid)
		err = s.store.SaveEDL(pid, rid, b)
		if err == nil {
			s.saveTranscript(pid, rid, words, skipped, asrError)
		}
		unlock()
	}
	if err != nil {
		log.Printf("save edl %s/%s: %v", pid, rid, err)
		fail("无法保存结果")
		return
	}
	sum := summarize(e)
	sum.ASRError = asrError
	sum.ASRSkipped = skipped
	j.update(func(st *jobState) { st.State, st.Progress, st.Result = stateDone, 1, &sum })
}

// alignSpeech transcribes the master file, compares the words with the script
// and merges the resulting segments and missing lines into base.
// It also returns the recognized words. The new texts of the glossary go to the
// recognizer as hints. The glossary does not change the words that it returns.
func (s *Server) alignSpeech(ctx context.Context, file, script string, glossary []store.GlossaryPair, base edl.EDL) (edl.EDL, []provider.Word, error) {
	words, err := s.asrP.Transcribe(ctx, file, provider.TranscribeOptions{Hints: glossaryHints(glossary)})
	if err != nil {
		return edl.EDL{}, nil, err
	}
	var res align.Result
	if strings.TrimSpace(script) == "" {
		res.Segments = align.Fillers(words, align.Options{})
	} else {
		res = align.Align(script, words, align.Options{})
	}
	merged := edl.Merge(base, res.Segments)
	merged.MissingLines = res.Missing
	if err := merged.Validate(); err != nil {
		return edl.EDL{}, nil, fmt.Errorf("merged edl: %w", err)
	}
	return merged, words, nil
}

// transcriptFile is the content of transcript.json. After a detection without
// recognized text, Units is empty and one reason text explains why.
type transcriptFile struct {
	Units      []provider.Word `json:"units"`
	Text       string          `json:"text,omitempty"`
	ASRSkipped string          `json:"asr_skipped,omitempty"`
	ASRError   string          `json:"asr_error,omitempty"`
}

// saveTranscript replaces transcript.json of a recording. The caller holds the
// EDL lock. When the write fails, the job logs the error and removes the old
// file, so an old transcript never stays next to a new EDL.
func (s *Server) saveTranscript(pid, rid string, words []provider.Word, skipped, asrError string) {
	t := transcriptFile{Units: []provider.Word{}, ASRSkipped: skipped, ASRError: asrError}
	if len(words) > 0 {
		t.Units = words
		t.Text = align.JoinText(words)
	}
	b, err := json.Marshal(t)
	if err == nil {
		err = s.store.SaveTranscript(pid, rid, b)
	}
	if err != nil {
		log.Printf("save transcript %s/%s: %v", pid, rid, err)
		if err := s.store.RemoveTranscript(pid, rid); err != nil {
			log.Printf("remove transcript %s/%s: %v", pid, rid, err)
		}
	}
}

// pauseEvents streams the state of the job as server-sent events:
// progress, then done or error. A late subscriber first gets the current state.
func (s *Server) pauseEvents(w http.ResponseWriter, r *http.Request) {
	pid, rid, _, ok := s.recordingMaster(w, r)
	if !ok {
		return
	}
	j := s.jobs.get(jobKey(pid, rid))
	if j == nil {
		http.Error(w, "这段录音没有检测任务", http.StatusNotFound)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "不支持流式输出", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(event string, v any) bool {
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		st, changed := j.snapshot()
		switch st.State {
		case stateDone:
			send("done", st.Result)
			return
		case stateError:
			send("error", map[string]string{"error": st.Err})
			return
		default:
			if !send("progress", map[string]float64{"progress": st.Progress}) {
				return
			}
		}
	wait:
		for {
			select {
			case <-changed:
				break wait
			case <-tick.C:
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return
				}
				fl.Flush()
			case <-r.Context().Done():
				return
			}
		}
	}
}

// transcriptJSON returns the stored transcript of a recording. It answers 404
// when no transcript exists or when the file holds no units. The 404 body is JSON
// with the fixed reason that the detection stored, empty when there is none.
func (s *Server) transcriptJSON(w http.ResponseWriter, r *http.Request) {
	notFound := func(reason string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "没有识别文本", "reason": reason})
	}
	b, err := s.store.LoadTranscript(r.PathValue("id"), r.PathValue("rid"))
	if errors.Is(err, store.ErrNotFound) {
		notFound("")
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
		reason := t.ASRError
		if reason == "" {
			reason = t.ASRSkipped
		}
		notFound(reason)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// edlJSON returns the stored EDL of a recording.
func (s *Server) edlJSON(w http.ResponseWriter, r *http.Request) {
	b, err := s.store.LoadEDL(r.PathValue("id"), r.PathValue("rid"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "读取失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}
