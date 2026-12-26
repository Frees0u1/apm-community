// Package config loads the settings of the server.
//
// Precedence, lowest first: the defaults, the local file, the environment.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// ASR holds the settings of the speech-to-text provider.
type ASR struct {
	Provider string `toml:"provider"`
	// Binary is the whisper.cpp command. A bare name is looked up on PATH.
	// An empty value selects the default "whisper-cli".
	Binary string `toml:"binary"`
	// Model is the whisper.cpp model file. Load requires it for whisper_cpp.
	Model string `toml:"model"`
	// Language is a language code such as "en", or "auto". Empty selects "auto".
	Language string `toml:"language"`
	// Prompt is an optional text that guides the recognizer.
	Prompt string `toml:"prompt"`
}

// LLM holds the settings of the language model provider.
type LLM struct {
	Provider string `toml:"provider"`
	BaseURL  string `toml:"base_url"`
	Model    string `toml:"model"`
	// Timeout is a duration string such as "60s". Load checks it.
	Timeout string `toml:"timeout"`
	// Models maps a task to a model. A task that is not here uses Model.
	Models map[string]string `toml:"models"`
}

// TimeoutDuration returns Timeout as a duration. Load has checked it.
func (l LLM) TimeoutDuration() time.Duration {
	d, _ := time.ParseDuration(l.Timeout)
	return d
}

// Pauses holds the settings of pause detection.
type Pauses struct {
	// MinPauseMS is the shortest silence that counts as a pause.
	MinPauseMS int `toml:"min_pause_ms"`
	// KeepPauseMS is the length that a shortened pause keeps.
	KeepPauseMS int `toml:"keep_pause_ms"`
	// ThresholdDB is the level below which audio counts as silence. It is negative.
	ThresholdDB float64 `toml:"threshold_db"`
}

// Render holds the settings of the render.
type Render struct {
	// CrossfadeMS is the length of the crossfade at each cut. It is 10 to 30.
	CrossfadeMS int `toml:"crossfade_ms"`
	// TargetLUFS is the loudness target of the result, from -70 to -5.
	TargetLUFS float64 `toml:"target_lufs"`
}

// Review holds the settings of the review.
type Review struct {
	// SnapWindowMS is how far a snapped edge may move, in ms. It is 0 to 500.
	// 0 turns snapping off.
	SnapWindowMS int `toml:"snap_window_ms"`
}

// Config holds all settings.
type Config struct {
	Addr    string `toml:"addr"`
	DataDir string `toml:"data_dir"`
	ASR     ASR    `toml:"asr"`
	LLM     LLM    `toml:"llm"`
	Pauses  Pauses `toml:"pauses"`
	Render  Render `toml:"render"`
	Review  Review `toml:"review"`
}

