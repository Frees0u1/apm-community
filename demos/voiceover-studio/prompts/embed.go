// Package prompts embeds the prompt files of the LLM tasks.
package prompts

import _ "embed"

// Polish is the system prompt of the polish task.
//
//go:embed polish.md
var Polish string
