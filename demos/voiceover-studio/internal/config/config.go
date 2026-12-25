// Package config loads the settings of the server.
//
// Precedence, lowest first: the defaults file, the local file, the environment.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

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

// Load reads defaultsPath (required), then localPath (optional), then the
// environment. getenv is os.Getenv in production.
func Load(defaultsPath, localPath string, getenv func(string) string) (Config, error) {
	var c Config
	if _, err := toml.DecodeFile(defaultsPath, &c); err != nil {
		return Config{}, fmt.Errorf("read %s: %w", defaultsPath, err)
	}
	if _, err := os.Stat(localPath); err == nil {
		// Decoding into the same struct keeps the values that the file omits.
		if _, err := toml.DecodeFile(localPath, &c); err != nil {
			return Config{}, fmt.Errorf("read %s: %w", localPath, err)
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

func override(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}
