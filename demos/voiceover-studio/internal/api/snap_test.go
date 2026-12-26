package api

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/provider"
)

const testRate = 48000

// loud returns seconds of constant loud audio.
func loud(seconds float64) []int16 {
	s := make([]int16, int(seconds*testRate))
	for i := range s {
		s[i] = 8000
	}
	return s
}

// level sets the samples in [from, to) seconds to amp.
func level(s []int16, from, to float64, amp int16) {
	for i := int(math.Round(from * testRate)); i < int(math.Round(to*testRate)) && i < len(s); i++ {
		s[i] = amp
	}
}

// wavFile builds a WAV file. With extra true it puts an odd-sized LIST chunk
// (with its pad byte) between fmt and data, as ffmpeg can.
func wavFile(rate uint32, samples []int16, extra bool) []byte {
	var b bytes.Buffer
	le := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	data := uint32(len(samples) * 2)
	b.WriteString("RIFF")
	le(uint32(0)) // the reader does not use the RIFF size
	b.WriteString("WAVEfmt ")
	le(uint32(16))
	le(uint16(1))
	le(uint16(1))
	le(rate)
	le(rate * 2)
	le(uint16(2))
	le(uint16(16))
	if extra {
		b.WriteString("LIST")
		le(uint32(5))
		b.WriteString("abcde")
		b.WriteByte(0) // pad
	}
	b.WriteString("data")
	le(data)
	le(samples)
	return b.Bytes()
}

// countingReader counts the bytes that ReadAt returns.
type countingReader struct {
	r io.ReaderAt
	n int
}

