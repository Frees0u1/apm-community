package align

import (
	"testing"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/provider"
)

func units(text string, start float64) []provider.Word {
	var out []provider.Word
	for _, r := range text {
		out = append(out, provider.Word{Text: string(r), Start: start, End: start + 0.1})
		start += 0.1
	}
	return out
}

func TestFillersChinese(t *testing.T) {
	var words []provider.Word
	words = append(words, units("嗯", 0)...)
	words = append(words, units("那个", 1)...)
	words = append(words, units("就是", 2)...)
	words = append(words, units("啊", 3)...)
	words = append(words, units("额", 4)...)
	words = append(words, units("那个人", 5)...) // 那个 and a unit after it
	got := Fillers(words, Options{})
	checkSegments(t, got, []want{
		{0, 0.1, edl.ReasonFiller, false},
		{1, 1.2, edl.ReasonFiller, true},
		{2, 2.2, edl.ReasonFiller, true},
		{3, 3.1, edl.ReasonFiller, true},
		{4, 4.1, edl.ReasonFiller, false},
		{5, 5.2, edl.ReasonFiller, true}, // a real word, but only a suggestion
	})
	for _, s := range got {
		if s.Suggestion && s.Confidence >= ConfFiller {
			t.Errorf("suggestion confidence %v is not below %v", s.Confidence, ConfFiller)
		}
	}
}

func TestFillersWholeWordsOnly(t *testing.T) {
	words := []provider.Word{
		{Text: "那个人", Start: 0, End: 0.3}, // one word: not a filler
		{Text: "那", Start: 1, End: 1.1}, {Text: "天", Start: 1.1, End: 1.2},
	}
	if got := Fillers(words, Options{}); len(got) != 0 {
		t.Fatalf("segments = %+v", got)
	}
}

func TestFillersEnglishAndNoFalseStart(t *testing.T) {
	_, words := load(t, "en")
	got := Fillers(words, Options{})
	checkSegments(t, got, []want{{0.0, 0.3, edl.ReasonFiller, false}})
}

func TestFillersPunctuationInsideRun(t *testing.T) {
	words := []provider.Word{
		{Text: "那", Start: 0, End: 0.1}, {Text: "，", Start: 0.1, End: 0.1}, {Text: "个", Start: 0.1, End: 0.2},
	}
	checkSegments(t, Fillers(words, Options{}), []want{{0, 0.2, edl.ReasonFiller, true}})
}

func TestAlignFillerSplitOverUnits(t *testing.T) {
	var words []provider.Word
	words = append(words, units("大家好", 0)...)
	words = append(words, units("那个", 0.5)...)
	words = append(words, units("我们开始", 1)...)
	res := Align("大家好\n我们开始", words, Options{})
	checkSegments(t, res.Segments, []want{{0.5, 0.7, edl.ReasonFiller, false}})
	if len(res.Missing) != 0 {
		t.Fatalf("missing = %+v", res.Missing)
	}
}

func TestAlignReadingClaimsFiller(t *testing.T) {
	// The script says 就是: the reading uses the words, so they are no filler.
	var words []provider.Word
	words = append(words, units("就是这样", 0)...)
	res := Align("就是这样", words, Options{})
	if len(res.Segments) != 0 {
		t.Fatalf("segments = %+v", res.Segments)
	}
}
