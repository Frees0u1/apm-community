# Voiceover Studio

Voiceover Studio is a local voiceover tool. It builds into one Go binary. The binary starts an HTTP server and serves its pages from `embed.FS`.

The server has projects, a script editor, a teleprompter and browser recording. Later issues add editing and rendering. The parent issue is [#8](https://github.com/Frees0u1/apm-community/issues/8).

## Run

You need Go 1.22 or later and `ffmpeg` (with `ffprobe`) on your `PATH`. The server uses `ffmpeg` to convert each recording. Without `ffmpeg`, the pages work but uploads return an error.

Run this command in this folder:

```sh
go run ./cmd/server
```

Open `http://127.0.0.1:8080`. The start page lists the projects, has a form to make a project and links to the settings page.

## Record

1. Make a project on the start page. Open the project.
2. Write the script. Select **Save script**.
3. Use the teleprompter. Select **Start** to scroll the script. Select **Pause** to stop. Set the speed and the font size with the sliders. Select **Top** to go back to the start.
4. Select **Record**. The browser asks for permission to use the microphone. Read the script.
5. Select **Stop**. The page uploads the recording. The server converts it. The recording appears in the list with an audio player for the master file.

Chrome and Firefox record webm/opus. Safari records mp4/aac. The server accepts both.

## Data folder

The server keeps all data as files in the data directory (`data_dir`, default `data`):

```text
<data_dir>/projects/<id>/project.json
<data_dir>/projects/<id>/recordings/<rid>/original.webm (or .mp4, .ogg)
<data_dir>/projects/<id>/recordings/<rid>/master.wav
```

- `project.json` holds the name, the script and the list of recordings.
- `original.*` is the upload without changes.
- `master.wav` is the converted file: 48 kHz, mono, 16-bit PCM.
- Each `<id>` and `<rid>` is 16 lowercase hexadecimal characters. The server refuses other values.

## Check

```sh
go vet ./...
go test ./...
```

From the repository root, add `-C demos/voiceover-studio` after `go`. For example: `go -C demos/voiceover-studio test ./...`.

## Configuration

The server reads three sources. A later source overrides an earlier source.

1. `config.toml` holds the defaults. The binary embeds this file, so it needs no file on disk for the defaults.
2. `config.local.toml` holds your changes. Git ignores this file. The file is optional. The server reads it from the folder where the server starts. An unknown key in this file stops the server at start.
3. Environment variables override single values.

| Setting | TOML key | Environment variable | Default |
|---|---|---|---|
| Listen address | `addr` | `VOICEOVER_STUDIO_ADDR` | `127.0.0.1:8080` |
| Data directory | `data_dir` | `VOICEOVER_STUDIO_DATA_DIR` | `data` |
| ASR provider | `asr.provider` | `VOICEOVER_STUDIO_ASR_PROVIDER` | `none` |
| LLM provider | `llm.provider` | `VOICEOVER_STUDIO_LLM_PROVIDER` | `openai_compatible` |
| LLM base URL | `llm.base_url` | `VOICEOVER_STUDIO_LLM_BASE_URL` | `http://127.0.0.1:11434/v1` |
| LLM model | `llm.model` | `VOICEOVER_STUDIO_LLM_MODEL` | `qwen2.5:7b` |
| LLM timeout | `llm.timeout` | `VOICEOVER_STUDIO_LLM_TIMEOUT` | `60s` |
| Model for one task | `[llm.models]` table, task name to model | none | empty |

Provider names: `none` returns a "not configured" error. `fake` returns fixed output for tests. `openai_compatible` calls an OpenAI-compatible chat API. An unknown name stops the server at start.

The timeout is a duration string, for example `30s` or `2m`. It must be positive. An invalid value stops the server at start. Each call to the LLM server uses this timeout.

A task that has no entry in `[llm.models]` uses `llm.model`. Example for `config.local.toml`:

```toml
[llm]
model = "llama3.1:8b"

[llm.models]
polish = "qwen2.5:14b"
```

## LLM provider

The `openai_compatible` provider sends `POST {base_url}/chat/completions`. The request holds a system message, a user message and a `response_format` of type `json_schema`. The browser never calls the LLM. Only the server does.

The schema name is the task name. The provider replaces each character outside `a-z`, `A-Z`, `0-9`, `_` and `-` with `_`, and cuts the name to 64 characters.

The request sets `"strict": true` only when the caller sets `Request.Strict`. Set it only for a server that supports it, for example OpenAI. A strict server answers HTTP 400 unless every object in the schema has `"additionalProperties": false` and lists every property in `required`. `CompleteJSON` does not retry on a 400. Ollama and most local servers do not need `Strict`.

The provider connects on the first request. It does not connect at start. If no LLM server runs, the server starts and levels 0 and 1 work as before.

The helper `provider.CompleteJSON` decodes the answer into a typed struct. It rejects unknown fields and missing required fields. If the answer is invalid, it asks one more time. If the second answer is also invalid, it returns an error that wraps `ErrInvalidAnswer`. A transport error or a timeout is returned at once, with no second request.

## Settings page

Open `http://127.0.0.1:8080/settings`. The page shows the providers, the `base_url` and the connection state of the LLM server. If the server answers, the page lists its models. If the server does not answer, the page shows "not available".

The page asks `GET {root}/api/tags` first. `{root}` is `base_url` without the `/v1` ending. If that call fails, the page asks `GET {base_url}/models`. The server probes only when you open the page. The start page never probes.

## Level 2: LLM with Ollama

Level 2 uses a language model. To run it with Ollama:

1. Install [Ollama](https://ollama.com) and start it. It listens on `127.0.0.1:11434`.
2. Pull the model: `ollama pull qwen2.5:7b`.
3. Start the server. Open `/settings`. The state must be "available".

To run the integration test against a real server, set the variables and run the test. Without `VOICEOVER_STUDIO_LLM_BASE_URL`, the test is skipped. CI skips it.

```sh
VOICEOVER_STUDIO_LLM_BASE_URL=http://127.0.0.1:11434/v1 VOICEOVER_STUDIO_LLM_MODEL=qwen2.5:7b go test ./internal/provider -run Integration -v
```

## Script polish

Script polish asks the LLM to improve the saved script. Only the server calls the LLM.

1. Write the script and select **Save script**. Polish uses the saved script, not the text that you have not saved.
2. Select **Polish script**. The page shows the original script and the polished script side by side.
3. Select **Accept** to replace the stored script with the polished script. The editor shows the new text. Select **Reject** to close the panel. Reject sends no request, and the stored script stays the same.

The prompt is in `prompts/polish.md`. The binary embeds it. To use another model for polish, set `polish` in the `[llm.models]` table (see Configuration).

If the LLM gives an invalid answer twice, or the server does not answer, the page shows a short error. The stored script does not change. The error text never shows the server address.

The page checks the LLM server after it loads. If no server answers, or `llm.provider` is `none`, the **Polish script** button is disabled. The recording features work as before.

## Layout

- `cmd/server`: the entry point.
- `internal/api`: the HTTP handlers and the router.
- `internal/config`: the config loader.
- `internal/provider`: the ASR and LLM interfaces and the factory.
- `internal/store`: the file store for projects and recordings.
- `internal/pipeline`: the conversion to the master WAV file with `ffmpeg`, and `ffprobe` checks.
- `internal/edl`: empty for now.
- `prompts`: the embedded prompt files of the LLM tasks.
- `web`: the embedded templates and static files.

## Requirements

The conversion tests need `ffmpeg` and `ffprobe` on your `PATH`. A test skips when one is missing. The CI job installs both.
