package align

import (
	"math"
	"os"
	"reflect"
	"testing"

	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/provider"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func load(t *testing.T, name string) (string, []provider.Word) {
	t.Helper()
	script, err := os.ReadFile("testdata/" + name + "_script.txt")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open("testdata/" + name + "_words.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	words, err := provider.LoadWords(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(script), words
}

type want struct {
	start, end float64
	reason     string
	suggestion bool
}

func checkSegments(t *testing.T, got []edl.Segment, wants []want) {
	t.Helper()
	if len(got) != len(wants) {
		t.Fatalf("segments = %+v, want %d", got, len(wants))
	}
	for i, w := range wants {
		g := got[i]
		if !near(g.Start, w.start) || !near(g.End, w.end) || g.Reason != w.reason || g.Suggestion != w.suggestion || g.Action != edl.ActionCut {
			t.Fatalf("segment %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestAlignEnglish(t *testing.T) {
	script, words := load(t, "en")
	res := Align(script, words, Options{})
	checkSegments(t, res.Segments, []want{
		{0.0, 0.3, edl.ReasonFiller, false},
		{2.0, 3.3, edl.ReasonRetake, false}, // the earlier reading only
		{3.6, 3.9, edl.ReasonFalseStart, true},
	})
	var filler, falseStart edl.Segment
	for _, s := range res.Segments {
		switch s.Reason {
		case edl.ReasonFiller:
			filler = s
		case edl.ReasonFalseStart:
			falseStart = s
		}
	}
	if !(falseStart.Confidence < filler.Confidence) {
		t.Fatalf("false-start confidence %v is not below filler confidence %v", falseStart.Confidence, filler.Confidence)
	}
	wantMissing := []edl.MissingLine{{Index: 3, Text: "Goodbye and see you soon."}}
	if !reflect.DeepEqual(res.Missing, wantMissing) {
		t.Fatalf("missing = %+v, want %+v", res.Missing, wantMissing)
	}
}

func TestAlignChinese(t *testing.T) {
	script, words := load(t, "zh")
	res := Align(script, words, Options{})
	checkSegments(t, res.Segments, []want{
		{0.0, 0.3, edl.ReasonFiller, false},
		{1.6, 1.8, edl.ReasonFiller, false}, // inside a sentence
		{2.5, 2.9, edl.ReasonFalseStart, true},
	})
	wantMissing := []edl.MissingLine{{Index: 2, Text: "谢谢大家。"}}
	if !reflect.DeepEqual(res.Missing, wantMissing) {
		t.Fatalf("missing = %+v, want %+v", res.Missing, wantMissing)
	}
}

func TestAlignResultMerges(t *testing.T) {
	script, words := load(t, "en")
	res := Align(script, words, Options{})
	base := edl.EDL{Version: edl.Version, Source: 7, Segments: []edl.Segment{
		{Start: 3.3, End: 4.0, Action: edl.ActionShorten, Keep: 0.3, Reason: edl.ReasonPause, Confidence: 0.8},
	}}
	got := edl.Merge(base, res.Segments)
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestAlignEdgeCases(t *testing.T) {
	w := func(text string, start float64) provider.Word {
		return provider.Word{Text: text, Start: start, End: start + 0.2}
	}
	t.Run("no words", func(t *testing.T) {
		res := Align("One line.\n\nTwo lines.", nil, Options{})
		if len(res.Segments) != 0 {
			t.Fatalf("segments = %+v", res.Segments)
		}
		want := []edl.MissingLine{{Index: 0, Text: "One line."}, {Index: 2, Text: "Two lines."}}
		if !reflect.DeepEqual(res.Missing, want) {
			t.Fatalf("missing = %+v", res.Missing)
		}
	})
	t.Run("no script", func(t *testing.T) {
		res := Align("", []provider.Word{w("hello", 0), w("um", 1)}, Options{})
		if len(res.Missing) != 0 || len(res.Segments) != 2 {
			t.Fatalf("result = %+v", res)
		}
		if res.Segments[0].Reason != edl.ReasonFalseStart || res.Segments[1].Reason != edl.ReasonFiller {
			t.Fatalf("segments = %+v", res.Segments)
		}
	})
	t.Run("one word line", func(t *testing.T) {
		res := Align("Hello\nWorld", []provider.Word{w("hello", 0), w("world", 1)}, Options{})
		if len(res.Segments) != 0 || len(res.Missing) != 0 {
			t.Fatalf("result = %+v", res)
		}
	})
	t.Run("similar lines are not mixed up", func(t *testing.T) {
		script := "Open the red door.\nOpen the blue door."
		words := []provider.Word{w("open", 0), w("the", 0.2), w("blue", 0.4), w("door", 0.6), w("open", 1), w("the", 1.2), w("red", 1.4), w("door", 1.6)}
		res := Align(script, words, Options{})
		if len(res.Segments) != 0 || len(res.Missing) != 0 {
			t.Fatalf("result = %+v", res)
		}
	})
	t.Run("partial start is a false start", func(t *testing.T) {
		script := "The quick brown fox jumps over the lazy dog."
		words := []provider.Word{
			w("the", 0), w("quick", 0.2),
			w("the", 1), w("quick", 1.2), w("brown", 1.4), w("fox", 1.6), w("jumps", 1.8), w("over", 2.0), w("the", 2.2), w("lazy", 2.4), w("dog", 2.6),
		}
		res := Align(script, words, Options{})
		checkSegments(t, res.Segments, []want{{0, 0.4, edl.ReasonFalseStart, true}})
		if len(res.Missing) != 0 {
			t.Fatalf("missing = %+v", res.Missing)
		}
	})
	t.Run("three readings give two retakes", func(t *testing.T) {
		words := []provider.Word{w("hi", 0), w("there", 0.2), w("hi", 1), w("there", 1.2), w("hi", 2), w("there", 2.2)}
		res := Align("Hi there", words, Options{})
		checkSegments(t, res.Segments, []want{{0, 0.4, edl.ReasonRetake, false}, {1, 1.4, edl.ReasonRetake, false}})
	})
	t.Run("filler inside a retake is not cut twice", func(t *testing.T) {
		words := []provider.Word{w("hi", 0), w("uh", 0.2), w("there", 0.4), w("hi", 1), w("there", 1.2)}
		res := Align("Hi there", words, Options{})
		checkSegments(t, res.Segments, []want{{0, 0.6, edl.ReasonRetake, false}})
	})
	t.Run("a recognition error inside a reading is kept", func(t *testing.T) {
		words := []provider.Word{w("the", 0), w("quick", 0.2), w("brawn", 0.4), w("fox", 0.6)}
		res := Align("The quick brown fox", words, Options{})
		if len(res.Segments) != 0 || len(res.Missing) != 0 {
			t.Fatalf("result = %+v", res)
		}
	})
	t.Run("a one-word line does not take a word of a longer line", func(t *testing.T) {
		script := "Say hello to the new studio\nHello."
		words := []provider.Word{
			w("say", 0), w("hello", 0.2), w("to", 0.4), w("the", 0.6), w("nu", 0.8), w("studio", 1.0),
			w("hello", 2),
		}
		res := Align(script, words, Options{})
		if len(res.Segments) != 0 || len(res.Missing) != 0 {
			t.Fatalf("result = %+v", res)
		}
	})
	t.Run("one ASR word is not split between two readings", func(t *testing.T) {
		script := "我爱你\n了大家好"
		words := []provider.Word{
			{Text: "我爱", Start: 0, End: 0.4},
			{Text: "你了", Start: 0.4, End: 0.8},
			{Text: "大家好", Start: 0.8, End: 1.4},
			{Text: "我爱你", Start: 2.0, End: 2.8},
		}
		res := Align(script, words, Options{})
		// The word "你了" belongs to the kept line, so the retake stops before it.
		checkSegments(t, res.Segments, []want{{0, 0.4, edl.ReasonRetake, false}})
		if len(res.Missing) != 0 {
			t.Fatalf("missing = %+v", res.Missing)
		}
	})
	t.Run("options", func(t *testing.T) {
		words := []provider.Word{w("the", 0), w("quick", 0.2), w("brown", 0.4)}
		if res := Align("The quick brown fox jumps", words, Options{}); len(res.Missing) != 0 {
			t.Fatalf("default ratio 0.6 accepts 3 of 5: %+v", res)
		}
		if res := Align("The quick brown fox jumps", words, Options{MinRatio: 0.7}); len(res.Missing) != 1 {
			t.Fatalf("MinRatio 0.7 rejects 3 of 5: %+v", res)
		}
		if res := Align("Hello", []provider.Word{w("hello", 0)}, Options{MinTokens: 2}); len(res.Missing) != 1 {
			t.Fatalf("MinTokens 2 rejects a one-token reading: %+v", res)
		}
		res := Align("Hello", []provider.Word{w("um", 0), w("hello", 1)}, Options{Fillers: []string{"hello"}})
		if len(res.Segments) != 1 || res.Segments[0].Reason != edl.ReasonFalseStart {
			t.Fatalf("custom fillers: %+v", res)
		}
	})
}

func TestTokenize(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"Hello, World!", []string{"hello", "world"}},
		{"  Don't   stop--now. ", []string{"dont", "stop", "now"}},
		{"大家好，欢迎收看。", []string{"大", "家", "好", "欢", "迎", "收", "看"}},
		{"Use 3 GPUs 在 Go 里", []string{"use", "3", "gpus", "在", "go", "里"}},
		{"こんにちは", []string{"こ", "ん", "に", "ち", "は"}},
		{"...", nil},
		{"", nil},
	}
	for _, tc := range tests {
		got := Tokenize(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Tokenize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
