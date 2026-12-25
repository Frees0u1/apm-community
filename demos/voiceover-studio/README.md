# Voiceover Studio

Voiceover Studio is a local voiceover tool. It builds into one Go binary. The binary starts an HTTP server and serves its pages from `embed.FS`.

The server has projects, a script editor, a teleprompter and browser recording. Later issues add editing and rendering. The parent issue is [#8](https://github.com/Frees0u1/apm-community/issues/8).

## Run

You need Go 1.22 or later and `ffmpeg` (with `ffprobe`) on your `PATH`. The server uses `ffmpeg` to convert each recording. Without `ffmpeg`, the pages work but uploads return an error.

Run this command in this folder:

```sh
go run ./cmd/server
```

Open `http://127.0.0.1:8080`. The start page lists the projects and has a form to make a project.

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
| LLM provider | `llm.provider` | `VOICEOVER_STUDIO_LLM_PROVIDER` | `none` |

Provider names: `none` returns a "not configured" error. `fake` returns fixed output for tests. An unknown name stops the server at start.

## Layout

- `cmd/server`: the entry point.
- `internal/api`: the HTTP handlers and the router.
- `internal/config`: the config loader.
- `internal/provider`: the ASR and LLM interfaces and the factory.
- `internal/store`: the file store for projects and recordings.
- `internal/pipeline`: the conversion to the master WAV file with `ffmpeg`, and `ffprobe` checks.
- `internal/edl`: empty for now.
- `web`: the embedded templates and static files.

## Requirements

The conversion tests need `ffmpeg` and `ffprobe` on your `PATH`. A test skips when one is missing. The CI job installs both.
