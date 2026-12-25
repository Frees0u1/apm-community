package align

import (
	"strings"
	"unicode"

	"voiceover-studio/internal/provider"
)

// Tokenize splits text into tokens. It lowercases the text and removes
// punctuation and symbols. A CJK character (Han, Hiragana, Katakana or Hangul)
// is one token. Other text splits at spaces and punctuation. An apostrophe
// does not split a word: "don't" gives "dont".
func Tokenize(text string) []string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range strings.ToLower(text) {
		switch {
		case isCJK(r):
			flush()
			tokens = append(tokens, string(r))
		case unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r):
			cur.WriteRune(r)
		case r == '\'' || r == '’':
			// Removed without a split.
		default:
			flush()
		}
	}
	flush()
	return tokens
}

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// token is one token of the ASR stream and the index of the word it came from.
type token struct {
	text string
	word int
}

// wordTokens tokenizes each ASR word. One word can give more than one token,
// and a word of only punctuation gives none.
func wordTokens(words []provider.Word) []token {
	var out []token
	for i, w := range words {
		for _, t := range Tokenize(w.Text) {
			out = append(out, token{t, i})
		}
	}
	return out
}
