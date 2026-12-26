package align

import (
	"testing"

	"voiceover-studio/internal/provider"
)

func joinWords(texts ...string) []provider.Word {
	out := make([]provider.Word, len(texts))
	for i, t := range texts {
		out[i] = provider.Word{Text: t, Start: float64(i), End: float64(i) + 1}
	}
	return out
}

// AC-4: adjacent CJK units get no separator, other units get one space.
func TestJoinText(t *testing.T) {
	tests := []struct {
		name string
		in   []provider.Word
		want string
	}{
		{"empty", nil, ""},
		{"zh", joinWords("欢", "迎", "来到", "演", "示"), "欢迎来到演示"},
		// Units as the whisper provider returns them for testdata/whisper_zh.json
		// in internal/provider: punctuation stays attached to its unit.
		{"zh whisper units", joinWords("嗯，", "欢", "迎", "来到", "演", "示。"), "嗯，欢迎来到演示。"},
		// Units as the provider returns them for testdata/whisper_en.json.
		{"en whisper units", joinWords("Um", "welcome", "to", "the", "demo."), "Um welcome to the demo."},
		{"mixed", joinWords("我", "用", "Go", "写", "了", "demo.", "很", "好"), "我用 Go 写了 demo. 很好"},
		{"skips empty units", joinWords("a", "", "b"), "a b"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := JoinText(tc.in); got != tc.want {
				t.Errorf("JoinText = %q, want %q", got, tc.want)
			}
		})
	}
}
