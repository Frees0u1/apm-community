# Voiceover Studio

Voiceover Studio is a local voiceover tool. It builds into one Go binary. The binary starts an HTTP server and serves its pages from `embed.FS`.

The server has projects, a script editor, a teleprompter, browser recording, pause detection and a render with playback and download. Later issues add editing. The parent issue is [#8](https://github.com/Frees0u1/apm-community/issues/8).

## Run

You need Go 1.22 or later and `ffmpeg` (with `ffprobe`) on your `PATH`. The server uses `ffmpeg` to convert each recording. Without `ffmpeg`, the pages work but uploads and renders return an error. The MP3 download needs an `ffmpeg` build with the `libmp3lame` encoder (see Render and download).

Run this command in this folder:

```sh
go run ./cmd/server
```

Open `http://127.0.0.1:8080`. The start page lists the projects, has a form to make a project and links to the settings page.

## Run with Docker

You need only a Docker engine, for example [OrbStack](https://orbstack.dev) or Docker Desktop. The image holds the server, `ffmpeg` with `libmp3lame`, `ffprobe` and `whisper-cli`. You need no Go, `ffmpeg` or whisper.cpp on the host.

Run these commands in this folder:

| Task | Command |
|---|---|
| Start (and build) | `docker compose up -d --build` |
| Read the logs | `docker compose logs -f` |
| Stop | `docker compose down` |
| Rebuild after a change | `docker compose up -d --build` |

Open `http://127.0.0.1:8080`. Compose publishes the port on the loopback interface of the host only. Other computers on the network cannot reach it. OrbStack uses the same commands, because it provides the `docker` command.

The server runs as a user that is not root. It listens on `0.0.0.0:8080` inside the container. Level 0 works with no other setup.

**Data.** The named volume `data` holds the data folder (`/data`). The data stays after `docker compose down` and `docker compose up -d`. To remove all projects, recordings and renders, run `docker compose down -v`.

**Level 1 (whisper.cpp).** The image holds no model file.

1. Make the folder `models` in this folder with `mkdir models`. Do this before the first `docker compose up`. If the folder does not exist, a Linux engine makes it as root, and you cannot copy a file into it. Put a model file in the folder, for example `ggml-base.bin`. Compose mounts the folder read-only at `/models`.
2. Make a file named `.env` in this folder with these lines:

```text
VOICEOVER_STUDIO_ASR_PROVIDER=whisper_cpp
VOICEOVER_STUDIO_ASR_MODEL=/models/ggml-base.bin
VOICEOVER_STUDIO_ASR_LANGUAGE=en
```

3. Run `docker compose up -d`. Compose reads `.env` and recreates the container.

Git ignores `models/` and `.env`. The language line is optional. You can set the same values in a mounted `config.local.toml` instead of `.env`.

On an x86-64 host, the `whisper-cli` in the image needs a CPU with AVX2. Without AVX2, level 1 stops on the first transcription. Level 0 does not use `whisper-cli`. On Apple Silicon (arm64) this does not apply.

**Level 2 (LLM).** `compose.yaml` sets `VOICEOVER_STUDIO_LLM_BASE_URL` to `http://host.docker.internal:11434/v1` and maps `host.docker.internal` to the host. Start [Ollama](https://ollama.com) on the host. Open `/settings`. The state must be "可用" (available). OrbStack and Docker Desktop reach services on the host loopback interface. On a plain Linux engine, Ollama must listen on an interface that the Docker bridge can reach. Set `OLLAMA_HOST=0.0.0.0:11434` for Ollama before you start it. That setting also opens Ollama to your network, so limit it with a firewall.

**Optional `config.local.toml`.** Make the file in this folder first. Then remove the `#` from the `config.local.toml` line in `compose.yaml`. Compose mounts the file read-only at `/app/config.local.toml`. Do not mount a file that does not exist: Docker makes a folder in its place and the server stops at start. Environment variables from Compose override this file.

## Page language

All pages, page messages and server messages are in Simplified Chinese. This document stays in English and names each button with its Chinese label. This table gives the English meaning of each label:

| Label | Meaning |
|---|---|
| **保存脚本** | Save script |
| **润色脚本** | Polish script |
| **开始** / **暂停** | Start / Pause (teleprompter) |
| **回到顶部** | Top (teleprompter) |
| **录音** / **停止** | Record / Stop |
| **查找停顿** | Find pauses |
| **审阅** | Review |
| **剪切所选** | Cut selection |
| **接受** / **拒绝** | Accept / Reject |
| **试听前后** | Play around |
| **播放** / **停止** | Play / Stop (preview) |
| **原声** / **处理后** | Source / Cleaned |
| **播放位置** | Play position (the seek bar) |
| **重试** | Retry (after a failed audio load) |
| **正在解码** | Decoding (status while the page decodes the audio) |
| **渲染** | Render |
| **下载 WAV** / **下载 MP3** | Download WAV / Download MP3 |

## Steps on the project page

The project page shows five steps in this order. Each step has one primary button. The primary button is the filled blue button. Other buttons have an outline.

| Step | Name | Primary button | Where |
|---|---|---|---|
| 1 | 脚本 | **保存脚本** | Once for the project |
| 2 | 录音 | **录音** | Once for the project. The teleprompter is in this step, above the record button and the list of recordings. |
| 3 | 检测 | **查找停顿** | In each recording |
| 4 | 审阅 | **审阅** | In each recording |
| 5 | 导出 | **渲染** | In each recording |

## Record

1. Make a project on the start page. Open the project.
2. Write the script. Select **保存脚本**.
3. Use the teleprompter. Select **开始** to scroll the script. Select **暂停** to stop. Set the speed and the font size with the sliders. Select **回到顶部** to go back to the start.
4. Select **录音**. The browser asks for permission to use the microphone. Read the script.
5. Select **停止**. The page uploads the recording. The server converts it. The recording appears in the list with an audio player for the master file.

Chrome and Firefox record webm/opus. Safari records mp4/aac. The server accepts both.

## Find pauses

6. Select **查找停顿** below a recording. The server starts a background job. A progress bar shows the progress.
7. When the job ends, the page shows a summary. The summary gives the number of segments, the seconds removed, the duration before and after, and the number of filler suggestions. A list shows each segment.

The job finds silences in `master.wav` with `ffmpeg` (`silencedetect`). It writes the result as `edl.json` next to the master file. The job never changes `master.wav` or the original.

Each segment of the edit decision list (EDL) has one of these reasons:

| Reason | Action | What the segment is |
|---|---|---|
| `leading-silence` | `cut` | Silence at the start of the recording. |
| `trailing-silence` | `cut` | Silence at the end of the recording. |
| `pause` | `shorten` | A silence of at least `min_pause_ms` inside the recording. The edit keeps `keep_pause_ms` of it. |
| `filler-candidate` | `cut` | A short voiced part (under 0.4 s) between two pauses. It is a suggestion with a confidence of 0.3 or less. The edit does not apply it. |
| `filler` | `cut` | A known filler word (for example "um" or "嗯") in the speech-to-text result. The confidence is 0.9. It is not a suggestion. |
| `false-start` | `cut` | A run of words that belongs to no line of the script. The confidence is 0.5. It is a suggestion. |
| `retake` | `cut` | An earlier reading of a script line that the speaker read again. The last reading stays. The confidence is 0.8. It is not a suggestion. |
| `manual` | `cut` | A cut that a person made in the review. The confidence is 1. It is not a suggestion. |

The `align` package finds the `filler`, `false-start` and `retake` segments. The `Merge` function of the `edl` package adds them to the pause segments. An applied added segment (`filler`, `retake`) wins over each segment that it overlaps. A suggestion (`false-start`) never removes an applied segment: `Merge` clips it around the applied parts. With `asr.provider = "whisper_cpp"`, the pause job also runs this step (level 1, see below).

Only one job runs for each recording. A second start returns the job that runs. The server runs at most two jobs at the same time. A job stops after 10 minutes.

The server has these routes for pauses:

| Route | Use |
|---|---|
| `POST /projects/{id}/recordings/{rid}/pauses` | Start the job, or get the job that runs. |
| `GET /projects/{id}/recordings/{rid}/pauses/events` | Server-sent events: `progress`, then `done` or `error`. A late client gets the current state first. |
| `GET /projects/{id}/recordings/{rid}/edl.json` | The stored EDL. |
| `GET /projects/{id}/recordings/{rid}/transcript.json` | The stored transcript: `{"units": [{"text", "start", "end"}], "text": "..."}`. The times are seconds in the source. The route answers 404 when the file is missing, when the ID is malformed, or when the file holds no units. The 404 body is `{"error", "reason"}`. `reason` is the fixed `asr_skipped` or `asr_error` text of the last detection, or an empty string. |
| `POST /projects/{id}/recordings/{rid}/transcript/replace` | Replaces a run of transcript units with the units of a text. Body: `{"start": 1, "end": 4, "text": "...", "all": false}`. `start` and `end` are zero-based unit indices, and `end` is exclusive. Both are required. `all` is optional. `old` is optional: it is the joined text that the client saw for these units. Reply: the new `transcript.json`, with status 200. Errors: 400 for a bad body, an unknown field, a missing `start` or `end`, a range that is empty or outside the units, or a `text` with no units; 404 when no transcript or no units exist (the body is `{"error", "reason"}`, as for `transcript.json`); 409 while a pause detection runs for the recording, or when `old` is set and differs from the joined text of the units now at `start` to `end` (the file stays unchanged in both cases); 413 for a body over 4 KiB; 500 when the file cannot be written. |
| `POST /projects/{id}/recordings/{rid}/edl/decision` | Store the review decision of one segment. The JSON body is `{"index", "start", "end", "decision"}`. All four fields are required. `decision` is `accepted` or `rejected`. `start` and `end` must equal the `start` and `end` of the segment at `index`. |
| `POST /projects/{id}/recordings/{rid}/edl/cut` | Add a manual cut. The JSON body is `{"start", "end", "snap"}`. `start` and `end` are required. The numbers are seconds in the source, with `0 <= start < end <= source_duration`. `snap` is optional (see "Snap to silence"). |
| `POST /projects/{id}/recordings/{rid}/edl/restore` | Put the audio in a range back. The JSON body is the same as for `edl/cut`. Each segment that overlaps the range is split. The parts outside the range keep their decision. The part inside the range stays in the EDL with the decision `rejected`, and the render does not apply it. A `shorten` part inside the range stays a `shorten` part with the same `keep`, so a later accept takes out the middle only. When that part is not longer than `keep`, it becomes a cut. The server drops a `shorten` part outside the range when its length is at or below `keep`. A range with no segment changes nothing. The reply is the new EDL. The checks and the statuses (400, 404, 409, 413, 422) are the same as for `edl/cut`. |

## Review the EDL

Each segment has an optional `decision`: `accepted` or `rejected`. A segment with no decision was not reviewed. The render uses this rule:

- An `accepted` segment is applied, also when it is a suggestion.
- A `rejected` segment is never applied, also when it is not a suggestion.
- A segment with no decision is applied when it is not a suggestion.

The review routes return the new EDL as JSON. They have these replies:

| Status | Cause |
|---|---|
| 400 | The body is not valid JSON, has an unknown field, lacks a required field, or has an unknown `decision`. For a cut: `start` is not below `end`, or the range is outside `0` to `source_duration`. |
| 404 | The recording or `edl.json` does not exist. |
| 409 | A pause detection runs for the recording. For `decision`: `index`, `start` and `end` do not match a segment. Load the EDL again and retry. |
| 413 | The body is larger than 4 KiB. |
| 422 | The stored EDL is not valid. |
| 500 | `snap` is true and the server cannot read `master.wav` as 48 kHz mono 16-bit audio. |

A manual cut uses `Merge`. It wins over each segment that it overlaps and trims that segment to the parts outside the cut. A trimmed part keeps its `decision`. The indexes of the segments can change after a cut, so send the `start` and `end` with each decision. A review has no way to clear a decision. A new detection replaces `edl.json` and removes all decisions and manual cuts.

The server changes `edl.json` under one lock for each recording. The detection job saves its result under the same lock.

### Snap to silence

`edl/cut` and `edl/restore` accept the optional boolean field `snap`. Without it, or with `false`, the server stores the times of the request unchanged. The waveform drag does not send `snap`, so its times stay exact.

With `snap` set to `true`, the server moves each edge to a quieter point:

1. It divides the time near the edge into frames of 10 ms, counted from the edge.
2. It measures the energy of each frame in `master.wav`. The server reads only the part of the file inside the window.
3. It moves the edge to the frame with the lowest energy. When two frames have the same energy, it uses the frame nearest the edge.

An edge moves at most `review.snap_window_ms` in each direction. For `edl/restore`, `start` moves only earlier and `end` moves only later, so a snapped restore never gets smaller than the request. An edge also stays inside the recording. If `transcript.json` has units, an edge stays between the midpoints of the unit before it and the unit after it, so it does not move into a word. If the snapped `start` is not below the snapped `end`, the server keeps both original edges.

### Review on the page

Each recording on the project page has a review panel. To use it:

1. Select **查找停顿** and wait for the result. The panel opens when the detection ends.
2. To open the panel later, select **审阅**. The page loads the audio only then, so a page with many recordings stays fast. The panel shows the progress of the load as a percent. When the server sends no `Content-Length`, it shows the bytes read. Then it shows 正在解码 (decoding). Then the waveform appears. The page makes one request for the audio (the `preview` route) and uses it for the waveform and for the preview. If the load or the decode fails, the panel shows a message and the button **重试**. Select **重试** to load again. If the recording has no `edl.json`, the panel shows a hint and no regions. The step 5 hint (see "Render and download") shows the same state.
3. Read the colors. Each segment is a region on the waveform and a row in the list below it:

| Color | Meaning |
|---|---|
| Red | Cut. The render applies it. |
| Orange | Shortened pause. The render shortens the pause. |
| Purple | Suggestion with no decision. The render keeps the audio. |
| Gray | Rejected. The render keeps the audio. |
| Green | Manual cut. |

An accepted segment has the color of its action.

4. Select **接受** or **拒绝** in a row. The page sends the `index`, `start`, `end` and `decision` of the segment, as it read them from the last EDL reply.
5. To cut a range, drag on the waveform. Then select **剪切所选**. The page sends the `start` and `end` of the range as a manual cut. A new drag replaces the old selection. You cannot drag or resize an existing region.

The panel has a section **识别文本** (the transcript) under the preview controls:

- The section shows the text that the speech stage recognized. Each unit is a button. A unit that is inside an applied cut has a strike-through. A unit counts as cut when its midpoint is inside an interval that the EDL removes. This is the rule of `Removed` in the `edl` package. A rejected segment, and a suggestion with no decision, are not applied. The marks change after each decision and each manual cut.
- A click on a unit moves the preview to the start of that unit. This works in 原声 and in 处理后.
- A unit inside a suggestion that has no decision has a dotted underline in the suggestion color. A unit that an applied cut covers shows only the strike-through.
- On a desktop, you select a run of adjacent units in one of two ways. Drag from one unit to another. Or click one unit, then hold Shift and click another unit. The range runs from the start of the first unit to the end of the last unit. The selected units have a blue background. A click with no drag and no Shift key only moves the preview and selects nothing.
- With a selection, an action bar shows the time range and five buttons:
  - **删除所选** sends `edl/cut` with `{start, end, snap: true}`. The Delete key and the Backspace key do the same while the focus is in the transcript.
  - **恢复所选** sends `edl/restore` with `{start, end, snap: true}`.
  - **试听所选** plays the range with 1 s before it and 1 s after it, in the current mode (原声 or 处理后).
  - **改字** opens the field to correct the text of the selection (see "改字" below).
  - **取消** clears the selection.
- On a phone, one hand does the whole edit. The page uses no hover, no drag and no native text selection:
  - A tap on a unit moves the preview to that unit.
  - A long press (about 400 ms) on a unit starts a selection at that unit. The tap that follows does not move the preview.
  - While a selection exists, a tap on another unit sets the other end. A tap on a unit inside the selection moves the nearer end.
  - **取消**, or a tap outside the transcript, clears the selection.
  - A vertical scroll never makes or changes a selection. A move of more than 10 px cancels the long press.
  - A touch selection opens a small menu at the selection. The menu has 删除, 恢复, 试听, 改字, 取消 and the time range.
  - The menu is part of the page (`position: absolute` in the transcript box). It does not depend on the browser toolbar or the viewport.
  - The menu goes to the first of these places that is on the screen and covers no unit: above the first selected unit, below the last selected unit, above the transcript text box, below the transcript text box. So a tap on a unit never hits a menu button. The menu follows the selection when the page or the text scrolls.
  - A tap on another unit extends the selection and moves the menu. Each menu button is at least 44x44 CSS px.
  - The action group in the page flow (删除所选, 恢复所选, 试听所选, 改字, 取消) shows under 识别文本 on every screen while a selection exists. A screen reader announces this group. The menu has `aria-hidden="true"` and its buttons are out of the tab order. A mouse selection opens no menu.
  - At 40rem or less, the transcript text is 18 px or larger.
  - The page sets `navigator.audioSession.type` to `playback` where the browser has it (iOS 17 and later), so the preview plays when the silent switch is on. On an older iOS version, the silent switch mutes the Web Audio preview. Turn the switch off, or raise the volume with the switch off.
- The two edit buttons use the same request path as the other review buttons. While a request runs, the page ignores a second request, and the selection stays so you can try again. After a reply, the selection clears. The transcript marks, the waveform regions, the segment list and the preview follow the new EDL. A preview that plays starts again from the same point. A transcript edit does not clear a drag selection on the waveform.
- **改字** corrects the text of the selected units. It is in the action bar on a desktop and in the menu on a phone. The button opens one field under the action bar. The field has these parts:
  - A text input that starts with the selected text. The input has the focus when the field opens.
  - The check box **所有相同文字**. When it is on, the server also replaces every other run of units that has the same text, and it adds the pair to the project glossary.
  - **保存** and **取消**, and a line for error messages.
  - **保存** sends `POST transcript/replace` with `{start, end, text, all, old}`. `start` and `end` are the unit indices that the server uses (`end` is exclusive). The page keeps these indices because it does not show units that have no text. `old` is the text that the page showed for the selected units. After status 200, the page draws the new transcript from the reply, the selection clears and the field closes. The cut marks stay, because a replacement does not change the EDL. **用作脚本** then uses the new text. While a request runs, a second **保存** does nothing.
  - After status 400, 404, 409 or 413, or a network error, the field stays open. It shows the message and keeps the text that you typed. Status 409 means that the transcript changed after the page read it. Close the field, and select the text again.
  - **取消**, the Escape key, a new selection or a cleared selection closes the field. **取消** and Escape change nothing: the selection stays, and on a phone its menu comes back.
  - The page joins the text for `old` with the same rule as `JoinText` on the server: no space between two units when each side is a Han, Hiragana, Katakana or Hangul character, or punctuation outside ASCII.
  - On a phone (40rem or less), the field has `position: fixed` at the bottom of `window.visualViewport`. The page places it again when the visual viewport resizes or scrolls, so the iOS keyboard does not cover it. A browser with no `visualViewport` keeps the field in the page flow. The input text is 16 px or larger, so iOS does not zoom, and each control is at least 44 px high. The field is not inside the `aria-hidden` menu, so a screen reader announces it. A manual check on an iPhone covers the real keyboard.
  - A replacement changes `transcript.json` only. It adds no new pause or filler detection.
- The button **用作脚本** stores the transcript text as the script. It reads the script box on the page, so it also sees edits that are not saved. When the script box is empty, the button saves the transcript at once. When the box is not empty, the button asks first: "用识别文本替换当前脚本?". The button is disabled while no transcript exists.
- When the speech stage did not run, the section shows the same fixed reason as the detection summary. The reason stays after a page reload.
- The page asks for `transcript.json` only after a detection ends, or when the panel loads an EDL for the first time. A page with no detection makes no request for a transcript. A recording that was detected before this feature has no transcript until the next detection.

After each reply, the panel redraws from the EDL in the reply. When you open the panel after a page reload, it shows the saved decisions and manual cuts.

If the server replies with status 409, the panel shows the message from the server and loads the EDL again. Check the new list, then repeat your action. A 409 means that a detection runs, or that the segment changed. When a new detection ends, the panel loads the new EDL. The new EDL has no decisions and no manual cuts.

### Preview the result

The review panel plays the cleaned result at once. It needs no render and makes no request for a change.

1. Select **播放**. The audio is already in memory, because the page loaded and decoded it when you opened the panel. Play, seek, decision and cut make no request.
2. Select **原声** or **处理后** to switch between the original and the cleaned audio. The play position stays at the same point of the speech. The page maps the position with the same rules as the render. The time above the seek bar shows the current time and the total time of the current mode: the source length in 原声 and the cleaned length in 处理后.
3. To move the position, use the seek bar (**播放位置**) or click on the waveform. The seek bar works with the keyboard: use the arrow keys. A click on the waveform at the source time `t` moves the position to `t` in 原声 and to the matching output time in 处理后. A drag on the waveform does not seek. It selects a range for **剪切所选**. A vertical line (the playhead) on the waveform shows the source position in both modes.
4. Select **试听前后** in a row to hear 2 s before and 2 s after that segment, in the current mode. The window stops at the start and end of the audio.
5. Accept, reject or cut a segment while the preview plays. The preview starts again from the same point with the new cuts.

The preview uses the same rule as the render to choose the removed parts. A rejected segment stays in the audio. A suggestion with no decision stays in the audio. Each cut has a short linear fade out and fade in. Its length is `render.crossfade_ms`. The render crosses the two sides of a cut, so the preview is close to the render but not identical. Use the real render for the final check.

The decoded audio stays in memory as 32-bit float for each channel, at the sample rate of the browser. A 10-minute mono recording at 48 kHz uses about 115 MB. For long recordings, close the tab when you finish, or open the preview of fewer recordings at one time.

## Level 1: speech-to-text with whisper.cpp

Level 0 finds pauses only. Level 1 also finds filler words, and, with a script, false starts and retakes. It needs the [whisper.cpp](https://github.com/ggml-org/whisper.cpp) command line tool. A script is optional. To set it up:

1. Install whisper.cpp. The server calls the `whisper-cli` command by default. Older builds name it `main`: set `asr.binary` for them.
2. Download a model file, for example `ggml-base.bin`, with the script `models/download-ggml-model.sh` of whisper.cpp. A model for one language (`ggml-base.en.bin`) is faster for English.
3. Install `ffmpeg`. The server needs it already.
4. Put these lines in `config.local.toml`:

```toml
[asr]
provider = "whisper_cpp"
model = "/path/to/ggml-base.bin"
language = "en"
```

If `asr.provider` is `whisper_cpp` and `asr.model` is empty, the server stops at start.

**Chinese speech.** Whisper often removes filler words from its text. A prompt that contains filler words makes it keep them. Use a model for more than one language (not a `.en` model). Put these lines in `config.local.toml`:

```toml
[asr]
provider = "whisper_cpp"
model = "/path/to/ggml-base.bin"
language = "zh"
prompt = "嗯，那个，我们今天就是来聊一下这个话题。呃，其实啊，额，这个事情很简单。"

[pauses]
min_pause_ms = 500
keep_pause_ms = 250
```

The pause values `500` and `250` suit Chinese speech. The defaults in `config.toml` do not change.

**Without a script.** The speech stage runs also when the project has no script. The job then finds filler words only. It makes no `false-start` segment, no `retake` segment and no `missing_lines`. The fillers 嗯, 呃 and 额 are applied cuts. The fillers 啊, 那个 and 就是 are suggestions (`suggestion: true`, lower confidence), because each one is often a real word. You decide on each suggestion before the render applies it.

**Filler list.** The default fillers are `um`, `umm`, `uh`, `uhh`, `er`, `erm`, `ah`, `hmm`, `hm`, `mm`, `mmm`, `uhm`, `嗯`, `呃`, `啊`, `额`, `那个` and `就是`. A filler of more than one character can span adjacent units. Whisper gives Chinese speech as one unit for each character, so `那` and `个` together match `那个`. The segment goes from the start of the first unit to the end of the last unit.

Then select **查找停顿**. The job runs in two stages. The first half of the progress bar is the pause stage. The second half is the speech stage. The speech stage works like this:

1. `ffmpeg` converts `master.wav` to a temporary 16 kHz mono WAV file.
2. `whisper-cli` runs with `-oj -ml 1`: JSON output, one token for each segment. The option `-sow` is not used, because it splits only on spaces and Chinese speech would come back as one segment. The server joins the tokens into timed units and reads the times from the JSON. A token with a leading space starts a new unit. A Chinese, Japanese or Korean token also starts a new unit. A letter or digit after a Chinese, Japanese or Korean character starts a new unit, so `用Python` gives two units. Any other token continues the current unit, so `demo` and `.` give `demo.`. Whisper can split one UTF-8 character over two or more segments. The server joins these segments first and then applies the rules to the whole character. A unit spans from its first segment to its last. The server drops bytes that never form a valid character. A marker such as `[BLANK_AUDIO]` or `(music)` is dropped, also when whisper writes it as several tokens.
3. The `align` package compares the words with the script. `Merge` adds the `filler`, `false-start` and `retake` segments to the pause segments. The script lines that the speaker did not read go to `missing_lines` in `edl.json`. With no script, the package returns the `filler` segments only.

The temporary files are in a temporary folder. The server removes the folder when the stage ends. Both programs run without a shell and without stdin.

Each detection also writes `transcript.json` next to `edl.json`, under the same lock. After a successful speech stage, the file holds the recognized units and the joined text. The `JoinText` function of the `align` package joins two units with no space when they meet at Chinese, Japanese or Korean text. It joins other units with one space. After a skipped or failed speech stage, the file holds no units and the same fixed reason text as the summary. A new detection always replaces the file, so an old transcript never stays next to a new EDL. If the job cannot write the file, it logs the error and removes the old file. The job result stays `done`.

The route `transcript/replace` edits `transcript.json` and no other file. It takes the same lock as a detection, so it cannot write old data over a new transcript. `edl.json`, the cuts and `master.wav` stay unchanged, and the route does not look for new pauses or fillers.

- **Split.** `provider.SplitText` splits `text` into units with the rules that the whisper provider uses for its tokens. White space separates units. Each Chinese, Japanese or Korean character is its own unit. A letter or a digit after such a character starts a new unit. Other characters, such as punctuation, join the current unit. So `OK哈尔滨2024年` gives `OK`, `哈`, `尔`, `滨`, `2024` and `年`.
- **Time.** The new units share the time range from the start of the first old unit to the end of the last old unit. Each unit gets a part of the range in proportion to its character count. The first start and the last end equal the old values. Each start equals the end of the unit before it. If the old range has zero length, all new units get that one instant.
- **`all`.** With `"all": true`, the route also replaces every other run of the same number of units whose joined text equals the joined text of the old run. It scans the original units from left to right. A run is not changed if it overlaps the selected run or an earlier match. Each matched run gets its own time range. A run whose units already equal the new units stays as it is. The route does not match the units that it makes. Runs are matched by unit count, because the same text gives the same units. The route also adds the pair of the old and the new text to the glossary of the project (see "Glossary").
- **Stale request.** The indices name units of the transcript that the client read earlier. A replacement that changes the number of units moves every later index. So a client sends `old`, the joined text of the units it selected. The route compares it with the stored units under the lock. If they differ, the route answers 409 and changes nothing, and the client must read the transcript again. Without `old`, the route does no check.
- **Write.** The route writes the file directly. If the write fails, the route answers 500 and the old file stays.

### Glossary

Each project has a glossary: a list of pairs (old text, new text). It is the `glossary` list in `project.json`. The project page shows it in the block **词表**, with a **删除** button for each pair.

- **Add.** A replacement with `"all": true` adds the pair after it saves the transcript. A replacement without `all` adds nothing. The old text is the joined text of the replaced units. The new text is the joined text of the new units. The server removes white space at the ends of both texts. It stores no pair that has an empty text, or that has the same old and new text. It skips an exact duplicate. A pair with the same old text as an earlier pair replaces that pair at the same place in the list. Any other pair goes to the end. If the server cannot store the pair, it writes the error to the log. The reply of the replacement stays 200, because the transcript is saved already.
- **Apply.** Each new speech stage applies the pairs to the recognized units, in list order. A pair replaces every run of units whose joined text equals the old text. It scans from left to right, and the runs do not overlap. This is the same match as `all`. A pair sees the result of the pairs before it. So the pairs A to B and then B to C turn A into C. The pairs B to C and then A to B turn A into B. Only `transcript.json` gets the pairs. The glossary does not apply to a transcript that already exists.
- **`edl.json`.** The EDL, the fillers and the retakes come from the raw words of the recognizer. The server does not align again and does not look for fillers again after it applies the glossary. So `edl.json` is the same with or without a glossary.
- **Hints for whisper.cpp.** The speech stage gives the new texts of the pairs to the recognizer as hints. The `whisper_cpp` provider builds the `--prompt` option from `asr.prompt` first, and then the hints, in list order. Empty and repeated hints are left out, and a separator goes between the texts. The `none` and `fake` providers ignore the hints.
- **Budget.** The prompt has at most 224 bytes of UTF-8 (`maxPromptBytes` in `internal/provider/whisper.go`). whisper.cpp keeps only the last half of its text context of the prompt: 224 tokens for the standard models. A longer prompt loses its start, and the start is `asr.prompt`. Each token covers at least one byte, so 224 bytes are at most 224 tokens, also for rare characters that take 3 or 4 tokens each. A Chinese character has 3 bytes, so the budget holds about 70 Chinese characters. The server stops before the first hint that does not fit. It does not skip it to add a later hint. If `asr.prompt` alone has 224 bytes or more, the server adds no hint. It never cuts `asr.prompt`.
- **Remove.** `POST /projects/{id}/glossary/remove` has the JSON body `{"old": "...", "new": "..."}` and removes that exact pair. It answers 200 with `{"glossary": [...]}`, the list after the removal. If the pair is not in the list, the route answers 200 and changes nothing. It answers 400 for a body that is not valid JSON or that has an unknown field, 404 for an unknown project, and 413 for a body over 4 KiB.

The job does not run the speech stage when `asr.provider` is `none` or when no provider is configured. The job also skips it when it cannot read the project. In each case the summary has an `asr_skipped` text that gives the reason, and the page shows it. If the speech stage fails, the job keeps the pause result and the summary has an `asr_error` text. The details go to the server log only.

The summary also gives `by_reason` (the number of segments for each reason) and `missing_lines`. The page shows both, and `asr_skipped` and `asr_error`.

The command line flags follow whisper.cpp 1.7 (`whisper-cli`). A newer version can change the flags or the JSON. The unit tests read stored output in this format (`internal/provider/testdata/whisper_en.json`, `whisper_en_split.json` and `whisper_zh.json`). The Chinese file reproduces the byte layout of a split character: it is not a capture from a real run. CI downloads no model. To test the real tool on your machine:

```sh
VOICEOVER_STUDIO_ASR_MODEL=/path/to/ggml-base.bin \
VOICEOVER_STUDIO_ASR_SAMPLE=/path/to/speech.wav \
go -C demos/voiceover-studio test ./internal/provider -run TestWhisperIntegration -v
```

The test is skipped when `VOICEOVER_STUDIO_ASR_MODEL` or `VOICEOVER_STUDIO_ASR_SAMPLE` is not set.

## Render and download

8. Select **查找停顿** first. The render needs the `edl.json` file. While a recording has no `edl.json`, the step 5 area shows the hint "请先查找停顿。" next to **渲染**. The page asks the server for `edl.json` when it loads, so the hint is correct before you open the review panel. The hint disappears when a detection ends or when the page loads an EDL. If the request fails, the hint stays visible.
9. Select **渲染** below the recording. The button is disabled and a busy text shows while the server works.
10. When the render ends, the page shows an audio player, the duration before and after the cuts, and the links **下载 WAV** and **下载 MP3**. The two links look like buttons.

The server renders `master.wav` with `ffmpeg`:

1. It keeps the parts of the source that the EDL does not remove. It applies the segments that the rule in "Review the EDL" selects. A suggestion with no `accepted` decision (for example a filler candidate) stays in the audio.
2. It joins the kept parts with a short crossfade at each cut. The length is `render.crossfade_ms`. A kept part that is shorter than twice the crossfade joins with a plain cut, because `ffmpeg` cannot crossfade it.
3. It normalizes the loudness to `render.target_lufs` with one `loudnorm` pass. The true peak limit is -1.5 dB.
4. It writes a 48 kHz mono 16-bit WAV file. It encodes the WAV file as an MP3 file (192 kbit/s).

Each crossfade overlaps the two parts, so the result is shorter than the sum of the kept parts by one crossfade for each join that uses a crossfade. The duration "After" on the page includes this difference, so it matches the length of the audio file.

Each render is one version. Its ID (`render_id`) is the first 16 hexadecimal characters of a SHA-256 hash over these items: the bytes of `master.wav`, the kept intervals, the render settings and a render format number. A second request with the same key returns the stored render and does not start `ffmpeg`. A change to the EDL or to a render setting gives a new version. The old versions stay on disk. The server never deletes them.

Two requests with the same key at the same time start one render. The server runs at most two different renders at the same time. A third request gets status 503. A render stops after 10 minutes. A failed render leaves no folder behind.

The MP3 file needs the `libmp3lame` encoder. To check your build, run `ffmpeg -encoders` and look for `libmp3lame`. Without the encoder, the render fails with a message that names `libmp3lame`.

The server has these routes for the render:

| Route | Use |
|---|---|
| `POST /projects/{id}/recordings/{rid}/render` | Render, or get the stored render. The reply is an HTML fragment. It has status 409 when `edl.json` is missing, 422 when the EDL is not valid or removes the whole recording, and 503 when `ffmpeg` is missing or the server is full. |
| `GET /api/projects/{id}/renders/{render_id}/download?format=wav\|mp3` | Download one file. The reply has `Content-Disposition: attachment`. The file name is `<project-name>-<render_id>.wav` or `.mp3`. The route answers a `Range` request with status 206. Another `format` value gives status 400. An unknown ID gives status 404. |
| `GET /api/projects/{id}/renders/{render_id}/stream` | The WAV file without `attachment`, for the audio player. It supports `Range` too. |

## Data folder

The server keeps all data as files in the data directory (`data_dir`, default `data`):

```text
<data_dir>/projects/<id>/project.json
<data_dir>/projects/<id>/recordings/<rid>/original.webm (or .mp4, .ogg)
<data_dir>/projects/<id>/recordings/<rid>/master.wav
<data_dir>/projects/<id>/recordings/<rid>/preview.flac (after the upload or the first preview request)
<data_dir>/projects/<id>/recordings/<rid>/edl.json (after pause detection)
<data_dir>/projects/<id>/recordings/<rid>/transcript.json (after pause detection)
<data_dir>/projects/<id>/renders/<render_id>/render.json (after a render)
<data_dir>/projects/<id>/renders/<render_id>/audio.wav
<data_dir>/projects/<id>/renders/<render_id>/audio.mp3
```

- `project.json` holds the name, the script, the list of recordings and the glossary. A file with no `glossary` key loads with an empty glossary.
- `original.*` is the upload without changes.
- `master.wav` is the converted file: 48 kHz, mono, 16-bit PCM.
- `preview.flac` is a lossless FLAC copy of `master.wav`. It has the same sample rate, channels and sample count. The server makes it with `ffmpeg` after the upload. For a recording that has no preview, the first request makes it. Requests for one recording make it once only. The route is `GET /projects/{id}/recordings/{rid}/preview`. It answers 404 for an unknown recording. When `ffmpeg` is missing or the encode fails, the route sends `master.wav` with `Content-Type: audio/wav` and `Cache-Control: no-store`, and never answers 5xx. After a failed encode, the server does not try again for that recording for 30 seconds. An encode does not stop when the request that started it ends. The server removes a temporary file that a crash left. `master.wav` and the preview send `Cache-Control: private, max-age=31536000, immutable`, because the server never changes them.
- `edl.json` is the edit decision list. It holds the source duration, the detection settings and the segments. All times are seconds in the source. The optional list `missing_lines` holds the script lines that the speaker did not read. Each entry has the line `index` (from 0) and the `text`. Each segment can have a `decision` (see "Review the EDL"). A new detection replaces the file.
- `transcript.json` holds the recognized units (`text`, `start`, `end`, in seconds in the source) and the joined `text`. After a detection without recognized text, it holds `units: []` and one of `asr_skipped` or `asr_error`. A new detection replaces the file.
- `render.json` holds the render settings, the source and output durations, the creation time and the recording that made the render first.
- `audio.wav` and `audio.mp3` are the rendered files. The server writes a render into a temporary folder and renames the folder when it is complete, so a half-written render is never visible.
- Each `<id>`, `<rid>` and `<render_id>` is 16 lowercase hexadecimal characters. The server refuses other values.

## Check

```sh
go vet ./...
go test ./...
```

From the repository root, add `-C demos/voiceover-studio` after `go`. For example: `go -C demos/voiceover-studio test ./...`.

## Browser check of the main flow

The check drives Chromium through the main flow of the pages. It is a Python tool in `e2e/`. It is a member of the uv workspace of the repository.

Run a browser check for each change to `web/`, `internal/api/` or `e2e/`.

Prerequisites:

- Go, to build the server.
- ffmpeg and ffprobe, as for the server.
- Chromium and WebKit for Playwright 1.61. The phone step runs in both. If they are not on the machine, run `uv run playwright install chromium webkit`. In a fresh Linux environment, add `--with-deps`.

Run it from the repository root:

```sh
uv sync --all-packages
uv run voiceover-e2e
```

Options: `--out <folder>` sets the output folder. `--headed` shows the browser window.

What the command does:

1. It builds `./cmd/server` into a temporary folder.
2. It starts the server on a free loopback port. The temporary folder is the working directory, so `config.local.toml` is not read. The data folder is temporary. The ASR and LLM providers are `fake`. No Ollama and no whisper.cpp model are needed.
3. It runs these steps and prints `ok <step>` for each one: make a project, save the script and reload, record, find pauses (查找停顿), review (审阅) with one accept, one reject and one manual cut, play (播放) in 原声 and 处理后, seek in both modes (the seek bar with a set value and with the arrow key, and a waveform click, each checked against the time from the stored EDL, with the total time and the playhead) and a check that the page made exactly one audio request, load error and retry (the check blocks the `preview` route, sees the message and **重试**, then loads the audio with **重试**), transcript (识别文本: the fake ASR text, a unit click, the cut marks and 用作脚本 with the replace question accepted), transcript selection at 1280 px (a plain click selects nothing, a click and a shift-click select both units, 取消, 试听所选 (the preview starts and the selection stays), 删除所选, a mouse drag with 恢复所选, the Delete key, and the Delete key twice with a click on 接受 while the cut runs, each checked against the stored EDL and the marks), transcript replace at 1280 px and in the phone steps (改字 check: the field opens with the selected text and the focus, 取消 changes nothing, 保存 on a stale panel gets 409 and the field stays open with the message and the text, 保存 sends `{start: 0, end: 1, text: "hi", all: false, old: "hello"}`, and the panel text, `transcript.json` and the script after 用作脚本 and a reload show the new text, with the cut mark of the next unit kept on the desktop. Then the step puts `hello` back with **所有相同文字** on and checks that `all` is `true`. The expected 409 is the only answer of 400 or more that the check allows), transcript replace with an empty unit (a route gives the page a transcript with an empty unit before `hello` and CJK units that hold "——", and answers the replace request. The check reads each request body: `start` and `end` are the server indices, and `old` is joined as the server joins it), transcript selection on a phone, once in Chromium and once in WebKit (a new browser context at 390 px with a touch screen and no mouse: a tap seeks, a long press selects one unit, a tap sets the other end, a tap inside the selection, 取消, a swipe that selects nothing, a tap outside the transcript with and without a click, the menu at the selection that is visible, inside the screen, not `position: fixed` and not over the selected units, menu buttons of 44x44 px or more, one action group that a screen reader announces, the text at 18 px or more, 删除 in the menu and 恢复所选 in the page-flow group checked against the stored EDL and the marks, and a check that no pointer event is a mouse event). The same phone steps then do the 改字 check below through the menu, with the field fixed inside `visualViewport`, also after the viewport shrinks to 480 px high, and with input text of 16 px or more and buttons of 44x44 px or more. WebKit has no DevTools protocol, so there the long press and the swipe are synthetic pointer events with `pointerType: "touch"`. A manual check on an iPhone covers real input, and render (渲染) with a check of the WAV and MP3 links. At 390 px wide, each screenshot step also checks that the page does not scroll sideways and that the seek bar is at least 8rem wide.
4. It stops the server and deletes the temporary folders. This also happens after a failure and after Ctrl-C.

The command stops at the first broken step. It prints `FAIL <step>: <reason>` and exits with code 1. These events fail a step:

- a console error or an uncaught page error,
- a failed request, or an answer with status 400 or higher, for a request that the page makes,
- a step that does not reach its expected state in its time limit.

One answer is allowed: `edl.json` answers 404 before the first pause detection. The review panel uses this answer as "no pauses found yet". The transcript panel asks for `transcript.json` only after an EDL exists, so the flow makes no request that answers 404 for the transcript, and the check allows none.

Test audio: the command makes a 7 s WAV file with ffmpeg at run time. It holds a 440 Hz tone that is on for 1.5 s and off for 1.5 s, so it has two silences longer than `min_pause_ms`. It holds no voice. No audio file is in git. This is the filter:

```sh
ffmpeg -f lavfi -i "sine=frequency=440:duration=7,volume='lt(mod(t,3),1.5)':eval=frame" -ar 48000 -ac 1 -c:a pcm_s16le tones.wav
```

Recording: Chromium records this file with its fake microphone. If the fake microphone gives no recording, the command sends the same audio (as WebM) to `POST /projects/{id}/recordings`. It prints a `note:` line that says which path it used.

Output: the folder `e2e-out/` in this folder (git ignores it) holds `summary.md` and the screenshots `project-*.png`, `review-*.png`, `transcript-*.png` (also `transcript-select-*.png`) and `render-*.png`, each at 1280 px and at 390 px width. The phone step adds `transcript-phone-select-390.png`, `transcript-phone-cut-390.png` and `transcript-phone-restore-390.png`. The desktop replace step adds `transcript-replace-1280.png`, and the phone step adds `transcript-phone-replace-390.png`. The WebKit run adds the same names with `-webkit` before `.png`. They are page screenshots, so they show the menu. The command prints each path.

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
| whisper.cpp command | `asr.binary` | `VOICEOVER_STUDIO_ASR_BINARY` | `whisper-cli` |
| whisper.cpp model file | `asr.model` | `VOICEOVER_STUDIO_ASR_MODEL` | empty (required for `whisper_cpp`) |
| Speech language | `asr.language` | `VOICEOVER_STUDIO_ASR_LANGUAGE` | empty (automatic) |
| Recognizer prompt | `asr.prompt` | `VOICEOVER_STUDIO_ASR_PROMPT` | empty |
| LLM provider | `llm.provider` | `VOICEOVER_STUDIO_LLM_PROVIDER` | `openai_compatible` |
| LLM base URL | `llm.base_url` | `VOICEOVER_STUDIO_LLM_BASE_URL` | `http://127.0.0.1:11434/v1` |
| LLM model | `llm.model` | `VOICEOVER_STUDIO_LLM_MODEL` | `qwen2.5:7b` |
| LLM timeout | `llm.timeout` | `VOICEOVER_STUDIO_LLM_TIMEOUT` | `60s` |
| Model for one task | `[llm.models]` table, task name to model | none | empty |
| Shortest pause (ms) | `pauses.min_pause_ms` | `VOICEOVER_STUDIO_PAUSES_MIN_PAUSE_MS` | `700` |
| Pause length kept (ms) | `pauses.keep_pause_ms` | `VOICEOVER_STUDIO_PAUSES_KEEP_PAUSE_MS` | `300` |
| Silence level (dB) | `pauses.threshold_db` | `VOICEOVER_STUDIO_PAUSES_THRESHOLD_DB` | `-40` |
| Crossfade at each cut (ms) | `render.crossfade_ms` | `VOICEOVER_STUDIO_RENDER_CROSSFADE_MS` | `20` |
| Loudness target (LUFS) | `render.target_lufs` | `VOICEOVER_STUDIO_RENDER_TARGET_LUFS` | `-16` |
| Snap window (ms) | `review.snap_window_ms` | `VOICEOVER_STUDIO_REVIEW_SNAP_WINDOW_MS` | `120` |

The pause settings must follow these rules. Otherwise the server stops at start. `min_pause_ms` and `keep_pause_ms` are above 0, and `keep_pause_ms` is below `min_pause_ms`. `threshold_db` is below 0 and not below -120.

The render settings must follow these rules. Otherwise the server stops at start. `crossfade_ms` is from 10 to 30. `target_lufs` is from -70 to -5.

The review setting must follow this rule. Otherwise the server stops at start. `snap_window_ms` is from 0 to 500. The value 0 turns snapping off.

Provider names: `none` returns a "not configured" error. `fake` returns fixed output for tests. `whisper_cpp` (ASR only) runs the whisper.cpp command line tool. `openai_compatible` (LLM only) calls an OpenAI-compatible chat API. An unknown name stops the server at start.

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

Open `http://127.0.0.1:8080/settings`. The page shows the providers, the `base_url` and the connection state of the LLM server. If the server answers, the page lists its models. If the server does not answer, the page shows "不可用" (not available).

The page asks `GET {root}/api/tags` first. `{root}` is `base_url` without the `/v1` ending. If that call fails, the page asks `GET {base_url}/models`. The server probes only when you open the page. The start page never probes.

## Level 2: LLM with Ollama

Level 2 uses a language model. To run it with Ollama:

1. Install [Ollama](https://ollama.com) and start it. It listens on `127.0.0.1:11434`.
2. Pull the model: `ollama pull qwen2.5:7b`.
3. Start the server. Open `/settings`. The state must be "可用" (available).

To run the integration test against a real server, set the variables and run the test. Without `VOICEOVER_STUDIO_LLM_BASE_URL`, the test is skipped. CI skips it.

```sh
VOICEOVER_STUDIO_LLM_BASE_URL=http://127.0.0.1:11434/v1 VOICEOVER_STUDIO_LLM_MODEL=qwen2.5:7b go test ./internal/provider -run Integration -v
```

## Script polish

Script polish asks the LLM to improve the saved script. Only the server calls the LLM.

1. Write the script and select **保存脚本**. Polish uses the saved script, not the text that you have not saved.
2. Select **润色脚本**. The page shows the original script and the polished script side by side.
3. Select **接受** to replace the stored script with the polished script. The editor shows the new text. Select **拒绝** to close the panel. **拒绝** sends no request, and the stored script stays the same.

The prompt is in `prompts/polish.md`. The binary embeds it. To use another model for polish, set `polish` in the `[llm.models]` table (see Configuration).

If the LLM gives an invalid answer twice, or the server does not answer, the page shows a short error. The stored script does not change. The error text never shows the server address.

The page checks the LLM server after it loads. If no server answers, or `llm.provider` is `none`, the **润色脚本** button is disabled. The recording features work as before.

## Layout

- `cmd/server`: the entry point.
- `internal/api`: the HTTP handlers and the router.
- `internal/config`: the config loader.
- `internal/provider`: the ASR and LLM interfaces and the factory.
- `internal/store`: the file store for projects and recordings.
- `internal/pipeline`: the conversion to the master WAV file with `ffmpeg`, `ffprobe` checks, pause detection and the render (`render.go`: filter graph, WAV render and MP3 encoder).
- `internal/edl`: the EDL model, its validation, `Merge` and the time map between the source and the edited result.
- `internal/align`: the comparison of timed speech-to-text words with the script. It finds readings, filler words, false starts, retakes and missing lines.
- `prompts`: the embedded prompt files of the LLM tasks.
- `web`: the embedded templates and static files. `web/static/vendor/wavesurfer` holds wavesurfer.js 7.12.12 and its regions plugin. They are the unchanged upstream builds. The license is BSD-3-Clause (the `LICENSE` file is in the same folder). The `VERSION` file names the version. `web/static/vendor/htmx` holds htmx 2.0.11, the unchanged upstream build. The license is 0BSD (the `LICENSE` file is in the same folder). The `VERSION` file names the version. The pages load no file from a CDN. Each form that uses htmx also works without JavaScript. A plain form post gets a 303 redirect to the project page. An htmx post gets an HTML fragment.

## Requirements

The conversion, detection and render tests need `ffmpeg` and `ffprobe` on your `PATH`. A test skips when one is missing. The MP3 tests also need `libmp3lame` and skip without it. The CI job installs `ffmpeg` and `ffprobe`.
