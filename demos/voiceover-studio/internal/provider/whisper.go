package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Defaults of the whisper_cpp provider.
const (
	defaultWhisperBinary = "whisper-cli"
	defaultFFmpeg        = "ffmpeg"
	// whisperRate is the sample rate that whisper.cpp needs.
	whisperRate = 16000
	// ffmpegTimeout limits the conversion to WAV. whisper.cpp runs under the
	// context of the caller: the job timeout is its only time limit.
	ffmpegTimeout = 2 * time.Minute
)

// whisperCPP runs the whisper.cpp command line tool.
type whisperCPP struct {
	binary   string
	model    string
	language string
	prompt   string
	ffmpeg   string
}

func newWhisperCPP(opts ASROptions) (ASR, error) {
	if opts.Model == "" {
		return nil, fmt.Errorf("asr provider %q needs a model", NameWhisperCPP)
	}
	w := &whisperCPP{
		binary:   opts.Binary,
		model:    opts.Model,
		language: opts.Language,
		prompt:   opts.Prompt,
		ffmpeg:   opts.FFmpeg,
	}
	if w.binary == "" {
		w.binary = defaultWhisperBinary
	}
	if w.ffmpeg == "" {
		w.ffmpeg = defaultFFmpeg
	}
	if w.language == "" {
		w.language = "auto"
	}
	return w, nil
}

// ffmpegArgs returns the arguments that convert in to a 16 kHz mono WAV at out.
// The input is the master file that the server made, but the arguments are as
// strict as the ones of the first conversion: no stdin, only the file protocol.
func ffmpegArgs(in, out string) []string {
	return []string{
		"-nostdin", "-y", "-protocol_whitelist", "file", "-i", "file:" + in,
		"-vn", "-ac", "1", "-ar", fmt.Sprint(whisperRate), "-c:a", "pcm_s16le", "-f", "wav", "file:" + out,
	}
}

// whisperArgs returns the arguments of the whisper.cpp command. One segment is
// one token (-ml 1, with no -sow: -sow splits only on spaces, so Chinese speech
// would come back as one segment). parseWhisperJSON joins the tokens into units.
// The result goes to <outPrefix>.json.
//
// The prompt is asr.prompt first, then the hints (see buildPrompt).
func (w *whisperCPP) whisperArgs(wav, outPrefix string, hints []string) []string {
	args := []string{
		"-m", w.model, "-f", wav, "-l", w.language,
		"-oj", "-of", outPrefix, "-ml", "1", "-np",
	}
	if p := buildPrompt(w.prompt, hints); p != "" {
		args = append(args, "--prompt", p)
	}
	return args
}

// maxPromptBytes is the length limit, in UTF-8 bytes, of the whole whisper.cpp
// prompt when hints are added. whisper.cpp keeps only the last n_text_ctx/2
// tokens of the prompt: 224 tokens for the standard models. A longer prompt
// loses its start, and its start is asr.prompt. The tokenizer works on bytes,
// and each token covers at least one byte. So a prompt of at most 224 bytes has
// at most 224 tokens, for any text: an uncommon CJK character (3 bytes) can take
// 3 tokens, and a character of 4 bytes (emoji, CJK Extension B) can take 4. A
// count of runes gives no such bound.
// The limit does not cut asr.prompt: when asr.prompt alone is longer, no hint is
// added.
const maxPromptBytes = 224

// promptSeparator separates asr.prompt and the hints in the prompt.
const promptSeparator = "，"

// buildPrompt returns asr.prompt, then the hints. It removes empty and
// repeated hints. It stops before the first hint that would take the prompt over
// maxPromptBytes, so asr.prompt is always whole and first.
func buildPrompt(base string, hints []string) string {
	out := base
	n := len(out)
	seen := map[string]bool{}
	for _, h := range hints {
		h = strings.TrimSpace(h)
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		add := len(h)
		if out != "" {
			add += len(promptSeparator)
		}
		if n+add > maxPromptBytes {
			break
		}
		if out != "" {
			out += promptSeparator
		}
		out += h
		n += add
	}
	return out
}

// Transcribe converts audioPath to a temporary 16 kHz WAV, runs whisper.cpp on
// it and parses the word timestamps. Both programs run without a shell and
// without stdin. The temporary folder is removed on every path. The error text
// holds the tail of stderr: the caller logs it and must not show it to a client.
func (w *whisperCPP) Transcribe(ctx context.Context, audioPath string, opts TranscribeOptions) ([]Word, error) {
	dir, err := os.MkdirTemp("", "voiceover-asr-")
	if err != nil {
		return nil, fmt.Errorf("asr temp dir: %w", err)
	}
	defer os.RemoveAll(dir)

	wav := filepath.Join(dir, "input.wav")
	if err := run(ctx, ffmpegTimeout, w.ffmpeg, ffmpegArgs(audioPath, wav)); err != nil {
		return nil, fmt.Errorf("asr convert: %w", err)
	}
	prefix := filepath.Join(dir, "out")
	if err := run(ctx, 0, w.binary, w.whisperArgs(wav, prefix, opts.Hints)); err != nil {
		return nil, fmt.Errorf("asr whisper.cpp: %w", err)
	}
	b, err := os.ReadFile(prefix + ".json")
	if err != nil {
		return nil, fmt.Errorf("asr output: %w", err)
	}
	return parseWhisperJSON(b)
}