// Environment variable names. All carry the prefix VOICEOVER_STUDIO_.
const (
	EnvAddr        = "VOICEOVER_STUDIO_ADDR"
	EnvDataDir     = "VOICEOVER_STUDIO_DATA_DIR"
	EnvASR         = "VOICEOVER_STUDIO_ASR_PROVIDER"
	EnvASRBinary   = "VOICEOVER_STUDIO_ASR_BINARY"
	EnvASRModel    = "VOICEOVER_STUDIO_ASR_MODEL"
	EnvASRLanguage = "VOICEOVER_STUDIO_ASR_LANGUAGE"
	EnvASRPrompt   = "VOICEOVER_STUDIO_ASR_PROMPT"
	EnvLLM         = "VOICEOVER_STUDIO_LLM_PROVIDER"
	EnvLLMBaseURL  = "VOICEOVER_STUDIO_LLM_BASE_URL"
	EnvLLMModel    = "VOICEOVER_STUDIO_LLM_MODEL"
	EnvLLMTimeout  = "VOICEOVER_STUDIO_LLM_TIMEOUT"
	EnvMinPauseMS  = "VOICEOVER_STUDIO_PAUSES_MIN_PAUSE_MS"
	EnvKeepPauseMS = "VOICEOVER_STUDIO_PAUSES_KEEP_PAUSE_MS"
	EnvThresholdDB = "VOICEOVER_STUDIO_PAUSES_THRESHOLD_DB"

	EnvCrossfadeMS = "VOICEOVER_STUDIO_RENDER_CROSSFADE_MS"
	EnvTargetLUFS  = "VOICEOVER_STUDIO_RENDER_TARGET_LUFS"

	EnvSnapWindowMS = "VOICEOVER_STUDIO_REVIEW_SNAP_WINDOW_MS"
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
	override(&c.ASR.Binary, getenv(EnvASRBinary))
	override(&c.ASR.Model, getenv(EnvASRModel))
	override(&c.ASR.Language, getenv(EnvASRLanguage))
	override(&c.ASR.Prompt, getenv(EnvASRPrompt))
	if c.ASR.Provider == "whisper_cpp" && c.ASR.Model == "" {
		return Config{}, fmt.Errorf("asr.model is required when asr.provider is whisper_cpp (or set %s)", EnvASRModel)
	}
	override(&c.LLM.Provider, getenv(EnvLLM))
	override(&c.LLM.BaseURL, getenv(EnvLLMBaseURL))
	override(&c.LLM.Model, getenv(EnvLLMModel))
	override(&c.LLM.Timeout, getenv(EnvLLMTimeout))
	if c.LLM.Timeout != "" {
		d, err := time.ParseDuration(c.LLM.Timeout)
		if err != nil {
			return Config{}, fmt.Errorf("llm timeout: %w", err)
		}
		if d <= 0 {
			return Config{}, fmt.Errorf("llm timeout %q must be positive", c.LLM.Timeout)
		}
	}
	if err := overrideInt(&c.Pauses.MinPauseMS, EnvMinPauseMS, getenv(EnvMinPauseMS)); err != nil {
		return Config{}, err
	}
	if err := overrideInt(&c.Pauses.KeepPauseMS, EnvKeepPauseMS, getenv(EnvKeepPauseMS)); err != nil {
		return Config{}, err
	}
	if v := getenv(EnvThresholdDB); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return Config{}, fmt.Errorf("%s: %q is not a number", EnvThresholdDB, v)
		}
		c.Pauses.ThresholdDB = f
	}
	if err := c.Pauses.validate(); err != nil {
		return Config{}, err
	}
	if err := overrideInt(&c.Render.CrossfadeMS, EnvCrossfadeMS, getenv(EnvCrossfadeMS)); err != nil {
		return Config{}, err
	}
	if v := getenv(EnvTargetLUFS); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return Config{}, fmt.Errorf("%s: %q is not a number", EnvTargetLUFS, v)
		}
		c.Render.TargetLUFS = f
	}
	if err := c.Render.validate(); err != nil {
		return Config{}, err
	}
	if err := overrideInt(&c.Review.SnapWindowMS, EnvSnapWindowMS, getenv(EnvSnapWindowMS)); err != nil {
		return Config{}, err
	}
	if err := c.Review.validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Limits of the review settings.
const (
	MinSnapWindowMS = 0
	MaxSnapWindowMS = 500
)

func (r Review) validate() error {
	if r.SnapWindowMS < MinSnapWindowMS || r.SnapWindowMS > MaxSnapWindowMS {
		return fmt.Errorf("review.snap_window_ms must be between %d and %d, got %d", MinSnapWindowMS, MaxSnapWindowMS, r.SnapWindowMS)
	}
	return nil
}

// Limits of the render settings.
const (
	MinCrossfadeMS = 10
	MaxCrossfadeMS = 30
	MinTargetLUFS  = -70
	MaxTargetLUFS  = -5
)

func (r Render) validate() error {
	if r.CrossfadeMS < MinCrossfadeMS || r.CrossfadeMS > MaxCrossfadeMS {
		return fmt.Errorf("render.crossfade_ms must be between %d and %d, got %d", MinCrossfadeMS, MaxCrossfadeMS, r.CrossfadeMS)
	}
	if !(r.TargetLUFS >= MinTargetLUFS && r.TargetLUFS <= MaxTargetLUFS) {
		return fmt.Errorf("render.target_lufs must be between %d and %d, got %g", MinTargetLUFS, MaxTargetLUFS, r.TargetLUFS)
	}
	return nil
}

func (p Pauses) validate() error {
	if p.MinPauseMS <= 0 {
		return fmt.Errorf("pauses.min_pause_ms must be above 0, got %d", p.MinPauseMS)
	}
	if p.KeepPauseMS <= 0 {
		return fmt.Errorf("pauses.keep_pause_ms must be above 0, got %d", p.KeepPauseMS)
	}
	if p.KeepPauseMS >= p.MinPauseMS {
		return fmt.Errorf("pauses.keep_pause_ms (%d) must be below pauses.min_pause_ms (%d)", p.KeepPauseMS, p.MinPauseMS)
	}
	if !(p.ThresholdDB < 0) || p.ThresholdDB < -120 {
		return fmt.Errorf("pauses.threshold_db must be between -120 and 0 (exclusive), got %g", p.ThresholdDB)
	}
	return nil
}

func overrideInt(dst *int, name, v string) error {
	if v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fmt.Errorf("%s: %q is not a whole number", name, v)
	}
	*dst = n
	return nil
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
