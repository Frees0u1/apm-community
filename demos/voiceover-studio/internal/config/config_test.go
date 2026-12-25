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

const defaults = `addr = "127.0.0.1:1"
data_dir = "d"
[asr]
provider = "none"
[llm]
provider = "none"
base_url = "http://127.0.0.1:1/v1"
model = "m-default"
timeout = "10s"
[llm.models]
polish = "p-default"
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
[llm]
base_url = "http://127.0.0.1:2/v1"
model = "m-local"
timeout = "20s"
[llm.models]
polish = "p-local"
`
	env := map[string]string{
		EnvAddr:       "127.0.0.1:3",
		EnvDataDir:    "e",
		EnvASR:        "env-asr",
		EnvLLM:        "fake",
		EnvLLMBaseURL: "http://127.0.0.1:3/v1",
		EnvLLMModel:   "m-env",
		EnvLLMTimeout: "30s",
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
		{"defaults only", "", nil, Config{"127.0.0.1:1", "d", Provider{"none"}, llm("none", "http://127.0.0.1:1/v1", "m-default", "10s", "p-default")}},
		{"local over defaults", local, nil, Config{"127.0.0.1:2", "d", Provider{"fake"}, llm("none", "http://127.0.0.1:2/v1", "m-local", "20s", "p-local")}},
		{"env over local", local, env, Config{"127.0.0.1:3", "e", Provider{"env-asr"}, llm("fake", "http://127.0.0.1:3/v1", "m-env", "30s", "p-local")}},
		{"env over defaults", "", env, Config{"127.0.0.1:3", "e", Provider{"env-asr"}, llm("fake", "http://127.0.0.1:3/v1", "m-env", "30s", "p-default")}},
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
	if c.Addr == "" || c.ASR.Provider != "none" {
		t.Errorf("got %+v", c)
	}
	if c.LLM.Provider != "openai_compatible" || c.LLM.BaseURL != "http://127.0.0.1:11434/v1" {
		t.Errorf("llm = %+v", c.LLM)
	}
	if c.LLM.Model == "" || c.LLM.TimeoutDuration() <= 0 {
		t.Errorf("llm = %+v", c.LLM)
	}
}
