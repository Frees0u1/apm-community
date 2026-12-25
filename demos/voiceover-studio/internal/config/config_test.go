package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	voiceoverstudio "voiceover-studio"
)

const defaults = "addr = \"127.0.0.1:1\"\ndata_dir = \"d\"\n[asr]\nprovider = \"none\"\n[llm]\nprovider = \"none\"\n"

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
			want := Config{Addr: tc.wantAddr, DataDir: tc.wantData, ASR: Provider{tc.wantASR}, LLM: Provider{tc.wantLLM}}
			if c != want {
				t.Errorf("got %+v, want %+v", c, want)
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
	if c.Addr == "" || c.ASR.Provider != "none" || c.LLM.Provider != "none" {
		t.Errorf("got %+v", c)
	}
}
