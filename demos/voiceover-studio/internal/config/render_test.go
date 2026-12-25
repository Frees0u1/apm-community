package config

import (
	"path/filepath"
	"strings"
	"testing"
)

// AC-7: defaults, then the local file, then the environment.
func TestLoadRenderPrecedence(t *testing.T) {
	const local = "[render]\ncrossfade_ms = 12\ntarget_lufs = -18.5\n"
	env := map[string]string{EnvCrossfadeMS: "30", EnvTargetLUFS: "-23"}
	tests := []struct {
		name  string
		local string
		env   map[string]string
		want  Render
	}{
		{"defaults only", "", nil, defaultRender},
		{"local over defaults", local, nil, Render{12, -18.5}},
		{"env over local", local, env, Render{30, -23}},
		{"env over defaults", "", env, Render{30, -23}},
		{"one env value", local, map[string]string{EnvTargetLUFS: "-14"}, Render{12, -14}},
		{"lowest values", "", map[string]string{EnvCrossfadeMS: "10", EnvTargetLUFS: "-70"}, Render{10, -70}},
		{"highest values", "", map[string]string{EnvCrossfadeMS: "30", EnvTargetLUFS: "-5"}, Render{30, -5}},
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
			if c.Render != tc.want {
				t.Errorf("got %+v, want %+v", c.Render, tc.want)
			}
		})
	}
}

// AC-7: a value outside the range stops the start with a clear error.
func TestLoadRenderInvalid(t *testing.T) {
	tests := []struct {
		name  string
		local string
		env   map[string]string
		want  string
	}{
		{"crossfade too short", "[render]\ncrossfade_ms = 9\n", nil, "crossfade_ms"},
		{"crossfade too long", "", map[string]string{EnvCrossfadeMS: "31"}, "crossfade_ms"},
		{"crossfade zero", "[render]\ncrossfade_ms = 0\n", nil, "crossfade_ms"},
		{"lufs too high", "[render]\ntarget_lufs = -4\n", nil, "target_lufs"},
		{"lufs too low", "", map[string]string{EnvTargetLUFS: "-71"}, "target_lufs"},
		{"lufs positive", "[render]\ntarget_lufs = 3\n", nil, "target_lufs"},
		{"env crossfade not a number", "", map[string]string{EnvCrossfadeMS: "fast"}, EnvCrossfadeMS},
		{"env lufs not a number", "", map[string]string{EnvTargetLUFS: "loud"}, EnvTargetLUFS},
		{"env lufs nan", "", map[string]string{EnvTargetLUFS: "NaN"}, EnvTargetLUFS},
		{"unknown render key", "[render]\nfade = 5\n", nil, "render.fade"},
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
