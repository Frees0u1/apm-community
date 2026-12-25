package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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
// one word (-ml 1 with -sow), and the result goes to <outPrefix>.json.
func (w *whisperCPP) whisperArgs(wav, outPrefix string) []string {
	args := []string{
		"-m", w.model, "-f", wav, "-l", w.language,
		"-oj", "-of", outPrefix, "-ml", "1", "-sow", "-np",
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
type whisperOutput struct {
	Transcription []struct {
		Offsets struct {
			From int64 `json:"from"` // milliseconds
			To   int64 `json:"to"`
		} `json:"offsets"`
		Text string `json:"text"`
	} `json:"transcription"`
}

// parseWhisperJSON turns the JSON file of whisper.cpp (option -oj, one word per
// segment) into words. It skips empty segments and markers such as "[_BEG_]",
// "[BLANK_AUDIO]" and "(music)". It returns an error for malformed JSON, for a
// file with no "transcription" key and for a segment that ends before it starts.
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
	for i, seg := range out.Transcription {
		text := strings.TrimSpace(seg.Text)
		if text == "" || isMarker(text) {
			continue
		}
		if seg.Offsets.From < 0 || seg.Offsets.To < seg.Offsets.From {
			return nil, fmt.Errorf("whisper json: segment %d has a bad time span", i)
		}
		words = append(words, Word{
			Text:  text,
			Start: float64(seg.Offsets.From) / 1000,
			End:   float64(seg.Offsets.To) / 1000,
		})
	}
	return words, nil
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
