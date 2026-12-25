// Package voiceoverstudio embeds the default settings, so the binary needs no file on disk for them.
package voiceoverstudio

import _ "embed"

// Defaults is the content of config.toml.
//
//go:embed config.toml
var Defaults []byte
