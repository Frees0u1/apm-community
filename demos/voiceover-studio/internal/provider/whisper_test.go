package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

// AC-1: stored whisper.cpp output becomes timed words.
func TestParseWhisperJSON(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "whisper_en.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseWhisperJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	want := []Word{
		{"Um", 0.42, 0.9},
		{"welcome", 0.9, 1.35},
		{"to", 1.35, 1.6},
		{"the", 1.8, 2.3},
		{"demo.", 2.3, 2.9},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

// AC-2: a Chinese file, with characters split over two or three segments, gives
// one unit for each character or whisper word and no U+FFFD.
func TestParseWhisperJSONChinese(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "whisper_zh.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseWhisperJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	want := []Word{
		{"嗯，", 0.3, 0.8},
		{"欢", 0.8, 1.0}, // split over two segments
		{"迎", 1.0, 1.2},
		{"来到", 1.2, 1.6}, // one whisper word
		{"演", 1.6, 1.9},  // split over two segments
		{"示。", 1.9, 2.2}, // split over three segments, then punctuation
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	for _, w := range got {
		if strings.ContainsRune(w.Text, '\uFFFD') {
			t.Errorf("unit %q has U+FFFD", w.Text)
		}
	}
}

// AC-3: English tokens that split a word still give one unit for each word.
func TestParseWhisperJSONEnglishSplit(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "whisper_en_split.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseWhisperJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	want := []Word{
		{"Hello", 0.2, 0.6},
		{"world.", 0.6, 1.1},
		{"Um,", 1.1, 1.5},
		{"demo", 1.5, 1.9},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

// AC-4: JSON escapes in text, and an incomplete UTF-8 tail.
func TestParseWhisperJSONTextBytes(t *testing.T) {
	tests := []struct {
		name string
		text string // the JSON string body, as whisper.cpp writes it
		want []string
	}{
		{"escaped quote", `" say \"hi\""`, []string{`say "hi"`}},
		{"backslash", `" a\\b"`, []string{`a\b`}},
		{"slash and tab", `" a\/b\t"`, []string{"a/b"}},
		{"u escape", `" caf\u00e9"`, []string{"café"}},
		{"surrogate pair", `" \ud83d\ude00"`, []string{"😀"}},
		{"lone surrogate", `" a\ud83d"`, []string{"a"}},
		{"incomplete tail", "\"\xe6\xac\"", nil},
		{"tail after word", "\" ok\xe6\xac\"", []string{"ok"}},
		{"stray byte then word", "\"\xe6\"", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := `{"transcription":[{"offsets":{"from":0,"to":100},"text":` + tc.text + `}]}`
			got, err := parseWhisperJSON([]byte(in))
			if err != nil {
				t.Fatal(err)
			}
			var texts []string
			for _, w := range got {
				texts = append(texts, w.Text)
			}
			if !reflect.DeepEqual(texts, tc.want) {
				t.Errorf("got %q, want %q", texts, tc.want)
			}
		})
	}
	// A dropped partial character must not swallow the next word.
	in := "{\"transcription\":[{\"offsets\":{\"from\":0,\"to\":100},\"text\":\"\xe6\"},{\"offsets\":{\"from\":100,\"to\":200},\"text\":\" ok\"}]}"
	got, err := parseWhisperJSON([]byte(in))
	if err != nil || len(got) != 1 || got[0].Text != "ok" || got[0].Start != 0.1 {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := parseWhisperJSON([]byte(`{"transcription":[{"offsets":{"from":0,"to":1},"text":"a\q"}]}`)); err == nil {
		t.Error("want error for a bad escape")
	}
}

// segJSON builds a whisper.cpp JSON file. Each segment is 100 ms long and starts
// where the one before it ended. The texts may hold raw (invalid) UTF-8 bytes.
func segJSON(texts ...string) []byte {
	var sb strings.Builder
	sb.WriteString(`{"transcription":[`)
	for i, text := range texts {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"offsets":{"from":%d,"to":%d},"text":"%s"}`, i*100, (i+1)*100, text)
	}
	sb.WriteString(`]}`)
	return []byte(sb.String())
}

// Reviewer findings: markers split over tokens, Latin words and digits inside
// Chinese text, and split punctuation.
func TestParseWhisperJSONJoining(t *testing.T) {
	tests := []struct {
		name  string
		texts []string
		want  []Word
	}{
		{"split marker", []string{" [", "BL", "ANK", "_", "AUD", "IO", "]", " ok"}, []Word{{"ok", 0.7, 0.8}}},
		{"split paren marker", []string{" (", "music", ")", " ok"}, []Word{{"ok", 0.3, 0.4}}},
		{"marker with a space", []string{" (", "soft", " music", ")", " ok"}, []Word{{"ok", 0.4, 0.5}}},
		{"split CJK marker", []string{" [", "音", "乐", "]", "你"}, []Word{{"你", 0.4, 0.5}}},
		{"unclosed bracket is text", []string{" (", "see", " you"}, []Word{{"(see", 0, 0.2}, {"you", 0.2, 0.3}}},
		{"Latin word in Chinese", []string{"用", "Python", "写"}, []Word{{"用", 0, 0.1}, {"Python", 0.1, 0.2}, {"写", 0.2, 0.3}}},
		{"digits in Chinese", []string{"在", "2024", "年"}, []Word{{"在", 0, 0.1}, {"2024", 0.1, 0.2}, {"年", 0.2, 0.3}}},
		{"digit pieces stay joined", []string{" 20", "24"}, []Word{{"2024", 0, 0.2}}},
		// ’ is E2 80 99. The result must not depend on where whisper splits it.
		{"split apostrophe", []string{" don", "\xe2\x80", "\x99", "t"}, []Word{{"don’t", 0, 0.4}}},
		{"whole apostrophe", []string{" don", "’", "t"}, []Word{{"don’t", 0, 0.3}}},
		// 、 is E3 80 81.
		{"split CJK comma", []string{"好", "\xe3", "\x80\x81", "吧"}, []Word{{"好、", 0, 0.3}, {"吧", 0.3, 0.4}}},
		{"whole CJK comma", []string{"好", "、", "吧"}, []Word{{"好、", 0, 0.2}, {"吧", 0.2, 0.3}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseWhisperJSON(segJSON(tc.texts...))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v\nwant %v", got, tc.want)
			}
		})
	}
}

func TestParseWhisperJSONErrors(t *testing.T) {
	tests := map[string]string{
		"not json":         `{"transcription": [`,
		"empty":            ``,
		"no transcription": `{"result": {}}`,
		"wrong type":       `{"transcription": "x"}`,
		"end before start": `{"transcription":[{"offsets":{"from":900,"to":100},"text":" a"}]}`,
		"negative start":   `{"transcription":[{"offsets":{"from":-5,"to":100},"text":" a"}]}`,
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			if w, err := parseWhisperJSON([]byte(in)); err == nil {
				t.Fatalf("want error, got %v", w)
			}
		})
	}
	if w, err := parseWhisperJSON([]byte(`{"transcription": []}`)); err != nil || len(w) != 0 {
		t.Errorf("empty transcription gave %v, %v", w, err)
	}
}

func TestNewASRWhisperNeedsModel(t *testing.T) {
	if _, err := NewASR(ASROptions{Name: NameWhisperCPP}); err == nil {
		t.Fatal("want error without a model")
	}
	p, err := NewASR(ASROptions{Name: NameWhisperCPP, Model: "m.bin"})
	if err != nil {
		t.Fatal(err)
	}
	w := p.(*whisperCPP)
	if w.binary != "whisper-cli" || w.ffmpeg != "ffmpeg" || w.language != "auto" {
		t.Errorf("defaults = %+v", w)
	}
}

// AC-6: the ffmpeg input has the file: prefix and the file-only whitelist.
func TestFFmpegArgs(t *testing.T) {
	args := ffmpegArgs("/in/master.wav", "/tmp/x/input.wav")
	joined := " " + strings.Join(args, " ") + " "
	for _, want := range []string{" -nostdin ", " -protocol_whitelist file ", " -i file:/in/master.wav ", " -ar 16000 ", " -ac 1 ", " file:/tmp/x/input.wav "} {
		if !strings.Contains(joined, want) {
			t.Errorf("args lack %q: %v", want, args)
		}
	}
	// A path that starts with "-" cannot pass as an option.
	if a := ffmpegArgs("-evil.wav", "o.wav"); !strings.Contains(strings.Join(a, " "), "-i file:-evil.wav") {
		t.Errorf("args = %v", a)
	}
}

func TestWhisperArgs(t *testing.T) {
	w := &whisperCPP{model: "m.bin", language: "zh", prompt: "Grab; rm -rf"}
	args := w.whisperArgs("in.wav", "/tmp/x/out", nil)
	if !reflect.DeepEqual(args[:4], []string{"-m", "m.bin", "-f", "in.wav"}) {
		t.Errorf("args = %v", args)
	}
	if args[len(args)-2] != "--prompt" || args[len(args)-1] != "Grab; rm -rf" {
		t.Errorf("the prompt is not one argument: %v", args)
	}
	// AC-1: one token for each segment (-ml 1) and no -sow.
	joined := " " + strings.Join(args, " ") + " "
	if !strings.Contains(joined, " -ml 1 ") || strings.Contains(joined, " -sow ") {
		t.Errorf("args = %v", args)
	}
	w.prompt = ""
	for _, a := range w.whisperArgs("in.wav", "o", nil) {
		if a == "--prompt" {
			t.Error("empty prompt must add no option")
		}
	}
	// Only blank hints: still no option.
	for _, a := range w.whisperArgs("in.wav", "o", []string{"", "  "}) {
		if a == "--prompt" {
			t.Error("blank hints must add no option")
		}
	}
}

// promptOf returns the value after --prompt, or "" when there is none.
func promptOf(args []string) string {
	for i, a := range args {
		if a == "--prompt" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// AC-5: asr.prompt first, then the hints, without repeats or empty texts.
func TestWhisperArgsHints(t *testing.T) {
	w := &whisperCPP{model: "m.bin", language: "zh", prompt: "以下是普通话。"}
	got := promptOf(w.whisperArgs("in.wav", "o", []string{"Grab", "", "Grab", " 抓取 "}))
	want := "以下是普通话。，Grab，抓取"
	if got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
	// With no asr.prompt, the hints start the prompt with no separator.
	w.prompt = ""
	if got := promptOf(w.whisperArgs("in.wav", "o", []string{"a", "b"})); got != "a，b" {
		t.Errorf("prompt = %q", got)
	}
}

// AC-5: the cut-off. The prompt stops before the first hint that does not fit.
func TestWhisperPromptBudget(t *testing.T) {
	base := strings.Repeat("字", 20) // 60 bytes
	h1, h2, h3 := strings.Repeat("词", 20), strings.Repeat("乙", 20), strings.Repeat("丙", 20)
	// Each hint takes 60 bytes and a 3-byte separator: 60 + 63 + 63 = 186, then
	// + 63 = 249 > 224, so h3 is out. A later short hint is out too: the
	// cut-off is a stop, not a skip.
	got := buildPrompt(base, []string{h1, h2, h3, "短"})
	want := base + promptSeparator + h1 + promptSeparator + h2
	if got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
	// A hint that fits exactly is kept.
	exact := strings.Repeat("x", maxPromptBytes-len(base)-len(promptSeparator))
	if got := buildPrompt(base, []string{exact}); len(got) != maxPromptBytes {
		t.Errorf("exact hint: %d bytes", len(got))
	}
	// With no asr.prompt, there is no separator in the budget.
	if got := buildPrompt("", []string{strings.Repeat("y", maxPromptBytes)}); len(got) != maxPromptBytes {
		t.Errorf("no base: %d bytes", len(got))
	}
}

// The budget counts bytes, not runes: the tokenizer can need one token for each
// byte of a rare character, so a rune count gives no bound on the tokens.
func TestWhisperPromptBudgetCountsBytes(t *testing.T) {
	base := "以下是普通话。"
	rare := strings.Repeat("\U00020000", 40) // CJK Extension B: 40 runes, 160 bytes
	emoji := strings.Repeat("😀", 20)         // 20 runes, 80 bytes
	for _, tc := range []struct {
		name  string
		hints []string
		kept  int // hints that fit
	}{
		{"rare characters fit", []string{rare}, 1},
		{"rare characters over the budget", []string{rare, rare + "a"}, 1},
		{"emoji over the budget", []string{rare, emoji}, 1},
		{"emoji fit", []string{emoji, emoji + "a"}, 2},
	} {
		got := buildPrompt(base, tc.hints)
		if len(got) > maxPromptBytes {
			t.Errorf("%s: %d bytes, over %d", tc.name, len(got), maxPromptBytes)
		}
		if !strings.HasPrefix(got, base) {
			t.Errorf("%s: asr.prompt is not first and whole", tc.name)
		}
		if n := strings.Count(got, promptSeparator); n != tc.kept {
			t.Errorf("%s: %d hints kept, want %d", tc.name, n, tc.kept)
		}
	}
	// The same hints pass a rune count of 100 but not the byte budget.
	if runes := utf8.RuneCountInString(base + promptSeparator + rare + promptSeparator + rare); runes > 100 {
		t.Fatalf("test setup: %d runes", runes)
	}
}

// AC-5: asr.prompt alone fills (or passes) the budget: no hint, no cut.
func TestWhisperPromptKeepsBase(t *testing.T) {
	for _, n := range []int{maxPromptBytes, maxPromptBytes + 50} {
		base := strings.Repeat("b", n)
		if got := buildPrompt(base, []string{"a", "b"}); got != base {
			t.Errorf("base of %d bytes changed: %d bytes", n, len(got))
		}
	}
}

// stubTools writes a fake ffmpeg and a fake whisper.cpp, and returns their paths.
// The fake whisper.cpp copies the stored JSON to the "-of" prefix and records
// its working folder in logFile.
func stubTools(t *testing.T, whisperBody string) (ffmpeg, whisper, logFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs need a POSIX shell")
	}
	dir := t.TempDir()
	logFile = filepath.Join(dir, "log")
	ffmpeg = filepath.Join(dir, "ffmpeg")
	whisper = filepath.Join(dir, "whisper")
	ff := "#!/bin/sh\nfor last; do :; done\nout=${last#file:}\necho \"$out\" >> '" + logFile + "'\n: > \"$out\"\n"
	if err := os.WriteFile(ffmpeg, []byte(ff), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(whisper, []byte("#!/bin/sh\n"+whisperBody), 0o755); err != nil {
		t.Fatal(err)
	}
	return ffmpeg, whisper, logFile
}

func TestTranscribeRunsBothToolsAndCleansUp(t *testing.T) {
	src, err := filepath.Abs(filepath.Join("testdata", "whisper_en.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Find the value after -of and write the stored JSON there.
	body := "while [ $# -gt 0 ]; do if [ \"$1\" = -of ]; then p=$2; fi; shift; done\ncp '" + src + "' \"$p.json\"\n"
	ffmpeg, whisper, logFile := stubTools(t, body)
	p, err := NewASR(ASROptions{Name: NameWhisperCPP, Binary: whisper, Model: "m.bin", FFmpeg: ffmpeg})
	if err != nil {
		t.Fatal(err)
	}
	words, err := p.Transcribe(context.Background(), "master.wav", TranscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 5 || words[0].Text != "Um" {
		t.Errorf("words = %v", words)
	}
	log, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	wav := strings.TrimSpace(string(log))
	if wav == "" {
		t.Fatal("ffmpeg stub did not run")
	}
	if _, err := os.Stat(filepath.Dir(wav)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temporary folder %s was not removed: %v", filepath.Dir(wav), err)
	}
}

func TestTranscribeFailureCleansUp(t *testing.T) {
	ffmpeg, whisper, logFile := stubTools(t, "echo boom >&2\nexit 3\n")
	p, err := NewASR(ASROptions{Name: NameWhisperCPP, Binary: whisper, Model: "m.bin", FFmpeg: ffmpeg})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Transcribe(context.Background(), "master.wav", TranscribeOptions{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	log, _ := os.ReadFile(logFile)
	if dir := filepath.Dir(strings.TrimSpace(string(log))); dir != "." {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("temporary folder %s was not removed", dir)
		}
	}
}

func TestTranscribeMissingOutput(t *testing.T) {
	ffmpeg, whisper, _ := stubTools(t, "exit 0\n")
	p, _ := NewASR(ASROptions{Name: NameWhisperCPP, Binary: whisper, Model: "m.bin", FFmpeg: ffmpeg})
	if _, err := p.Transcribe(context.Background(), "master.wav", TranscribeOptions{}); err == nil {
		t.Fatal("want error when whisper.cpp writes no file")
	}
}

func TestTranscribeMissingBinary(t *testing.T) {
	p, _ := NewASR(ASROptions{Name: NameWhisperCPP, Binary: "/nonexistent/whisper", Model: "m.bin", FFmpeg: "/nonexistent/ffmpeg"})
	if _, err := p.Transcribe(context.Background(), "master.wav", TranscribeOptions{}); err == nil {
		t.Fatal("want error")
	}
}

// AC-2: SplitText follows the unit rules of joinTokens for CJK, Latin words,
// mixed text and punctuation.
func TestSplitText(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{"CJK", "欢迎来到", []string{"欢", "迎", "来", "到"}},
		{"Latin words", "hello world", []string{"hello", "world"}},
		{"mixed", "OK哈尔滨2024年", []string{"OK", "哈", "尔", "滨", "2024", "年"}},
		{"CJK punctuation", "哈尔滨，冻。", []string{"哈", "尔", "滨，", "冻。"}},
		{"Latin punctuation", "hello, world!", []string{"hello,", "world!"}},
		{"apostrophe", "don’t stop", []string{"don’t", "stop"}},
		{"white space", " \t a \n b  ", []string{"a", "b"}},
		{"trailing bracket", "好(吧", []string{"好(", "吧"}},
		{"empty", "", nil},
		{"only space", " \n", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := SplitText(tc.text)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("SplitText(%q) = %q, want %q", tc.text, got, tc.want)
			}
			// The same text, written by whisper as one token for each character,
			// gives the same units.
			var tokens []token
			for i, r := range tc.text {
				tokens = append(tokens, token{text: []byte(string(r)), start: int64(i), end: int64(i + 1)})
			}
			var viaJoin []string
			for _, w := range joinTokens(tokens) {
				viaJoin = append(viaJoin, w.Text)
			}
			if !reflect.DeepEqual(got, viaJoin) {
				t.Errorf("SplitText = %q, joinTokens = %q", got, viaJoin)
			}
		})
	}
}
