// Package align compares timed ASR words with the saved script. It finds the
// readings of each script line, and it turns the words outside every reading
// into EDL segments: filler words, false starts and retakes. A line that has no
// reading is reported as missing.
//
// The package runs no model and no subprocess. Its input is a script and a
// list of words.
package align

import (
	"sort"
	"strings"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/provider"
)

// Defaults of Options.
const (
	// DefaultMinRatio is the smallest share of the tokens of a line that a run
	// of ASR words must match to count as a reading of the line.
	DefaultMinRatio = 0.6
	// DefaultMinTokens is the smallest number of matched tokens of a reading.
	DefaultMinTokens = 1
)

// Confidence of the segments that Align returns.
const (
	ConfFiller     = 0.9
	ConfRetake     = 0.8
	ConfFalseStart = 0.5
)

// Alignment scores. A match must score more than the cost of the gaps that it
// needs, so a reading can skip an inserted word.
const (
	scoreMatch    = 2
	scoreMismatch = -1
	scoreGap      = -1
)

// defaultFillers are the filler words that Align knows. The words are in the
// form that Tokenize gives, with no space.
var defaultFillers = []string{
	"um", "umm", "uh", "uhh", "er", "erm", "ah", "hmm", "hm", "mm", "mmm", "uhm",
	"嗯", "呃", "啊", "额", "那个", "就是",
}

// Options changes the behavior of Align. A zero field selects its default.
type Options struct {
	// MinRatio is the smallest matched share of the tokens of a line (0 to 1).
	MinRatio float64
	// MinTokens is the smallest number of matched tokens of a reading.
	MinTokens int
	// Fillers replaces the default filler words. Each entry is one ASR word
	// in the form that Tokenize gives, joined with no space.
	Fillers []string
}

// Result is the output of Align.
type Result struct {
	// Segments are cuts, in order of Start.
	Segments []edl.Segment
	// Missing are the script lines that the speaker did not read.
	Missing []edl.MissingLine
}

type scriptLine struct {
	index  int
	text   string
	tokens []string
}

// reading is a run of ASR words that matches one script line.
type reading struct {
	line       int // index in the slice of script lines
	first, end int // first and last matched token in the ASR stream
	matched    []int
}

// Align compares words with script. Line indexes in the result count every
// line of script, also the empty ones.
func Align(script string, words []provider.Word, opts Options) Result {
	if opts.MinRatio <= 0 {
		opts.MinRatio = DefaultMinRatio
	}
	if opts.MinTokens <= 0 {
		opts.MinTokens = DefaultMinTokens
	}
	list := opts.Fillers
	if list == nil {
		list = defaultFillers
	}
	fillers := newFillerSet(list)

	var lines []scriptLine
	for i, raw := range strings.Split(script, "\n") {
		text := strings.TrimSpace(raw)
		if toks := Tokenize(text); len(toks) > 0 {
			lines = append(lines, scriptLine{i, text, toks})
		}
	}
	stream := wordTokens(words)
	readings := findReadings(lines, stream, opts)

	// Classify each word: part of a reading, or free.
	inReading := make([]bool, len(words))
	wordMatched := make([]bool, len(words))
	for _, r := range readings {
		for _, j := range r.matched {
			wordMatched[stream[j].word] = true
		}
	}
	// A filler is a run of whole words that no reading uses. A filler of more
	// than one character can span adjacent words.
	fillerRuns := matchFillers(words, fillers, wordMatched)
	inFiller := make([]bool, len(words))
	for first, fr := range fillerRuns {
		for w := first; w <= fr.last; w++ {
			inFiller[w] = true
		}
	}
	for _, r := range readings {
		for w := stream[r.first].word; w <= stream[r.end].word; w++ {
			// An unmatched filler inside a reading is a filler cut. Any other
			// unmatched word is a recognition error inside the reading.
			if wordMatched[w] || !inFiller[w] {
				inReading[w] = true
			}
		}
	}

	var res Result
	var retakes []edl.Segment
	perLine := map[int][]reading{}
	for _, r := range readings {
		perLine[r.line] = append(perLine[r.line], r)
	}
	for _, rs := range perLine {
		sort.Slice(rs, func(a, b int) bool { return rs[a].first < rs[b].first })
		for _, r := range rs[:len(rs)-1] {
			retakes = append(retakes, edl.Segment{
				Start:      words[stream[r.first].word].Start,
				End:        words[stream[r.end].word].End,
				Action:     edl.ActionCut,
				Reason:     edl.ReasonRetake,
				Confidence: ConfRetake,
			})
		}
	}

	var free []edl.Segment
	hasTokens := make([]bool, len(words))
	for _, t := range stream {
		hasTokens[t.word] = true
	}
	run := -1 // first word of the current run of false-start words
	last := -1
	flush := func() {
		if run >= 0 {
			free = append(free, edl.Segment{
				Start: words[run].Start, End: words[last].End,
				Action: edl.ActionCut, Reason: edl.ReasonFalseStart,
				Confidence: ConfFalseStart, Suggestion: true,
			})
		}
		run = -1
	}
	for w := range words {
		switch {
		case !hasTokens[w]:
			// Punctuation only: it does not break a run.
		case inReading[w]:
			flush()
		case inFiller[w]:
			flush()
			if fr, ok := fillerRuns[w]; ok {
				free = append(free, edl.Segment{
					Start: words[w].Start, End: words[fr.last].End,
					Action: edl.ActionCut, Reason: edl.ReasonFiller, Confidence: ConfFiller,
				})
			}
		default:
			if run < 0 {
				run = w
			}
			last = w
		}
	}
	flush()

	for _, s := range free {
		if !overlapsAny(s, retakes) {
			res.Segments = append(res.Segments, s)
		}
	}
	res.Segments = append(res.Segments, retakes...)
	kept := res.Segments[:0]
	for _, s := range res.Segments {
		if s.End > s.Start {
			kept = append(kept, s)
		}
	}
	res.Segments = kept
	sort.SliceStable(res.Segments, func(i, j int) bool { return res.Segments[i].Start < res.Segments[j].Start })

	for li, l := range lines {
		if len(perLine[li]) == 0 {
			res.Missing = append(res.Missing, edl.MissingLine{Index: l.index, Text: l.text})
		}
	}
	return res
}

