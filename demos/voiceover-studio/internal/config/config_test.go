package config

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadPrecedence(t *testing.T) {
	const defaults = "addr = \"127.0.0.1:1\"\ndata_dir = \"d\"\n[asr]\nprovider = \"none\"\n[llm]\nprovider = \"none\"\n"
	const local = "addr = \"127.0.0.1:2\"\n[asr]\nprovider = \"fake\"\n"
	env := map[string]string{EnvAddr: "127.0.0.1:3", EnvLLM: "fake"}

	tests := []struct {
		name      string
		local     string // empty: no local file
		env       map[string]string
		wantAddr  string
		wantASR   string
		wantLLM   string
		wantDData string
	}{
		{"defaults only", "", nil, "127.0.0.1:1", "none", "none", "d"},
		{"local over defaults", local, nil, "127.0.0.1:2", "fake", "none", "d"},
		{"env over local", local, env, "127.0.0.1:3", "fake", "fake", "d"},
		{"env over defaults", "", env, "127.0.0.1:3", "none", "fake", "d"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			def := write(t, dir, "config.toml", defaults)
			loc := filepath.Join(dir, "config.local.toml")
			if tc.local != "" {
				loc = write(t, dir, "config.local.toml", tc.local)
			}
			c, err := Load(def, loc, func(k string) string { return tc.env[k] })
			if err != nil {
				t.Fatal(err)
			}
			if c.Addr != tc.wantAddr || c.ASR.Provider != tc.wantASR || c.LLM.Provider != tc.wantLLM || c.DataDir != tc.wantDData {
				t.Errorf("got %+v", c)
			}
		})
	}
}

func TestLoadMissingDefaults(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(filepath.Join(dir, "none.toml"), filepath.Join(dir, "l.toml"), func(string) string { return "" }); err == nil {
		t.Fatal("want error for missing defaults file")
	}
}

func TestShippedDefaults(t *testing.T) {
	c, err := Load("../../config.toml", "../../no-such-local.toml", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr == "" || c.ASR.Provider != "none" || c.LLM.Provider != "none" {
		t.Errorf("got %+v", c)
	}
}