// run starts name with args under ctx. A positive limit adds a timeout. The
// command gets no stdin and no shell.
func run(ctx context.Context, limit time.Duration, name string, args []string) error {
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = nil
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		s := stderr.String()
		if len(s) > 400 {
			s = s[len(s)-400:]
		}
		return fmt.Errorf("%s: %w: %s", filepath.Base(name), err, strings.TrimSpace(s))
	}
	return nil
}

// whisperOutput is the part of the whisper.cpp JSON file that the parser reads.
// Text stays raw: whisper.cpp can split one UTF-8 character over two segments,
// and encoding/json would replace the invalid bytes with U+FFFD while decoding.
type whisperOutput struct {
	Transcription []whisperSegment `json:"transcription"`
}

type whisperSegment struct {
	Offsets struct {
		From int64 `json:"from"` // milliseconds
		To   int64 `json:"to"`
	} `json:"offsets"`
	Text json.RawMessage `json:"text"`
}

// token is one whisper.cpp token: one segment, or the segments that together
// hold one UTF-8 character. text is raw bytes with the leading space, if any.
type token struct {
	text       []byte
	start, end int64
}

// maxMarkerTokens is the longest run of tokens that can form one marker.
const maxMarkerTokens = 10

// parseWhisperJSON turns the JSON file of whisper.cpp (option -oj -ml 1) into
// timed units. It skips empty segments and markers such as "[_BEG_]",
// "[BLANK_AUDIO]" and "(music)", also when whisper splits a marker over tokens.
// It returns an error for malformed JSON, for a file with no "transcription"
// key and for a segment that ends before it starts.
//
// The segments are tokens, not words. The parser works in two steps:
//  1. Segments join into one token until their bytes are valid UTF-8 (a split
//     character). The parser decides how a token joins only after it is whole.
//  2. Tokens join into units. A token with a leading space starts a new unit.
//     A CJK token starts a new unit. A letter or digit after a CJK character
//     starts a new unit. Any other token with no leading space (a word piece or
//     punctuation) continues the current unit.
//
// A unit spans from the start of its first segment to the end of its last one.
// Bytes that never form valid UTF-8 are dropped.
func parseWhisperJSON(b []byte) ([]Word, error) {
	var out whisperOutput
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("whisper json: %w", err)
	}
	if _, ok := raw["transcription"]; !ok {
		return nil, fmt.Errorf("whisper json: no transcription")
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("whisper json: %w", err)
	}
	tokens, err := joinSplitBytes(out.Transcription)
	if err != nil {
		return nil, err
	}
	return joinTokens(tokens), nil
}

// joinSplitBytes is step 1: it decodes each text value and joins the segments
// whose bytes form one UTF-8 character. A segment that starts with a
// continuation byte joins the token before it when that token is incomplete.
func joinSplitBytes(segs []whisperSegment) ([]token, error) {
	var tokens []token
	var cur token
	have := false
	for i, seg := range segs {
		text, err := unquoteJSONString(seg.Text)
		if err != nil {
			return nil, fmt.Errorf("whisper json: segment %d: %w", i, err)
		}
		if len(bytes.TrimSpace(text)) > 0 && (seg.Offsets.From < 0 || seg.Offsets.To < seg.Offsets.From) {
			return nil, fmt.Errorf("whisper json: segment %d has a bad time span", i)
		}
		if have && !utf8.Valid(cur.text) && len(text) > 0 && isContinuationByte(text[0]) {
			cur.text = append(cur.text, text...)
			cur.end = seg.Offsets.To
			continue
		}
		if have {
			tokens = append(tokens, cur)
		}
		cur = token{text: text, start: seg.Offsets.From, end: seg.Offsets.To}
		have = true
	}
	if have {
		tokens = append(tokens, cur)
	}
	return tokens, nil
}

// tokenText returns the text of t with no space at the ends. It drops bytes that
// are not valid UTF-8 (an incomplete character), so no unit holds U+FFFD.
func tokenText(t token) string {
	return strings.TrimSpace(strings.ToValidUTF8(string(t.text), ""))
}