func (c *countingReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.n += n
	return n, err
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func snapOf(t *testing.T, wav []byte, edge float64, windowMS int, lo, hi float64) float64 {
	t.Helper()
	r := bytes.NewReader(wav)
	w, err := readWavLayout(r, int64(len(wav)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := snapEdge(r, w, edge, windowMS, lo, hi)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// AC-4: the edge moves to the quietest 10 ms frame.
func TestSnapEdgeQuietestFrame(t *testing.T) {
	s := loud(10)
	level(s, 5.055, 5.065, 0) // one quiet frame, 60 ms after the edge
	if got := snapOf(t, wavFile(testRate, s, false), 5.0, 120, 0, 10); !near(got, 5.06) {
		t.Errorf("snapped = %v, want 5.06", got)
	}
	// Quiet before the edge too: it works in both directions.
	s = loud(10)
	level(s, 4.935, 4.945, 0)
	if got := snapOf(t, wavFile(testRate, s, false), 5.0, 120, 0, 10); !near(got, 4.94) {
		t.Errorf("snapped = %v, want 4.94", got)
	}
}

// On a tie the candidate nearest the edge wins, so flat audio keeps the edge.
func TestSnapEdgeTie(t *testing.T) {
	if got := snapOf(t, wavFile(testRate, loud(10), false), 5.003, 120, 0, 10); got != 5.003 {
		t.Errorf("snapped = %v, want the original edge", got)
	}
	s := loud(10)
	level(s, 5.035, 5.045, 0) // k=4
	level(s, 4.955, 4.965, 0) // k=-4, same distance
	got := snapOf(t, wavFile(testRate, s, false), 5.0, 120, 0, 10)
	if !near(got, 5.04) && !near(got, 4.96) {
		t.Errorf("snapped = %v", got)
	}
	// The nearer of two quiet frames wins.
	s = loud(10)
	level(s, 5.025, 5.035, 0) // k=3
	level(s, 5.075, 5.085, 0) // k=8
	if got := snapOf(t, wavFile(testRate, s, false), 5.0, 120, 0, 10); !near(got, 5.03) {
		t.Errorf("snapped = %v, want 5.03", got)
	}
}

// AC-4: an edge never moves past the window.
func TestSnapEdgeWindowLimit(t *testing.T) {
	s := loud(10)
	level(s, 5.195, 5.205, 0) // 200 ms away
	wav := wavFile(testRate, s, false)
	if got := snapOf(t, wav, 5.0, 120, 0, 10); got != 5.0 {
		t.Errorf("window 120: snapped = %v, want 5", got)
	}
	if got := snapOf(t, wav, 5.0, 190, 0, 10); got != 5.0 {
		t.Errorf("window 190: snapped = %v, want 5", got)
	}
	if got := snapOf(t, wav, 5.0, 250, 0, 10); !near(got, 5.2) {
		t.Errorf("window 250: snapped = %v, want 5.2", got)
	}
	if got := snapOf(t, wav, 5.0, 0, 0, 10); got != 5.0 {
		t.Errorf("window 0: snapped = %v, want 5", got)
	}
}

// The window is whole frames counted with integers. A float division gives
// 28.999999999999996 for 290 ms and loses the last frame.
func TestSnapEdgeWindowEndFrame(t *testing.T) {
	for _, ms := range []int{290, 470, 120, 500} {
		s := loud(10)
		at := 5.0 + float64(ms)/1000
		level(s, at-0.005, at+0.005, 0) // the frame at the end of the window
		got := snapOf(t, wavFile(testRate, s, false), 5.0, ms, 0, 10)
		if !near(got, at) {
			t.Errorf("window %d: snapped = %v, want %v", ms, got, at)
		}
		// Not for a window that is one frame smaller.
		if got := snapOf(t, wavFile(testRate, s, false), 5.0, ms-10, 0, 10); got != 5.0 {
			t.Errorf("window %d: snapped = %v, want 5", ms-10, got)
		}
	}
}

// A restore with snap moves its edges outward only, so restoring the exact span
// of a cut leaves no applied piece of that cut.
func TestRestoreSnapOnlyWidens(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	d := fakeEDL()
	d.Segments = append(d.Segments, edl.Segment{Start: 5, End: 5.4, Action: edl.ActionCut, Reason: edl.ReasonFiller, Confidence: 1})
	d.Segments[1], d.Segments[2] = d.Segments[2], d.Segments[1] // keep the order of Start
	saveEDL(t, e, pid, rid, d)
	s := loud(10)
	level(s, 5.055, 5.065, 0) // quiet frame inside the range, near the start
	level(s, 5.335, 5.345, 0) // quiet frame inside the range, near the end
	writeMaster(t, e, pid, rid, wavFile(testRate, s, false))

	got := replyEDL(t, e.reviewPost(pid, rid, "restore", `{"start":5,"end":5.4,"snap":true}`))
	if rem := got.Removed(); len(rem) != 1 || rem[0].Start != 2.25 {
		t.Errorf("removed = %v, want only the pause", rem)
	}
	for _, sg := range got.Segments {
		if sg.Reason == edl.ReasonFiller && (sg.Start != 5 || sg.End != 5.4 || sg.Decision != edl.DecisionRejected) {
			t.Errorf("filler segment = %+v", sg)
		}
	}

	// A quiet frame outside the range widens it: a neighbouring cut that the
	// widened range reaches is restored too.
	d.Segments = append(d.Segments, edl.Segment{Start: 4.9, End: 4.99, Action: edl.ActionCut, Reason: edl.ReasonManual, Confidence: 1})
	d.Segments[1], d.Segments[2], d.Segments[3] = d.Segments[3], d.Segments[1], d.Segments[2]
	saveEDL(t, e, pid, rid, d)
	s = loud(10)
	level(s, 4.955, 4.965, 0) // 4.96, outside the range, before the start
	writeMaster(t, e, pid, rid, wavFile(testRate, s, false))
	got = replyEDL(t, e.reviewPost(pid, rid, "restore", `{"start":5,"end":5.4,"snap":true}`))
	for _, sg := range got.Segments {
		if sg.Reason == edl.ReasonManual && sg.Start == 4.96 && sg.Decision == edl.DecisionRejected {
			return
		}
	}
	t.Errorf("the widened range did not reach the cut at 4.9 to 4.99: %+v", got.Segments)
}

// AC-4: an edge stays between the bounds of the neighbouring transcript units.
func TestSnapEdgeBounds(t *testing.T) {
	s := loud(10)
	level(s, 5.055, 5.065, 0) // quiet, but beyond the upper bound
	level(s, 5.025, 5.035, 1000)
	wav := wavFile(testRate, s, false)
	units := []provider.Word{{Text: "a", Start: 4.6, End: 5.0}, {Text: "b", Start: 5.0, End: 5.08}}
	lo, hi := edgeBounds(5.0, 10, units)
	// Midpoints: 4.8 is at or before the edge, 5.04 is after it.
	if !near(lo, 4.8) || !near(hi, 5.04) {
		t.Fatalf("bounds = %v, %v", lo, hi)
	}
	if got := snapOf(t, wav, 5.0, 120, lo, hi); !near(got, 5.03) {
		t.Errorf("snapped = %v, want 5.03 (the quietest frame inside the bounds)", got)
	}

	// No units: the bounds are the recording.
	if lo, hi := edgeBounds(5.0, 10, nil); lo != 0 || hi != 10 {
		t.Errorf("bounds without units = %v, %v", lo, hi)
	}
}

// AC-4: an edge never leaves the recording.
func TestSnapEdgeRecordingLimit(t *testing.T) {
	s := loud(10)
	level(s, 0, 0.01, 0)
	wav := wavFile(testRate, s, false)
	if got := snapOf(t, wav, 0.02, 120, 0, 10); !near(got, 0) {
		t.Errorf("snapped = %v, want 0", got)
	}
	if got := snapOf(t, wav, 0.02, 120, 0.01, 10); got < 0.01 {
		t.Errorf("snapped = %v, below the lower bound", got)
	}
	// Near the end, a frame that would go past the source is not a candidate.
	if got := snapOf(t, wavFile(testRate, loud(10), false), 9.995, 120, 0, 10); got > 10 {
		t.Errorf("snapped = %v, past the end", got)
	}
}

// AC-5: the code reads the window only, and walks a LIST chunk.
func TestSnapReadsOnlyTheWindow(t *testing.T) {
	s := loud(600) // ten minutes
	level(s, 300.055, 300.065, 0)
	wav := wavFile(testRate, s, true)
	c := &countingReader{r: bytes.NewReader(wav)}
	w, err := readWavLayout(c, int64(len(wav)))
	if err != nil {
		t.Fatal(err)
	}
	if w.offset != 12+8+16+8+6+8 || w.samples != int64(len(s)) {
		t.Fatalf("layout = %+v", w)
	}
	got, err := snapEdge(c, w, 300.0, 120, 0, 600)
	if err != nil {
		t.Fatal(err)
	}
	if !near(got, 300.06) {
		t.Errorf("snapped = %v, want 300.06", got)
	}
	// The window holds 2*120 ms and one frame, in 2-byte samples, plus the headers.
	if limit := (2*120*testRate/1000+testRate/100)*2 + 128; c.n > limit {
		t.Errorf("read %d bytes, want at most %d", c.n, limit)
	}
}

func TestReadWavLayoutRefusals(t *testing.T) {
	for name, wav := range map[string][]byte{
		"44.1 kHz": wavFile(44100, loud(1), false),
		"not wav":  []byte("this is not a wav file at all"),
		"no data":  wavFile(testRate, nil, false)[:36],
	} {
		if _, err := readWavLayout(bytes.NewReader(wav), int64(len(wav))); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	// A data size past the end of the file is clamped.
	wav := wavFile(testRate, loud(1), false)
	binary.LittleEndian.PutUint32(wav[40:44], 0xFFFFFFFF)
	w, err := readWavLayout(bytes.NewReader(wav), int64(len(wav)))
	if err != nil || w.samples != testRate {
		t.Errorf("layout = %+v, %v", w, err)
	}
}

// writeMaster replaces master.wav of the recording and saves a transcript.
func writeMaster(t *testing.T, e *env, pid, rid string, wav []byte) {
	t.Helper()
	dir, err := e.st.RecordingDir(pid, rid)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "master.wav"), wav, 0o600); err != nil {
		t.Fatal(err)
	}
}

func saveUnits(t *testing.T, e *env, pid, rid string, units []provider.Word) {
	t.Helper()
	b, err := json.Marshal(transcriptFile{Units: units})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SaveTranscript(pid, rid, b); err != nil {
		t.Fatal(err)
	}
}

// AC-3, AC-4: the routes store the request times without snap, and snapped
// times with it.
func TestSnapThroughRoutes(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	s := loud(10)
	level(s, 8.055, 8.065, 0) // 60 ms after 8.0
	level(s, 8.995, 9.005, 0) // quiet at 9.0 already
	level(s, 9.015, 9.025, 0) // not nearer than the end edge itself
	writeMaster(t, e, pid, rid, wavFile(testRate, s, true))

	manual := func(d edl.EDL) edl.Segment {
		for _, sg := range d.Segments {
			if sg.Reason == edl.ReasonManual {
				return sg
			}
		}
		t.Fatalf("no manual cut in %+v", d.Segments)
		return edl.Segment{}
	}
	if sg := manual(replyEDL(t, e.reviewPost(pid, rid, "cut", `{"start":8,"end":9}`))); sg.Start != 8 || sg.End != 9 {
		t.Errorf("without snap: %+v", sg)
	}
	saveEDL(t, e, pid, rid, fakeEDL())
	if sg := manual(replyEDL(t, e.reviewPost(pid, rid, "cut", `{"start":8,"end":9,"snap":false}`))); sg.Start != 8 || sg.End != 9 {
		t.Errorf("snap false: %+v", sg)
	}
	saveEDL(t, e, pid, rid, fakeEDL())
	sg := manual(replyEDL(t, e.reviewPost(pid, rid, "cut", `{"start":8,"end":9,"snap":true}`)))
	if !near(sg.Start, 8.06) || sg.End != 9 {
		t.Errorf("snap true: %+v, want 8.06 to 9", sg)
	}
	if got := storedEDL(t, e, pid, rid); manual(got) != sg {
		t.Errorf("stored %+v, reply %+v", manual(got), sg)
	}

	// With a transcript, the unit midpoints bound the edge. The unit that
	// follows 8.0 has its midpoint at 8.04, before the quiet frame.
	saveEDL(t, e, pid, rid, fakeEDL())
	saveUnits(t, e, pid, rid, []provider.Word{{Text: "a", Start: 7.5, End: 7.9}, {Text: "b", Start: 8.0, End: 8.08}})
	sg = manual(replyEDL(t, e.reviewPost(pid, rid, "cut", `{"start":8,"end":9,"snap":true}`)))
	if sg.Start > 8.04+1e-9 || sg.Start < 7.7-1e-9 {
		t.Errorf("start %v is outside the unit bounds", sg.Start)
	}
}

// AC-4: a window of 0 turns snapping off.
func TestSnapWindowZero(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	e.srv.snapWindowMS = 0
	s := loud(10)
	level(s, 8.055, 8.065, 0)
	writeMaster(t, e, pid, rid, wavFile(testRate, s, false))
	sg := replyEDL(t, e.reviewPost(pid, rid, "cut", `{"start":8,"end":9,"snap":true}`)).Segments[2]
	if sg.Start != 8 || sg.End != 9 {
		t.Errorf("segment = %+v", sg)
	}
}

// AC-4: when the snapped edges give start >= end, both edges stay.
func TestSnapCrossingEdgesKeepOriginals(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	s := loud(10)
	level(s, 8.055, 8.065, 0)
	writeMaster(t, e, pid, rid, wavFile(testRate, s, false))
	// Both edges snap to 8.06, so start >= end.
	sg := replyEDL(t, e.reviewPost(pid, rid, "cut", `{"start":8.0,"end":8.02,"snap":true}`)).Segments[2]
	if sg.Start != 8.0 || sg.End != 8.02 {
		t.Errorf("segment = %+v, want the original edges", sg)
	}
}

// A master that is not 48 kHz mono s16le gives 500 and changes nothing.
func TestSnapBadMaster(t *testing.T) {
	e, _, pid, rid := renderEnv(t)
	writeMaster(t, e, pid, rid, wavFile(44100, loud(10), false))
	if rec := e.reviewPost(pid, rid, "cut", `{"start":8,"end":9,"snap":true}`); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if rec := e.reviewPost(pid, rid, "restore", `{"start":2,"end":3,"snap":true}`); rec.Code != http.StatusInternalServerError {
		t.Errorf("restore status = %d, want 500", rec.Code)
	}
	// Without snap the same master is no problem.
	replyEDL(t, e.reviewPost(pid, rid, "cut", `{"start":8,"end":9}`))
}
