package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	voiceoverstudio "voiceover-studio"
)

var defaultPauses = Pauses{MinPauseMS: 700, KeepPauseMS: 300, ThresholdDB: -40}

var defaultRender = Render{CrossfadeMS: 20, TargetLUFS: -16}

var defaultReview = Review{SnapWindowMS: 120}

const defaults = `addr = "127.0.0.1:1"
data_dir = "d"
[asr]
provider = "none"
binary = "bin-default"
[llm]
provider = "none"
base_url = "http://127.0.0.1:1/v1"
model = "m-default"
timeout = "10s"
[llm.models]
polish = "p-default"
[pauses]
min_pause_ms = 700
keep_pause_ms = 300
threshold_db = -40
[render]
crossfade_ms = 20
target_lufs = -16
[review]
snap_window_ms = 120
`

func writeLocal(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.local.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadPrecedence(t *testing.T) {
	const local = `addr = "127.0.0.1:2"
[asr]
provider = "fake"
model = "model-local"
language = "en"
prompt = "prompt-local"
[llm]
base_url = "http://127.0.0.1:2/v1"
model = "m-local"
timeout = "20s"
[llm.models]
polish = "p-local"
`
	env := map[string]string{
		EnvAddr:        "127.0.0.1:3",
		EnvDataDir:     "e",
		EnvASR:         "env-asr",
		EnvASRBinary:   "bin-env",
		EnvASRModel:    "model-env",
		EnvASRLanguage: "zh",
		EnvASRPrompt:   "prompt-env",
		EnvLLM:         "fake",
		EnvLLMBaseURL:  "http://127.0.0.1:3/v1",
		EnvLLMModel:    "m-env",
		EnvLLMTimeout:  "30s",
	}

	llm := func(provider, base, model, timeout, polish string) LLM {
		return LLM{Provider: provider, BaseURL: base, Model: model, Timeout: timeout, Models: map[string]string{"polish": polish}}
	}
	tests := []struct {
		name  string
		local string // empty: no local file
		env   map[string]string
		want  Config
	}{
		{"defaults only", "", nil, Config{"127.0.0.1:1", "d", ASR{Provider: "none", Binary: "bin-default"}, llm("none", "http://127.0.0.1:1/v1", "m-default", "10s", "p-default"), defaultPauses, defaultRender, defaultReview}},
		{"local over defaults", local, nil, Config{"127.0.0.1:2", "d", ASR{"fake", "bin-default", "model-local", "en", "prompt-local"}, llm("none", "http://127.0.0.1:2/v1", "m-local", "20s", "p-local"), defaultPauses, defaultRender, defaultReview}},
		{"env over local", local, env, Config{"127.0.0.1:3", "e", ASR{"env-asr", "bin-env", "model-env", "zh", "prompt-env"}, llm("fake", "http://127.0.0.1:3/v1", "m-env", "30s", "p-local"), defaultPauses, defaultRender, defaultReview}},
		{"env over defaults", "", env, Config{"127.0.0.1:3", "e", ASR{"env-asr", "bin-env", "model-env", "zh", "prompt-env"}, llm("fake", "http://127.0.0.1:3/v1", "m-env", "30s", "p-default"), defaultPauses, defaultRender, defaultReview}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loc := filepath.Join(t.TempDir(), "absent.toml")
			if tc.local != "" {
				loc = writeLocal(t, tc.local)
			}
			c, err := Load([]byte(defaults), loc, func(k string) string { return tc.env[k] })
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(c, tc.want) {
				t.Errorf("got %+v, want %+v", c, tc.want)
			}
		})
	}
}

// AC-8: defaults, then the local file, then the environment.
func TestLoadPausesPrecedence(t *testing.T) {
	const local = "[pauses]\nmin_pause_ms = 900\nthreshold_db = -35.5\n"
	env := map[string]string{EnvMinPauseMS: "1000", EnvKeepPauseMS: "200", EnvThresholdDB: "-50"}
	tests := []struct {
		name  string
		local string
		env   map[string]string
		want  Pauses
	}{
		{"defaults only", "", nil, defaultPauses},
		{"local over defaults", local, nil, Pauses{900, 300, -35.5}},
		{"env over local", local, env, Pauses{1000, 200, -50}},
		{"env over defaults", "", env, Pauses{1000, 200, -50}},
		{"one env value", local, map[string]string{EnvKeepPauseMS: "100"}, Pauses{900, 100, -35.5}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loc := filepath.Join(t.TempDir(), "absent.toml")
			if tc.local != "" {
				loc = writeLocal(t, tc.local)
			}
			c, err := Load([]byte(defaults), loc, func(k string) string { return tc.env[k] })
			if err != nil {
				t.Fatal(err)
			}
			if c.Pauses != tc.want {
				t.Errorf("got %+v, want %+v", c.Pauses, tc.want)
			}
		})
	}
}

