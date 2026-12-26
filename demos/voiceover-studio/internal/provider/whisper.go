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
func (w *whisperCPP) whisperArgs(wav, outPrefix string) []string {
	args := []string{
		"-m", w.model, "-f", wav, "-l", w.language,
		"-oj", "-of", outPrefix, "-ml", "1", "-np",
	}
	if w.prompt != "" {
		args = append(args, "--prompt", w.prompt)
	}
	return args
}

// Transcribe converts audioPath to a temporary 16 kHz WAV, runs whisper.cpp on
// it and parses the word timestamps. Both programs run without a shell and
// without stdin. The temporary folder is removed on every path. The error text
// holds the tail of stderr: the caller logs it and must not show it to a client.
func (w *whisperCPP) Transcribe(ctx context.Context, audioPath string) ([]Word, error) {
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
	if err := run(ctx, 0, w.binary, w.whisperArgs(wav, prefix)); err != nil {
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
	Transcription []struct {
		Offsets struct {
			From int64 `json:"from"` // milliseconds
			To   int64 `json:"to"`
		} `json:"offsets"`
		Text json.RawMessage `json:"text"`
	} `json:"transcription"`
}

// pendingUnit is the unit that the parser builds from one or more segments.
type pendingUnit struct {
	text       []byte
	start, end int64
}

// parseWhisperJSON turns the JSON file of whisper.cpp (option -oj -ml 1) into
// timed units. It skips empty segments and markers such as "[_BEG_]",
// "[BLANK_AUDIO]" and "(music)". It returns an error for malformed JSON, for a
// file with no "transcription" key and for a segment that ends before it starts.
//
// The segments are tokens, not words. The parser joins them like this:
//   - Segments join until their bytes are valid UTF-8 (a split character).
//   - A token with a leading space starts a new unit.
//   - A CJK token starts a new unit, and so is each completed CJK token.
//   - Any other token with no leading space (a word piece or punctuation)
//     continues the current unit.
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
	words := make([]Word, 0, len(out.Transcription))
	var cur pendingUnit
	flush := func() {
		// ToValidUTF8 drops an incomplete tail: no unit holds U+FFFD.
		text := strings.TrimSpace(strings.ToValidUTF8(string(cur.text), ""))
		if text != "" {
			words = append(words, Word{
				Text:  text,
				Start: float64(cur.start) / 1000,
				End:   float64(cur.end) / 1000,
			})
		}
		cur = pendingUnit{}
	}
	for i, seg := range out.Transcription {
		text, err := unquoteJSONString(seg.Text)
		if err != nil {
			return nil, fmt.Errorf("whisper json: segment %d: %w", i, err)
		}
		// The rest of a split character: join it to the pending bytes.
		if len(cur.text) > 0 && !utf8.Valid(cur.text) {
			if len(text) > 0 && isContinuationByte(text[0]) {
				if seg.Offsets.From < 0 || seg.Offsets.To < seg.Offsets.From {
					return nil, fmt.Errorf("whisper json: segment %d has a bad time span", i)
				}
				cur.text = append(cur.text, text...)
				cur.end = seg.Offsets.To
				continue
			}
			flush() // the pending bytes never completed: drop them
		}
		trimmed := bytes.TrimSpace(text)
		if len(trimmed) == 0 {
			flush() // a space-only token is a word boundary
			continue
		}
		if utf8.Valid(trimmed) && isMarker(string(trimmed)) {
			flush()
			continue
		}
		if seg.Offsets.From < 0 || seg.Offsets.To < seg.Offsets.From {
			return nil, fmt.Errorf("whisper json: segment %d has a bad time span", i)
		}
		leadingSpace := bytes.IndexAny(text[:1], " \t\r\n") == 0
		if leadingSpace || len(cur.text) == 0 || startsCJK(trimmed) {
			flush()
			cur = pendingUnit{text: append([]byte(nil), trimmed...), start: seg.Offsets.From, end: seg.Offsets.To}
			continue
		}
		cur.text = append(cur.text, trimmed...)
		cur.end = seg.Offsets.To
	}
	flush()
	return words, nil
}

// isContinuationByte reports whether c is a UTF-8 continuation byte.
func isContinuationByte(c byte) bool { return c&0xC0 == 0x80 }

// startsCJK reports whether t starts with a CJK character. A leading byte that
// opens a three-byte character, but has no continuation bytes yet, counts as CJK:
// it is the first part of a split character.
func startsCJK(t []byte) bool {
	r, size := utf8.DecodeRune(t)
	if r == utf8.RuneError && size <= 1 {
		return t[0] >= 0xE0
	}
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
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
