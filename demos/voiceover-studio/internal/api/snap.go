package api

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"

	"voiceover-studio/internal/pipeline"
	"voiceover-studio/internal/provider"
)

// snapFrameSamples is the length of one snap frame: 10 ms at the master rate.
const snapFrameSamples = pipeline.MasterRate / 100

// wavData is the place of the sample data in a master file.
type wavData struct {
	offset  int64 // byte offset of the first sample
	samples int64 // number of samples
}

// readWavLayout walks the RIFF chunks of a master file up to the data chunk.
// It does not assume a 44-byte header. It accepts only 48 kHz mono s16le.
func readWavLayout(f io.ReaderAt, size int64) (wavData, error) {
	var head [12]byte
	if _, err := f.ReadAt(head[:], 0); err != nil {
		return wavData{}, fmt.Errorf("read wav header: %w", err)
	}
	if string(head[0:4]) != "RIFF" || string(head[8:12]) != "WAVE" {
		return wavData{}, errors.New("not a wav file")
	}
	haveFmt := false
	pos := int64(12)
	for pos+8 <= size {
		var ch [8]byte
		if _, err := f.ReadAt(ch[:], pos); err != nil {
			return wavData{}, fmt.Errorf("read wav chunk: %w", err)
		}
		id, n := string(ch[0:4]), int64(binary.LittleEndian.Uint32(ch[4:8]))
		body := pos + 8
		switch id {
		case "fmt ":
			if n < 16 {
				return wavData{}, errors.New("wav fmt chunk is too short")
			}
			var b [16]byte
			if _, err := f.ReadAt(b[:], body); err != nil {
				return wavData{}, fmt.Errorf("read wav fmt: %w", err)
			}
			tag := binary.LittleEndian.Uint16(b[0:2])
			chans := binary.LittleEndian.Uint16(b[2:4])
			rate := binary.LittleEndian.Uint32(b[4:8])
			bits := binary.LittleEndian.Uint16(b[14:16])
			// 0xFFFE is WAVE_FORMAT_EXTENSIBLE, which ffmpeg writes for some layouts.
			if (tag != 1 && tag != 0xFFFE) || chans != 1 || rate != pipeline.MasterRate || bits != 16 {
				return wavData{}, fmt.Errorf("master is not 48 kHz mono s16le (tag %d, %d ch, %d Hz, %d bit)", tag, chans, rate, bits)
			}
			haveFmt = true
		case "data":
			if !haveFmt {
				return wavData{}, errors.New("wav data chunk before fmt chunk")
			}
			// A streamed file can hold 0xFFFFFFFF or a size past the end of the file.
			if n > size-body {
				n = size - body
			}
			return wavData{offset: body, samples: n / 2}, nil
		}
		pos = body + n + n&1 // chunks are padded to an even size
	}
	return wavData{}, errors.New("wav has no data chunk")
}

// edgeBounds returns the span that a snapped edge must stay inside: the
// recording, and the midpoints of the transcript units on each side of the edge.
func edgeBounds(edge, source float64, units []provider.Word) (lo, hi float64) {
	lo, hi = 0, source
	for _, u := range units {
		m := (u.Start + u.End) / 2
		if math.IsNaN(m) || math.IsInf(m, 0) {
			continue
		}
		if m <= edge {
			lo = math.Max(lo, m)
		} else {
			hi = math.Min(hi, m)
		}
	}
	return lo, hi
}

// snapEdge moves edge to the frame with the lowest short-time energy within
// windowMS, inside [lo, hi]. The candidates are 10 ms apart, counted from the
// edge. It reads only the part of the file that holds the candidates. On a tie
// it keeps the candidate nearest the edge.
func snapEdge(f io.ReaderAt, w wavData, edge float64, windowMS int, lo, hi float64) (float64, error) {
	const rate = pipeline.MasterRate
	frame := 1.0 / 100
	maxK := windowMS / 10 // whole frames; integer math has no rounding error
	// Candidate k sits at edge + k*frame. Keep those inside [lo, hi].
	minK, topK := -maxK, maxK
	for minK <= topK && edge+float64(minK)*frame < lo {
		minK++
	}
	for topK >= minK && edge+float64(topK)*frame > hi {
		topK--
	}
	if minK > topK || minK > 0 || topK < 0 {
		return edge, nil
	}
	half := int64(snapFrameSamples / 2)
	centre := func(k int) int64 { return int64(math.Round((edge + float64(k)*frame) * rate)) }
	first := centre(minK) - half
	last := centre(topK) + half // exclusive
	if first < 0 {
		first = 0
	}
	if last > w.samples {
		last = w.samples
	}
	if last <= first {
		return edge, nil
	}
	buf := make([]byte, (last-first)*2)
	if _, err := f.ReadAt(buf, w.offset+first*2); err != nil && !errors.Is(err, io.EOF) {
		return edge, fmt.Errorf("read master: %w", err)
	}
	sample := func(i int64) float64 {
		return float64(int16(binary.LittleEndian.Uint16(buf[(i-first)*2:])))
	}
	energy := func(k int) (float64, bool) {
		a, b := centre(k)-half, centre(k)+half
		if a < first {
			a = first
		}
		if b > last {
			b = last
		}
		if b <= a {
			return 0, false
		}
		var sum float64
		for i := a; i < b; i++ {
			v := sample(i)
			sum += v * v
		}
		// The mean keeps a short frame at the end of the file from looking quiet.
		return sum / float64(b-a), true
	}
	bestK, bestE, found := 0, 0.0, false
	for d := 0; d <= maxK; d++ {
		for _, k := range []int{-d, d} {
			if d == 0 && k != 0 || k < minK || k > topK {
				continue
			}
			if e, ok := energy(k); ok && (!found || e < bestE) {
				bestK, bestE, found = k, e, true
			}
		}
	}
	if bestK == 0 {
		return edge, nil
	}
	return float64(centre(bestK)) / rate, nil
}

// snapRange snaps both edges of [start, end] in the master file. When the
// snapped edges give start >= end, it returns the original edges. With outward
// true, start moves only earlier and end only later, so the range never gets
// smaller. A restore uses this, so it cannot leave a sliver of an old cut.
func (s *Server) snapRange(pid, rid, master string, start, end, source float64, outward bool) (float64, float64, error) {
	if s.snapWindowMS <= 0 {
		return start, end, nil
	}
	f, err := os.Open(master)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	w, err := readWavLayout(f, st.Size())
	if err != nil {
		return 0, 0, err
	}
	units := s.transcriptUnits(pid, rid)
	win := s.snapWindowMS
	lo, hi := edgeBounds(start, source, units)
	if outward {
		hi = math.Min(hi, start)
	}
	ns, err := snapEdge(f, w, start, win, lo, hi)
	if err != nil {
		return 0, 0, err
	}
	lo, hi = edgeBounds(end, source, units)
	if outward {
		lo = math.Max(lo, end)
	}
	ne, err := snapEdge(f, w, end, win, lo, hi)
	if err != nil {
		return 0, 0, err
	}
	if !(ns < ne) {
		return start, end, nil
	}
	return ns, ne, nil
}

// transcriptUnits returns the units of transcript.json. It returns nil when the
// file is missing or unreadable, or holds no units.
func (s *Server) transcriptUnits(pid, rid string) []provider.Word {
	b, err := s.store.LoadTranscript(pid, rid)
	if err != nil {
		return nil
	}
	var t transcriptFile
	if err := json.Unmarshal(b, &t); err != nil {
		return nil
	}
	return t.Units
}