// AC-8: a bad value stops the start.
func TestLoadPausesInvalid(t *testing.T) {
	tests := []struct {
		name  string
		local string
		env   map[string]string
		want  string
	}{
		{"keep equals min", "[pauses]\nkeep_pause_ms = 700\n", nil, "keep_pause_ms"},
		{"keep above min", "", map[string]string{EnvKeepPauseMS: "800"}, "keep_pause_ms"},
		{"min zero", "[pauses]\nmin_pause_ms = 0\n", nil, "min_pause_ms"},
		{"min negative", "", map[string]string{EnvMinPauseMS: "-5"}, "min_pause_ms"},
		{"keep zero", "[pauses]\nkeep_pause_ms = 0\n", nil, "keep_pause_ms"},
		{"threshold positive", "[pauses]\nthreshold_db = 3\n", nil, "threshold_db"},
		{"threshold zero", "", map[string]string{EnvThresholdDB: "0"}, "threshold_db"},
		{"threshold too low", "[pauses]\nthreshold_db = -500\n", nil, "threshold_db"},
		{"env not a number", "", map[string]string{EnvMinPauseMS: "abc"}, EnvMinPauseMS},
		{"env not a float", "", map[string]string{EnvThresholdDB: "loud"}, EnvThresholdDB},
		{"env nan", "", map[string]string{EnvThresholdDB: "NaN"}, EnvThresholdDB},
		{"wrong type in file", "[pauses]\nmin_pause_ms = \"x\"\n", nil, "min_pause_ms"},
		{"unknown pauses key", "[pauses]\nmin_pause = 5\n", nil, "pauses.min_pause"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loc := filepath.Join(t.TempDir(), "absent.toml")
			if tc.local != "" {
				loc = writeLocal(t, tc.local)
			}
			_, err := Load([]byte(defaults), loc, func(k string) string { return tc.env[k] })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to name %q", err, tc.want)
			}
		})
	}
}

// AC-6: defaults, then the local file, then the environment.
func TestLoadReviewPrecedence(t *testing.T) {
	const local = "[review]\nsnap_window_ms = 80\n"
	env := map[string]string{EnvSnapWindowMS: "0"}
	tests := []struct {
		name  string
		local string
		env   map[string]string
		want  int
	}{
		{"default", "", nil, 120},
		{"file", local, nil, 80},
		{"env over file", local, env, 0},
		{"env over default", "", map[string]string{EnvSnapWindowMS: "500"}, 500},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loc := filepath.Join(t.TempDir(), "absent.toml")
			if tc.local != "" {
				loc = writeLocal(t, tc.local)
			}
			c, err := Load([]byte(defaults), loc, func(k string) string { return tc.env[k] })
			if err != nil {
				t.Fatal(err)
			}
			if c.Review.SnapWindowMS != tc.want {
				t.Errorf("got %d, want %d", c.Review.SnapWindowMS, tc.want)
			}
		})
	}
}

// AC-6: a value outside 0 to 500 stops the start.
func TestLoadReviewInvalid(t *testing.T) {
	tests := []struct {
		name  string
		local string
		env   map[string]string
		want  string
	}{
		{"file below range", "[review]\nsnap_window_ms = -1\n", nil, "snap_window_ms"},
		{"file above range", "[review]\nsnap_window_ms = 501\n", nil, "snap_window_ms"},
		{"env below range", "", map[string]string{EnvSnapWindowMS: "-1"}, "snap_window_ms"},
		{"env above range", "", map[string]string{EnvSnapWindowMS: "501"}, "snap_window_ms"},
		{"env not a number", "", map[string]string{EnvSnapWindowMS: "wide"}, EnvSnapWindowMS},
		{"unknown review key", "[review]\nsnap = 5\n", nil, "review.snap"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loc := filepath.Join(t.TempDir(), "absent.toml")
			if tc.local != "" {
				loc = writeLocal(t, tc.local)
			}
			_, err := Load([]byte(defaults), loc, func(k string) string { return tc.env[k] })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to name %q", err, tc.want)
			}
		})
	}
}