// joinTokens is step 2: it joins tokens into timed units.
func joinTokens(tokens []token) []Word {
	words := make([]Word, 0, len(tokens))
	var cur []byte
	var start, end int64
	flush := func() {
		if len(cur) > 0 {
			words = append(words, Word{
				Text:  string(cur),
				Start: float64(start) / 1000,
				End:   float64(end) / 1000,
			})
		}
		cur = nil
	}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		text := tokenText(t)
		if text == "" {
			flush() // a space-only token is a word boundary
			continue
		}
		if n := markerTokens(tokens, i); n > 0 {
			flush()
			i += n - 1
			continue
		}
		r, _ := utf8.DecodeRuneInString(text)
		newUnit := len(cur) == 0 || isSpaceByte(t.text[0]) || isCJK(r) ||
			(endsWithCJK(cur) && (unicode.IsLetter(r) || unicode.IsDigit(r)))
		if newUnit {
			flush()
			cur = []byte(text)
			start = t.start
		} else {
			cur = append(cur, text...)
		}
		end = t.end
	}
	flush()
	return words
}

// SplitText splits a text into units with the unit rules of joinTokens, so text
// that a person types gets the same units that whisper would give for it:
// white space separates units, each CJK character is its own unit, a letter or
// a digit after a CJK character starts a new unit, and any other character,
// such as punctuation, joins the current unit. The result has no empty unit.
func SplitText(text string) []string {
	var units []string
	var cur []byte
	flush := func() {
		if len(cur) > 0 {
			units = append(units, string(cur))
		}
		cur = nil
	}
	for _, r := range text {
		if unicode.IsSpace(r) {
			flush()
			continue
		}
		if len(cur) == 0 || isCJK(r) || (endsWithCJK(cur) && (unicode.IsLetter(r) || unicode.IsDigit(r))) {
			flush()
		}
		cur = utf8.AppendRune(cur, r)
	}
	flush()
	return units
}

// markerTokens returns the number of tokens from tokens[i] that form one marker
// such as "[BLANK_AUDIO]" or "(music)", or 0 when they form none. Without -sow,
// whisper can write a marker as several tokens.
func markerTokens(tokens []token, i int) int {
	first := tokenText(tokens[i])
	if first[0] != '[' && first[0] != '(' {
		return 0
	}
	joined := ""
	for j := i; j < len(tokens) && j < i+maxMarkerTokens; j++ {
		if s := tokenText(tokens[j]); s != "" {
			if j > i && isSpaceByte(tokens[j].text[0]) {
				joined += " "
			}
			joined += s
			if isMarker(joined) {
				return j - i + 1
			}
		}
	}
	return 0
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

// isContinuationByte reports whether c is a UTF-8 continuation byte.
func isContinuationByte(c byte) bool { return c&0xC0 == 0x80 }

// isCJK reports whether r is a Chinese, Japanese or Korean character.
func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// endsWithCJK reports whether b ends with a CJK character.
func endsWithCJK(b []byte) bool {
	r, _ := utf8.DecodeLastRune(b)
	return isCJK(r)
}

// unquoteJSONString decodes a JSON string literal to bytes. Unlike
// encoding/json, it copies bytes that are not valid UTF-8 unchanged. A lone
// surrogate escape is dropped. A null value gives no bytes.
func unquoteJSONString(raw json.RawMessage) ([]byte, error) {
	if string(raw) == "null" || len(raw) == 0 {
		return nil, nil
	}
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return nil, fmt.Errorf("text is not a string")
	}
	in := raw[1 : len(raw)-1]
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); i++ {
		c := in[i]
		if c != '\\' {
			out = append(out, c)
			continue
		}
		i++
		if i >= len(in) {
			return nil, fmt.Errorf("bad escape at the end of the text")
		}
		switch in[i] {
		case '"', '\\', '/':
			out = append(out, in[i])
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'u':
			r, n, err := readUnicodeEscape(in[i+1:])
			if err != nil {
				return nil, err
			}
			i += n
			if utf16.IsSurrogate(r) {
				// A high surrogate needs a following \uXXXX low surrogate.
				if len(in) >= i+7 && in[i+1] == '\\' && in[i+2] == 'u' {
					if r2, _, err := readUnicodeEscape(in[i+3:]); err == nil {
						if d := utf16.DecodeRune(r, r2); d != unicode.ReplacementChar {
							out = utf8.AppendRune(out, d)
							i += 6
						}
					}
				}
				continue // a lone surrogate is dropped
			}
			out = utf8.AppendRune(out, r)
		default:
			return nil, fmt.Errorf("bad escape \\%c", in[i])
		}
	}
	return out, nil
}

// readUnicodeEscape reads the four hex digits of \uXXXX from the start of b.
func readUnicodeEscape(b []byte) (rune, int, error) {
	if len(b) < 4 {
		return 0, 0, fmt.Errorf("short \\u escape")
	}
	n, err := strconv.ParseUint(string(b[:4]), 16, 32)
	if err != nil {
		return 0, 0, fmt.Errorf("bad \\u escape")
	}
	return rune(n), 4, nil
}

// isMarker reports whether text is a whisper.cpp marker, such as "[_BEG_]" or
// "(music)", and not a spoken word.
func isMarker(text string) bool {
	if len(text) < 2 {
		return false
	}
	first, last := text[0], text[len(text)-1]
	return (first == '[' && last == ']') || (first == '(' && last == ')')
}
