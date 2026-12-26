package align

import (
	"strings"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/provider"
)

// ConfFillerSuggestion is the confidence of a filler that Fillers only suggests.
// It is lower than ConfFiller.
const ConfFillerSuggestion = 0.6

// suggestedFillers are the fillers that Fillers suggests and does not apply.
// Each one is often a real word. The keys are in the form that Tokenize gives,
// joined with no space.
var suggestedFillers = map[string]bool{"啊": true, "那个": true, "就是": true}

// fillerSet is a set of filler words in the joined form of Tokenize.
type fillerSet struct {
	set       map[string]bool
	maxTokens int
}

func newFillerSet(list []string) fillerSet {
	fs := fillerSet{set: map[string]bool{}}
	for _, f := range list {
		toks := Tokenize(f)
		if len(toks) == 0 {
			continue
		}
		fs.set[strings.Join(toks, "")] = true
		if len(toks) > fs.maxTokens {
			fs.maxTokens = len(toks)
		}
	}
	return fs
}

// fillerRun is a filler that spans the words first to last, inclusive. Both
// words have tokens.
type fillerRun struct {
	last int
	key  string
}

// matchFillers finds the fillers in words. A filler is a run of adjacent whole
// words whose joined tokens equal the tokens of the filler. The longest match
// wins. A word that has no token (punctuation only) can sit inside a run but
// not at its start or end. A blocked word is in no run. The result is indexed
// by the first word of a run.
func matchFillers(words []provider.Word, fs fillerSet, blocked []bool) map[int]fillerRun {
	toks := make([][]string, len(words))
	for i, w := range words {
		toks[i] = Tokenize(w.Text)
	}
	runs := map[int]fillerRun{}
	for i := 0; i < len(words); i++ {
		if len(toks[i]) == 0 || (blocked != nil && blocked[i]) {
			continue
		}
		var acc strings.Builder
		n := 0
		best := fillerRun{last: -1}
		for j := i; j < len(words); j++ {
			if len(toks[j]) == 0 {
				continue
			}
			if blocked != nil && blocked[j] {
				break
			}
			n += len(toks[j])
			if n > fs.maxTokens {
				break
			}
			acc.WriteString(strings.Join(toks[j], ""))
			if fs.set[acc.String()] {
				best = fillerRun{last: j, key: acc.String()}
			}
		}
		if best.last >= 0 {
			runs[i] = best
			i = best.last
		}
	}
	return runs
}

// Fillers is the mode for a recording with no script. It returns the filler
// segments only. It makes no false start and no retake, and it reports no
// missing line. A filler in suggestedFillers is a suggestion with a lower
// confidence. Any other filler is an applied cut.
func Fillers(words []provider.Word, opts Options) []edl.Segment {
	list := opts.Fillers
	if list == nil {
		list = defaultFillers
	}
	runs := matchFillers(words, newFillerSet(list), nil)
	var out []edl.Segment
	for i := range words {
		r, ok := runs[i]
		if !ok {
			continue
		}
		s := edl.Segment{
			Start: words[i].Start, End: words[r.last].End,
			Action: edl.ActionCut, Reason: edl.ReasonFiller, Confidence: ConfFiller,
		}
		if suggestedFillers[r.key] {
			s.Confidence, s.Suggestion = ConfFillerSuggestion, true
		}
		if s.End > s.Start {
			out = append(out, s)
		}
	}
	return out
}