func TestLoadUnknownKey(t *testing.T) {
	noEnv := func(string) string { return "" }
	tests := []struct {
		name, defaults, local, want string
	}{
		{"local nested typo", defaults, "[asr]\nprovidr = \"fake\"\n", "asr.providr"},
		{"local llm typo", defaults, "[llm]\nbase_ur = \"x\"\n", "llm.base_ur"},
		{"local top-level typo", defaults, "adr = \"x\"\n", "adr"},
		{"defaults typo", "adr = \"x\"\n", "", "adr"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loc := filepath.Join(t.TempDir(), "absent.toml")
			if tc.local != "" {
				loc = writeLocal(t, tc.local)
			}
			_, err := Load([]byte(tc.defaults), loc, noEnv)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to name %q", err, tc.want)
			}
		})
	}
}

func TestLoadInvalidTimeout(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent.toml")
	tests := []struct {
		name  string
		local string
		env   string
	}{
		{"not a duration in file", "[llm]\ntimeout = \"soon\"\n", ""},
		{"not a duration in env", "", "soon"},
		{"zero", "", "0s"},
		{"negative", "", "-5s"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loc := absent
			if tc.local != "" {
				loc = writeLocal(t, tc.local)
			}
			_, err := Load([]byte(defaults), loc, func(k string) string {
				if k == EnvLLMTimeout {
					return tc.env
				}
				return ""
			})
			if err == nil || !strings.Contains(err.Error(), "timeout") {
				t.Fatalf("err = %v, want a timeout error", err)
			}
		})
	}
}

func TestWhisperNeedsModel(t *testing.T) {
	none := func(string) string { return "" }
	absent := func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent.toml") }
	t.Run("missing model fails", func(t *testing.T) {
		loc := writeLocal(t, "[asr]\nprovider = \"whisper_cpp\"\n")
		_, err := Load([]byte(defaults), loc, none)
		if err == nil || !strings.Contains(err.Error(), "asr.model") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("model from the environment", func(t *testing.T) {
		loc := writeLocal(t, "[asr]\nprovider = \"whisper_cpp\"\n")
		c, err := Load([]byte(defaults), loc, func(k string) string {
			if k == EnvASRModel {
				return "m.bin"
			}
			return ""
		})
		if err != nil || c.ASR.Model != "m.bin" {
			t.Fatalf("got %+v, %v", c.ASR, err)
		}
	})
	t.Run("provider from the environment", func(t *testing.T) {
		_, err := Load([]byte(defaults), absent(t), func(k string) string {
			if k == EnvASR {
				return "whisper_cpp"
			}
			return ""
		})
		if err == nil {
			t.Fatal("want error")
		}
	})
	t.Run("none needs no model", func(t *testing.T) {
		if _, err := Load([]byte(defaults), absent(t), none); err != nil {
			t.Fatal(err)
		}
	})
}

func TestTimeoutDuration(t *testing.T) {
	if d := (LLM{Timeout: "90s"}).TimeoutDuration(); d != 90*time.Second {
		t.Errorf("got %v", d)
	}
}

func TestLoadBadDefaults(t *testing.T) {
	if _, err := Load([]byte("addr = "), filepath.Join(t.TempDir(), "x.toml"), func(string) string { return "" }); err == nil {
		t.Fatal("want error for invalid defaults")
	}
}

func TestShippedDefaults(t *testing.T) {
	c, err := Load(voiceoverstudio.Defaults, filepath.Join(t.TempDir(), "absent.toml"), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr == "" || c.ASR.Provider != "none" || c.Pauses != defaultPauses || c.Render != defaultRender || c.Review != defaultReview {
		t.Errorf("got %+v", c)
	}
	if c.ASR.Model != "" || c.ASR.Language != "" || c.ASR.Prompt != "" || strings.ContainsAny(c.ASR.Binary, `/\`) {
		t.Errorf("asr defaults hold a path or a value: %+v", c.ASR)
	}
	if c.LLM.Provider != "openai_compatible" || c.LLM.BaseURL != "http://127.0.0.1:11434/v1" {
		t.Errorf("llm = %+v", c.LLM)
	}
	if c.LLM.Model == "" || c.LLM.TimeoutDuration() <= 0 {
		t.Errorf("llm = %+v", c.LLM)
	}
}