func overlapsAny(s edl.Segment, others []edl.Segment) bool {
	for _, o := range others {
		if s.Start < o.End && o.Start < s.End {
			return true
		}
	}
	return false
}

// candidate is the best local alignment of one line.
type candidate struct {
	ok         bool
	first, end int
	matched    []int
}

func (c candidate) ratio(tokens int) float64 { return float64(len(c.matched)) / float64(tokens) }

// findReadings finds the readings with a greedy search. Each round claims the
// best reading of all lines, and the tokens of a claimed reading cannot be
// used again. A line can have more than one reading.
func findReadings(lines []scriptLine, stream []token, opts Options) []reading {
	claimed := make([]bool, len(stream))
	cands := make([]candidate, len(lines))
	valid := make([]bool, len(lines))
	var out []reading
	for {
		best := -1
		for i, l := range lines {
			if !valid[i] {
				cands[i] = bestAlignment(l.tokens, stream, claimed)
				valid[i] = true
			}
			c := cands[i]
			if !c.ok || len(c.matched) < opts.MinTokens || c.ratio(len(l.tokens)) < opts.MinRatio {
				continue
			}
			if best < 0 || better(c, l, cands[best], lines[best]) {
				best = i
			}
		}
		if best < 0 {
			return out
		}
		c := cands[best]
		out = append(out, reading{line: best, first: c.first, end: c.end, matched: c.matched})
		// Claim whole words: no other reading can start or end inside a word
		// that this reading uses.
		lo, hi := c.first, c.end
		for lo > 0 && stream[lo-1].word == stream[c.first].word {
			lo--
		}
		for hi+1 < len(stream) && stream[hi+1].word == stream[c.end].word {
			hi++
		}
		for j := lo; j <= hi; j++ {
			claimed[j] = true
		}
		for i := range lines {
			if cands[i].ok && cands[i].first <= hi && lo <= cands[i].end {
				valid[i] = false
			}
		}
	}
}

// better reports whether candidate a of line la beats candidate b of line lb.
func better(a candidate, la scriptLine, b candidate, lb scriptLine) bool {
	// More matched tokens first: a long line that is read with one error must
	// claim its words before a short line can take one of them.
	if len(a.matched) != len(b.matched) {
		return len(a.matched) > len(b.matched)
	}
	ra, rb := a.ratio(len(la.tokens)), b.ratio(len(lb.tokens))
	if ra != rb {
		return ra > rb
	}
	return a.first < b.first
}

// bestAlignment finds the best local alignment (Smith-Waterman) of line in
// stream. A claimed token is a wall: no alignment passes through it.
func bestAlignment(line []string, stream []token, claimed []bool) candidate {
	m, n := len(line), len(stream)
	if m == 0 || n == 0 {
		return candidate{}
	}
	w := n + 1
	h := make([]int, (m+1)*w)
	bestScore, bi, bj := 0, 0, 0
	for i := 1; i <= m; i++ {
		for j := 1; j <= n; j++ {
			if claimed[j-1] {
				continue // stays 0
			}
			diag := scoreMismatch
			if line[i-1] == stream[j-1].text {
				diag = scoreMatch
			}
			v := h[(i-1)*w+j-1] + diag
			if g := h[(i-1)*w+j] + scoreGap; g > v {
				v = g
			}
			if g := h[i*w+j-1] + scoreGap; g > v {
				v = g
			}
			if v < 0 {
				v = 0
			}
			h[i*w+j] = v
			if v > bestScore {
				bestScore, bi, bj = v, i, j
			}
		}
	}
	if bestScore == 0 {
		return candidate{}
	}

	c := candidate{ok: true, first: -1, end: -1}
	i, j := bi, bj
	for i > 0 && j > 0 && h[i*w+j] > 0 {
		cur := h[i*w+j]
		diag := scoreMismatch
		if line[i-1] == stream[j-1].text {
			diag = scoreMatch
		}
		switch {
		case !claimed[j-1] && cur == h[(i-1)*w+j-1]+diag:
			if diag == scoreMatch {
				c.matched = append(c.matched, j-1)
			}
			i--
			j--
		case cur == h[(i-1)*w+j]+scoreGap:
			i--
		default:
			j--
		}
	}
	if len(c.matched) == 0 {
		return candidate{}
	}
	sort.Ints(c.matched)
	c.first, c.end = c.matched[0], c.matched[len(c.matched)-1]
	return c
}
