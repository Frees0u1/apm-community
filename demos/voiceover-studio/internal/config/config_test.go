package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	voiceoverstudio "voiceover-studio"
)

const defaults = "addr = \"127.0.0.1:1\"\ndata_dir = \"d\"\n[asr]\nprovider = \"none\"\n[llm]\nprovider = \"none\"\n" +
	"[pauses]\nmin_pause_ms = 700\nkeep_pause_ms = 300\nthreshold_db = -40\n"

var defaultPauses = Pauses{MinPauseMS: 700, KeepPauseMS: 300, ThresholdDB: -40}

func writeLocal(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.local.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadPrecedence(t *testing.T) {
	const local = "addr = \"127.0.0.1:2\"\n[asr]\nprovider = \"fake\"\n"
	env := map[string]string{
		EnvAddr:    "127.0.0.1:3",
		EnvDataDir: "e",
		EnvASR:     "env-asr",
		EnvLLM:     "fake",
	}

	tests := []struct {
		name     string
		local    string // empty: no local file
		env      map[string]string
		wantAddr string
		wantData string
		wantASR  string
		wantLLM  string
	}{
		{"defaults only", "", nil, "127.0.0.1:1", "d", "none", "none"},
		{"local over defaults", local, nil, "127.0.0.1:2", "d", "fake", "none"},
		{"env over local", local, env, "127.0.0.1:3", "e", "env-asr", "fake"},
		{"env over defaults", "", env, "127.0.0.1:3", "e", "env-asr", "fake"},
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
			want := Config{Addr: tc.wantAddr, DataDir: tc.wantData, ASR: Provider{tc.wantASR}, LLM: Provider{tc.wantLLM}, Pauses: defaultPauses}
			if c != want {
				t.Errorf("got %+v, want %+v", c, want)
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

func TestLoadUnknownKey(t *testing.T) {
	noEnv := func(string) string { return "" }
	tests := []struct {
		name, defaults, local, want string
	}{
		{"local nested typo", defaults, "[asr]\nprovidr = \"fake\"\n", "asr.providr"},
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
	if c.Addr == "" || c.ASR.Provider != "none" || c.LLM.Provider != "none" || c.Pauses != defaultPauses {
		t.Errorf("got %+v", c)
	}
}
