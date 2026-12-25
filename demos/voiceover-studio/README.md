# Voiceover Studio

Voiceover Studio is a local voiceover tool. It builds into one Go binary. The binary starts an HTTP server and serves its pages from `embed.FS`.

This folder holds the skeleton only: the server, the config loader and the provider stubs. Later issues add recording, editing and rendering. The parent issue is [#8](https://github.com/Frees0u1/apm-community/issues/8).

## Run

You need Go 1.22 or later. Run these commands in this folder:

```sh
go run ./cmd/server
```

Open `http://127.0.0.1:8080`. The start page shows the configured providers and links to the settings page.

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

## Layout

- `cmd/server`: the entry point.
- `internal/api`: the HTTP handlers and the router.
- `internal/config`: the config loader.
- `internal/provider`: the ASR and LLM interfaces and the factory.
- `internal/pipeline`, `internal/edl`: empty for now.
- `web`: the embedded templates and static files.

## Requirements for later levels

Later levels need `ffmpeg` on your `PATH`. The skeleton does not call `ffmpeg`.
