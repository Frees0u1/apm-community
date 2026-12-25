# Voiceover Studio

Voiceover Studio is a local voiceover tool. It builds into one Go binary. The binary starts an HTTP server and serves its pages from `embed.FS`.

The server has projects, a script editor, a teleprompter, browser recording and pause detection. Later issues add editing and rendering. The parent issue is [#8](https://github.com/Frees0u1/apm-community/issues/8).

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

## Find pauses

6. Select **Find pauses** below a recording. The server starts a background job. A progress bar shows the progress.
7. When the job ends, the page shows a summary. The summary gives the number of segments, the seconds removed, the duration before and after, and the number of filler suggestions. A list shows each segment.

The job finds silences in `master.wav` with `ffmpeg` (`silencedetect`). It writes the result as `edl.json` next to the master file. The job never changes `master.wav` or the original.

Each segment of the edit decision list (EDL) has one of these reasons:

| Reason | Action | What the segment is |
|---|---|---|
| `leading-silence` | `cut` | Silence at the start of the recording. |
| `trailing-silence` | `cut` | Silence at the end of the recording. |
| `pause` | `shorten` | A silence of at least `min_pause_ms` inside the recording. The edit keeps `keep_pause_ms` of it. |
| `filler-candidate` | `cut` | A short voiced part (under 0.4 s) between two pauses. It is a suggestion with a confidence of 0.3 or less. The edit does not apply it. |

Only one job runs for each recording. A second start returns the job that runs. The server runs at most two jobs at the same time. A job stops after 10 minutes.

The server has these routes for pauses:

| Route | Use |
|---|---|
| `POST /projects/{id}/recordings/{rid}/pauses` | Start the job, or get the job that runs. |
| `GET /projects/{id}/recordings/{rid}/pauses/events` | Server-sent events: `progress`, then `done` or `error`. A late client gets the current state first. |
| `GET /projects/{id}/recordings/{rid}/edl.json` | The stored EDL. |

## Data folder

The server keeps all data as files in the data directory (`data_dir`, default `data`):

```text
<data_dir>/projects/<id>/project.json
<data_dir>/projects/<id>/recordings/<rid>/original.webm (or .mp4, .ogg)
<data_dir>/projects/<id>/recordings/<rid>/master.wav
<data_dir>/projects/<id>/recordings/<rid>/edl.json (after pause detection)
```

- `project.json` holds the name, the script and the list of recordings.
- `original.*` is the upload without changes.
- `master.wav` is the converted file: 48 kHz, mono, 16-bit PCM.
- `edl.json` is the edit decision list. It holds the source duration, the detection settings and the segments. All times are seconds in the source. A new detection replaces the file.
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
| Shortest pause (ms) | `pauses.min_pause_ms` | `VOICEOVER_STUDIO_PAUSES_MIN_PAUSE_MS` | `700` |
| Pause length kept (ms) | `pauses.keep_pause_ms` | `VOICEOVER_STUDIO_PAUSES_KEEP_PAUSE_MS` | `300` |
| Silence level (dB) | `pauses.threshold_db` | `VOICEOVER_STUDIO_PAUSES_THRESHOLD_DB` | `-40` |

The pause settings must follow these rules. Otherwise the server stops at start. `min_pause_ms` and `keep_pause_ms` are above 0, and `keep_pause_ms` is below `min_pause_ms`. `threshold_db` is below 0 and not below -120.

Provider names: `none` returns a "not configured" error. `fake` returns fixed output for tests. An unknown name stops the server at start.

## Layout

- `cmd/server`: the entry point.
- `internal/api`: the HTTP handlers and the router.
- `internal/config`: the config loader.
- `internal/provider`: the ASR and LLM interfaces and the factory.
- `internal/store`: the file store for projects and recordings.
- `internal/pipeline`: the conversion to the master WAV file with `ffmpeg`, `ffprobe` checks and pause detection.
- `internal/edl`: the EDL model, its validation and the time map between the source and the edited result.
- `web`: the embedded templates and static files.

## Requirements

The conversion and detection tests need `ffmpeg` and `ffprobe` on your `PATH`. A test skips when one is missing. The CI job installs both.
