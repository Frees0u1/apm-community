package align

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"voiceover-studio/internal/provider"
)

// cjkSide reports whether r belongs to running CJK text: a CJK character, or
// punctuation outside ASCII such as "，" or "。" that whisper attaches to a unit.
func cjkSide(r rune) bool {
	return isCJK(r) || (r > unicode.MaxASCII && unicode.IsPunct(r))
}

// JoinText joins recognized units into one text. Two adjacent units that meet at
// CJK text get no separator. All other units get one space between them.
// The whisper provider trims its units, so the separator must come from here.
func JoinText(words []provider.Word) string {
	var b strings.Builder
	var prev string
	for _, w := range words {
		if w.Text == "" {
			continue
		}
		if prev != "" {
			last, _ := utf8.DecodeLastRuneInString(prev)
			first, _ := utf8.DecodeRuneInString(w.Text)
			if !(cjkSide(last) && cjkSide(first)) {
				b.WriteByte(' ')
			}
		}
		b.WriteString(w.Text)
		prev = w.Text
	}
	return b.String()
}
