// Package config loads the settings of the server.
//
// Precedence, lowest first: the defaults, the local file, the environment.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
)

// Provider names one provider implementation.
type Provider struct {
	Provider string `toml:"provider"`
}

// Config holds all settings.
type Config struct {
	Addr    string   `toml:"addr"`
	DataDir string   `toml:"data_dir"`
	ASR     Provider `toml:"asr"`
	LLM     Provider `toml:"llm"`
}

// Environment variable names. All carry the prefix VOICEOVER_STUDIO_.
const (
	EnvAddr    = "VOICEOVER_STUDIO_ADDR"
	EnvDataDir = "VOICEOVER_STUDIO_DATA_DIR"
	EnvASR     = "VOICEOVER_STUDIO_ASR_PROVIDER"
	EnvLLM     = "VOICEOVER_STUDIO_LLM_PROVIDER"
)

// Load decodes defaults (TOML text), then the file at localPath if it exists,
// then the environment. getenv is os.Getenv in production. An unknown key in
// either source is an error.
func Load(defaults []byte, localPath string, getenv func(string) string) (Config, error) {
	var c Config
	md, err := toml.Decode(string(defaults), &c)
	if err != nil {
		return Config{}, fmt.Errorf("read defaults: %w", err)
	}
	if err := noUnknown("defaults", md); err != nil {
		return Config{}, err
	}
	if _, err := os.Stat(localPath); err == nil {
		// Decoding into the same struct keeps the values that the file omits.
		md, err := toml.DecodeFile(localPath, &c)
		if err != nil {
			return Config{}, fmt.Errorf("read %s: %w", localPath, err)
		}
		if err := noUnknown(localPath, md); err != nil {
			return Config{}, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("stat %s: %w", localPath, err)
	}
	override(&c.Addr, getenv(EnvAddr))
	override(&c.DataDir, getenv(EnvDataDir))
	override(&c.ASR.Provider, getenv(EnvASR))
	override(&c.LLM.Provider, getenv(EnvLLM))
	return c, nil
}

func noUnknown(name string, md toml.MetaData) error {
	keys := md.Undecoded()
	if len(keys) == 0 {
		return nil
	}
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = k.String()
	}
	return fmt.Errorf("%s: unknown key(s): %s", name, strings.Join(names, ", "))
}

func override(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}
