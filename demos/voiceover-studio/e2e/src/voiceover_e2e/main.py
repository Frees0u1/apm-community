"""Drive Chromium through the main flow of Voiceover Studio.

The check builds the server, starts it on a free loopback port with a temporary data
directory and the fake ASR and LLM providers, and runs the steps in order. It stops at
the first broken step, prints `FAIL <step>: <reason>` and exits with code 1. It writes
screenshots and summary.md into --out.

    uv run voiceover-e2e [--out DIR] [--headed]
"""

from __future__ import annotations

import argparse
import re
import signal
import sys
import time
from collections.abc import Callable
from pathlib import Path

from playwright.sync_api import Page, Playwright, expect, sync_playwright
from playwright.sync_api import TimeoutError as PlaywrightTimeoutError

from voiceover_e2e.server import make_audio, module_dir, running_studio, work_dir

WIDE = 1280
NARROW = 390
# The gap between the selection menu and the selected units: MENU_GAP in transcript.js.
MENU_GAP = 6
GAP_SLACK = 3
SHORT_MS = 15_000
RECORD_MS = 40_000
DETECT_MS = 90_000
RENDER_MS = 120_000

SCRIPT = "大家好,欢迎来到这一期。\n今天我们检查配音工作室的主流程。\n谢谢收听。"

# edl.json answers 404 until the first pause detection. The review panel treats that
# as "no pauses found yet", so it is the one expected 4xx of the flow.
EDL_URL = re.compile(r"/recordings/[^/]+/edl\.json$")

POS_JS = """() => {
  const t = document.querySelector(".review .preview-pos").textContent;
  const m = /^(\\d+):(\\d+\\.\\d+)/.exec(t);
  return m ? Number(m[1]) * 60 + Number(m[2]) : -1;
}"""


# The total time in .preview-pos: the number after the slash.
TOTAL_JS = """() => {
  const t = document.querySelector(".review .preview-pos").textContent;
  const m = /\\/ (\\d+):(\\d+\\.\\d+)$/.exec(t);
  return m ? Number(m[1]) * 60 + Number(m[2]) : -1;
}"""

# The playhead position in percent of the waveform width, or -1 when it is hidden.
PLAYHEAD_JS = """() => {
  const h = document.querySelector(".review .review-playhead");
  return h && !h.hidden ? parseFloat(h.style.left) : -1;
}"""

# The two routes that carry the audio of a recording. The page loads one of them, once.
AUDIO_URL = re.compile(r"/recordings/[^/]+/(preview|master\.wav)(\?|$)")
PREVIEW_URL = re.compile(r"/recordings/[^/]+/preview(\?|$)")


class StepError(Exception):
    pass


def applied_cut(s: dict) -> tuple[float, float] | None:
    """The interval that one EDL segment takes out, as edl.Removed has it."""
    if s.get("decision") == "rejected" or (not s.get("decision") and s.get("suggestion")):
        return None
    if s["action"] == "cut":
        return s["start"], s["end"]
    return s["start"] + s["keep"] / 2, s["end"] - s["keep"] / 2


def time_map(edl: dict) -> tuple[list[tuple[float, float]], list[tuple[float, float]]]:
    """Returns the merged cuts and the kept stretches of the EDL, as edl.NewTimeMap has them."""
    total = edl["source_duration"]
    spans = sorted(
        (max(0.0, a), min(total, b))
        for a, b in filter(None, map(applied_cut, edl["segments"]))
        if max(0.0, a) < min(total, b)
    )
    cuts: list[tuple[float, float]] = []
    for a, b in spans:
        if cuts and a <= cuts[-1][1]:
            cuts[-1] = (cuts[-1][0], max(cuts[-1][1], b))
        else:
            cuts.append((a, b))
    kept, at = [], 0.0
    for a, b in cuts:
        if a > at:
            kept.append((at, a))
        at = b
    if at < total:
        kept.append((at, total))
    return cuts, kept


def to_output(cuts: list[tuple[float, float]], t: float) -> float:
    """edl.TimeMap.ToOutput for a time t in a kept stretch: t minus the cuts before it."""
    return t - sum(b - a for a, b in cuts if b <= t)


class Check:
    def __init__(self, pw: Playwright, base: str, out: Path, wav: Path, webm: Path, headed: bool):
        self.pw = pw
        self.headed = headed
        self.base = base
        self.out = out
        self.webm = webm
        self.pid = ""
        self.issues: list[str] = []
        self.rows: list[str] = []
        self.notes: list[str] = []
        self.shots: list[Path] = []
        self.browser = pw.chromium.launch(
            headless=not headed,
            args=[
                "--use-fake-ui-for-media-stream",
                "--use-fake-device-for-media-stream",
                f"--use-file-for-fake-audio-capture={wav}",
                "--autoplay-policy=no-user-gesture-required",
            ],
        )
        self.context = self.browser.new_context(
            viewport={"width": WIDE, "height": 900},
            permissions=["microphone"],
            base_url=base,
        )
        self.page: Page = self.context.new_page()
        self.page.set_default_timeout(SHORT_MS)
        self.page.on("console", self._console)
        self.page.on("pageerror", lambda e: self.issues.append(f"page error: {e}"))
        self.page.on("requestfailed", self._failed)
        self.page.on("response", self._response)
        # The audio requests since the last load of the page. The page must make one.
        self.audio_requests: list[str] = []
        self.tolerate_preview_failure = False
        self.page.on("request", self._request)
        self.page.on("framenavigated", self._navigated)

    def _request(self, req) -> None:
        if AUDIO_URL.search(req.url):
            self.audio_requests.append(req.url)

    def _navigated(self, frame) -> None:
        if frame == self.page.main_frame:
            self.audio_requests.clear()

    def close(self) -> None:
        self.browser.close()

    # Page problems. Any one of them fails the step that is running.
    def _console(self, msg) -> None:
        if msg.type != "error":
            return
        # Chromium logs a failed load as a console error. The expected 404 below is one.
        if "404" in msg.text and EDL_URL.search(msg.location.get("url", "")):
            return
        if (
            self.expect_conflict
            and "409" in msg.text
            and msg.location.get("url", "").endswith("/transcript/replace")
        ):
            return
        # The retry step blocks the preview route on purpose.
        if self.tolerate_preview_failure and PREVIEW_URL.search(msg.location.get("url", "")):
            return
        self.issues.append(f"console error: {msg.text}")

    def _failed(self, req) -> None:
        reason = req.failure or ""
        if self.tolerate_preview_failure and PREVIEW_URL.search(req.url):
            return
        if "ERR_ABORTED" in reason:  # the page cancelled it, for example on a reload
            return
        self.issues.append(f"request failed: {req.url} ({reason})")

    # A step sets this while it sends a replace request for a stale panel on purpose.
    expect_conflict = False

    def _response(self, resp) -> None:
        if resp.status == 404 and EDL_URL.search(resp.url):
            return
        if self.expect_conflict and resp.status == 409 and resp.url.endswith("/transcript/replace"):
            return
        if resp.status >= 400 and not resp.url.endswith("/favicon.ico"):
            self.issues.append(f"request answered {resp.status}: {resp.url}")

    def step(self, name: str, fn: Callable[[], None]) -> None:
        start = time.monotonic()
        before = len(self.issues)
        try:
            fn()
            if len(self.issues) > before:
                raise StepError(self.issues[before])
        except Exception as e:
            reason = " ".join(str(e).split())
            if len(self.issues) > before and not isinstance(e, StepError):
                reason += f" (first page problem: {self.issues[before]})"
            self.rows.append(f"| {name} | FAIL | {reason} | {time.monotonic() - start:.1f} s |")
            raise StepError(f"{name}: {reason}") from e
        print(f"ok {name}", flush=True)
        self.rows.append(f"| {name} | ok | | {time.monotonic() - start:.1f} s |")

    # Steps
    def make_project(self) -> None:
        p = self.page
        p.goto("/")
        p.locator('form[action="/projects"] input[name=name]').fill("e2e check")
        p.locator('form[action="/projects"] button[type=submit]').click()
        p.wait_for_url(re.compile(r"/projects/[^/]+$"))
        self.pid = p.url.rsplit("/", 1)[1]
        expect(p.locator("#script")).to_be_visible()

    def save_script(self) -> None:
        p = self.page
        p.locator("#script").fill(SCRIPT)
        p.get_by_role("button", name="保存脚本").click()
        expect(p.locator("#script-status")).not_to_be_empty()
        p.reload()
        got = p.locator("#script").input_value()
        if got != SCRIPT:
            raise StepError(f"the script did not stay after the reload: got {got!r}")

    def record_with_microphone(self) -> str:
        """Record with the fake microphone. Returns "" on success, else the reason it failed."""
        p = self.page
        button = p.locator("#rec-toggle")
        button.click()
        try:
            # The fake file is 7 s long. Record past 7 s so both silences are inside.
            p.wait_for_function(
                """() => document.querySelector("#rec-toggle").dataset.state === "error" ||
                  /正在录音 0:0[89]/.test(document.querySelector("#rec-status").textContent)""",
                timeout=RECORD_MS,
            )
            if button.get_attribute("data-state") != "error":
                button.click()
                p.wait_for_function(
                    """() => document.querySelector("#rec-toggle").dataset.state === "error" ||
                      document.querySelectorAll("#recordings .rec-item").length > 0""",
                )
        except PlaywrightTimeoutError:
            return "the recording did not start or did not finish in time"
        if button.get_attribute("data-state") == "error":
            return (p.locator("#rec-status").text_content() or "").strip()
        return ""

    def record(self) -> None:
        """Use the fake microphone. If it gives no recording, upload the same audio."""
        p = self.page
        reason = self.record_with_microphone()
        if not reason:
            print("note: recorded with the Chromium fake microphone", flush=True)
            self.notes.append("Recording path: Chromium fake microphone.")
        else:
            print(
                f"note: no recording from the fake microphone ({reason}); using the upload",
                flush=True,
            )
            self.notes.append(
                "Recording path: upload fallback (the fake microphone gave no recording)."
            )
            resp = self.context.request.post(
                f"{self.base}/projects/{self.pid}/recordings",
                multipart={
                    "audio": {
                        "name": "take.webm",
                        "mimeType": "audio/webm",
                        "buffer": self.webm.read_bytes(),
                    }
                },
            )
            if resp.status != 200:
                raise StepError(f"upload fallback: POST recordings answered {resp.status}")
            p.reload()
            expect(p.locator(".pauses-btn").first).to_be_visible()
        self.shot("project")

    def find_pauses(self) -> None:
        p = self.page
        p.locator(".pauses-btn").first.click()
        p.wait_for_function(
            """() => {
              const r = document.querySelector(".pauses-result");
              const s = document.querySelector(".pauses-status");
              return (r && !r.hidden && r.textContent.includes("共 ")) ||
                (s && s.dataset.state === "error");
            }""",
            timeout=DETECT_MS,
        )
        text = p.locator(".pauses-result").first.text_content() or ""
        m = re.search(r"共 (\d+) 段", text)
        if not m:
            status = (p.locator(".pauses-status").first.text_content() or "").strip()
            raise StepError(f"no summary of the pauses; the status says {status!r}")
        if int(m.group(1)) < 1:
            raise StepError("the summary shows 0 segments; the test audio has two silences")

    def transcript(self) -> None:
        """The panel shows the fake ASR text. A unit click moves the preview. 用作脚本 works."""
        p = self.page
        root = p.locator(".review").first
        units = root.locator(".transcript-unit")
        expect(units).to_have_count(2)
        text = (root.locator(".transcript-text").text_content() or "").strip()
        if text != "hello world":
            raise StepError(f"the transcript shows {text!r}, not 'hello world'")
        expect(root.locator(".transcript-use")).to_be_enabled()
        # A click on a unit moves the preview to its start, in source mode.
        root.locator('.preview-mode[data-mode="source"]').click()
        for index, want in ((0, 0.0), (1, 0.6)):
            units.nth(index).click()
            try:
                p.wait_for_function(f"w => Math.abs(({POS_JS})() - w) < 0.05", arg=want)
            except PlaywrightTimeoutError as e:
                raise StepError(
                    f"the click on unit {index} did not move the preview to {want} s "
                    f"(at {p.evaluate(POS_JS)} s)"
                ) from e
        self.transcript_marks(root, units)
        self.shot("transcript", ".transcript")
        # 用作脚本 asks first, because the script is not empty.
        messages: list[str] = []

        def answer(dialog) -> None:
            messages.append(dialog.message)
            dialog.accept()

        p.once("dialog", answer)
        root.locator(".transcript-use").click()
        expect(p.locator("#script-status")).not_to_be_empty()
        if messages != ["用识别文本替换当前脚本?"]:
            raise StepError(f"the replace question was {messages!r}")
        p.reload()
        got = p.locator("#script").input_value()
        if got != "hello world":
            raise StepError(f"the script did not become the transcript after the reload: {got!r}")

    def transcript_marks(self, root, units) -> None:
        """The cut marks follow the EDL when the EDL changes.

        The expected marks come from the stored EDL with the rule of edl.Removed: a unit
        is cut when its midpoint is inside an applied cut. The fake ASR gives hello
        0.0-0.5 and world 0.6-1.0. The step makes the first word lose its mark (it
        rejects each segment that covers it), then gain it again (a manual cut), and
        waits on the class of that word after each change. A panel that never redraws
        its marks fails here.
        """
        mark = re.compile(r"transcript-cut")
        mids = (0.25, 0.8)

        def segments() -> list[dict]:
            url = self.base + root.get_attribute("data-edl")
            return self.context.request.get(url).json()["segments"]

        def covering(mid: float) -> list[tuple[int, dict]]:
            found = []
            for i, s in enumerate(segments()):
                iv = applied_cut(s)
                if iv and iv[0] <= mid < iv[1]:
                    found.append((i, s))
            return found

        def expected() -> list[bool]:
            return [bool(covering(m)) for m in mids]

        def reload_panel() -> None:
            root.locator(".review-open").click()

        def post(url_attr: str, data: dict, what: str) -> None:
            resp = self.context.request.post(self.base + root.get_attribute(url_attr), data=data)
            if resp.status != 200:
                raise StepError(f"{what} answered {resp.status}")

        # Start: the marks equal the stored EDL.
        want = expected()
        for unit, w in zip((units.nth(0), units.nth(1)), want, strict=True):
            (expect(unit).to_have_class if w else expect(unit).not_to_have_class)(mark)
        # Reject each applied segment that covers the first word. Indexes change after
        # each change, so read the EDL again each time.
        for _ in range(10):
            hit = covering(mids[0])
            if not hit:
                break
            i, s = hit[0]
            post(
                "data-decision",
                {"index": i, "start": s["start"], "end": s["end"], "decision": "rejected"},
                "the reject over the first word",
            )
        if covering(mids[0]):
            raise StepError("the first word is still inside an applied cut after the rejects")
        reload_panel()
        expect(units.nth(0)).not_to_have_class(mark)
        # Cut over the first word only. The mark comes back.
        post("data-cut", {"start": 0.1, "end": 0.4}, "the cut over the first word")
        want = expected()
        if not want[0]:
            raise StepError("the stored EDL does not cut the first word after the manual cut")
        reload_panel()
        expect(units.nth(0)).to_have_class(mark)
        for unit, w in zip((units.nth(0), units.nth(1)), expected(), strict=True):
            (expect(unit).to_have_class if w else expect(unit).not_to_have_class)(mark)

    def transcript_select(self) -> None:
        """At 1280 px the user selects units, deletes them and restores them.

        The fake ASR gives hello 0.0-0.5 and world 0.6-1.0. The server snaps the edges
        to silence, so the step checks the stored EDL by the midpoint of each unit, as
        transcript_marks does, and never by an exact time. The step runs after the
        reload of the step before, so it opens the panel again.
        """
        p = self.page
        p.set_viewport_size({"width": WIDE, "height": 900})
        root = p.locator(".review").first
        root.locator(".review-open").click()
        units = root.locator(".transcript-unit")
        expect(units).to_have_count(2)
        bar = root.locator(".transcript-actions")
        selected = re.compile(r"transcript-selected")
        cut = re.compile(r"transcript-cut")
        mids = (0.25, 0.8)
        # Start from a known state: the preview is in source mode, at the first unit.
        root.locator('.preview-mode[data-mode="source"]').click()

        def segments() -> list[dict]:
            return self.context.request.get(self.base + root.get_attribute("data-edl")).json()[
                "segments"
            ]

        def covered() -> list[bool]:
            return [
                any((iv := applied_cut(s)) and iv[0] <= m < iv[1] for s in segments()) for m in mids
            ]

        def select_with_shift() -> None:
            units.nth(0).click()
            units.nth(1).click(modifiers=["Shift"])

        def select_with_drag() -> None:
            a = units.nth(0).bounding_box()
            b = units.nth(1).bounding_box()
            p.mouse.move(a["x"] + a["width"] / 2, a["y"] + a["height"] / 2)
            p.mouse.down()
            p.mouse.move(b["x"] + b["width"] / 2, b["y"] + b["height"] / 2, steps=8)
            p.mouse.up()

        def both_selected() -> None:
            for i in (0, 1):
                expect(units.nth(i)).to_have_class(selected)
            expect(bar).to_be_visible()

        def nothing_selected() -> None:
            for i in (0, 1):
                expect(units.nth(i)).not_to_have_class(selected)
            expect(bar).to_be_hidden()

        def check_cut(want: bool, what: str) -> None:
            for i in (0, 1):
                unit = expect(units.nth(i))
                (unit.to_have_class if want else unit.not_to_have_class)(cut)
            got = covered()
            if got != [want, want]:
                raise StepError(f"{what}: the stored EDL covers the units as {got}, want {want}")

        def restore_all(what: str) -> None:
            select_with_drag()
            both_selected()
            root.locator(".transcript-restore-selected").click()
            nothing_selected()
            check_cut(False, what)

        # A plain click still moves the preview, and it selects nothing.
        units.nth(1).click()
        p.wait_for_function(f"w => Math.abs(({POS_JS})() - w) < 0.05", arg=0.6)
        nothing_selected()

        # A click and a shift-click select both units. 取消 clears the selection.
        select_with_shift()
        both_selected()
        root.locator(".transcript-cancel").click()
        nothing_selected()

        # 试听所选 starts the preview, and it keeps the selection.
        select_with_shift()
        both_selected()
        root.locator(".transcript-audition-selected").click()
        expect(root.locator(".preview-play")).to_have_text("停止")
        both_selected()
        expect(root.locator(".preview-play")).to_have_text("播放", timeout=10000)
        root.locator(".transcript-cancel").click()
        nothing_selected()

        # 删除所选 cuts both units.
        select_with_shift()
        both_selected()
        self.shot("transcript-select", ".transcript")
        root.locator(".transcript-cut-selected").click()
        nothing_selected()
        check_cut(True, "删除所选")
        if not any(s.get("reason") == "manual" and applied_cut(s) for s in segments()):
            raise StepError("删除所选 left no applied manual cut in the stored EDL")

        # A mouse drag selects both units, and 恢复所选 restores them.
        restore_all("恢复所选 after a drag")
        if not any(s.get("decision") == "rejected" for s in segments()):
            raise StepError("恢复所选 left no rejected part in the stored EDL")

        # The Delete key does 删除所选 while the transcript has the focus.
        select_with_shift()
        both_selected()
        p.keyboard.press("Delete")
        nothing_selected()
        check_cut(True, "the Delete key")
        restore_all("恢复所选 after the Delete key")

        # A second request while the cut runs must not end the first one. In one task
        # the page gets the Delete key twice, then a click on 接受 in the segment list.
        # The cut is still in flight, so review.js drops the click and sends a result
        # for it at once. The selection must clear after the result of the cut.
        select_with_shift()
        both_selected()
        p.evaluate(
            """() => {
                const text = document.querySelector(".review .transcript-text");
                for (let i = 0; i < 2; i++) {
                    text.dispatchEvent(new KeyboardEvent("keydown", {
                        key: "Delete", bubbles: true, cancelable: true }));
                }
                document.querySelector(".review .review-accept").click();
            }"""
        )
        nothing_selected()
        check_cut(True, "the Delete key twice with a click on 接受")
        restore_all("恢复所选 after the double Delete key")

    def transcript_replace(self) -> None:
        """At 1280 px the user selects a unit and corrects its text with 改字."""
        p = self.page
        p.set_viewport_size({"width": WIDE, "height": 900})
        root = p.locator(".review").first
        units = root.locator(".transcript-unit")
        bar = root.locator(".transcript-actions")

        def open_field() -> None:
            if bar.is_visible():
                root.locator(".transcript-cancel").click()
                expect(bar).to_be_hidden()
            units.nth(0).click()
            units.nth(0).click(modifiers=["Shift"])
            expect(bar).to_be_visible()
            root.locator(".transcript-replace-selected").click()

        def shot() -> None:
            # The field is in the page flow at this width, so the box of .transcript holds it.
            p.wait_for_timeout(300)  # the field fades in
            path = self.out / f"transcript-replace-{WIDE}.png"
            root.locator(".transcript").screenshot(path=path)
            self.shots.append(path)
            print(f"screenshot {path}", flush=True)

        self._replace_flow(p, self.context, root, open_field, shot, tap=False)

    def transcript_replace_index(self) -> None:
        """A transcript with an empty unit: the request names server indices, and old joins like Go.

        The page gets a transcript from a route. It has an empty unit before hello, and
        two CJK units that end and start with the punctuation that Go cjkSide counts
        ("——", U+2014). The panel hides the empty unit, so a shown position is one less
        than the server index. The replace request is answered by the route too, so the
        stored transcript does not change. The step checks the body of each request.
        """
        p = self.page
        p.set_viewport_size({"width": WIDE, "height": 900})
        root = p.locator(".review").first
        units = root.locator(".transcript-unit")
        bar = root.locator(".transcript-actions")
        field = root.locator(".transcript-replace")
        words = [
            ("", 0.0, 0.0),
            ("hello", 0.0, 0.5),
            ("world", 0.6, 1.0),
            ("你好——", 1.1, 1.4),
            ("我们", 1.4, 1.8),
        ]
        fake = {
            "units": [{"text": t, "start": s, "end": e} for t, s, e in words],
            "text": "hello world 你好——我们",
        }
        sent: list[dict] = []

        def transcript(route) -> None:
            route.fulfill(json=fake)

        def replace(route) -> None:
            sent.append(route.request.post_data_json)
            route.fulfill(json=fake)

        p.route("**/transcript.json", transcript)
        p.route("**/transcript/replace", replace)
        try:
            p.reload()
            root.locator(".review-open").click()
            expect(units).to_have_count(4)
            expect(root.locator(".transcript-text")).to_have_text("hello world 你好——我们")

            def select(first: int, last: int) -> None:
                if bar.is_visible():
                    root.locator(".transcript-cancel").click()
                    expect(bar).to_be_hidden()
                units.nth(first).click()
                units.nth(last).click(modifiers=["Shift"])
                root.locator(".transcript-replace-selected").click()
                expect(field).to_be_visible()

            def save(want: dict) -> None:
                before = len(sent)
                root.locator(".transcript-replace-save").click()
                expect(field).to_be_hidden()
                if len(sent) != before + 1 or sent[-1] != want:
                    raise StepError(f"保存 sent {sent[before:]!r}, want {want!r}")

            # The first shown unit is server unit 1.
            select(0, 0)
            save({"start": 1, "end": 2, "text": "hello", "all": False, "old": "hello"})
            # Two CJK units join with no space, also next to the dash.
            select(2, 3)
            expect(field.locator(".transcript-replace-input")).to_have_value("你好——我们")
            save({"start": 3, "end": 5, "text": "你好——我们", "all": False, "old": "你好——我们"})
            # A range over the empty unit's neighbour keeps the space between the words.
            select(0, 1)
            expect(field.locator(".transcript-replace-input")).to_have_value("hello world")
            save({"start": 1, "end": 3, "text": "hello world", "all": False, "old": "hello world"})
        finally:
            p.unroute("**/transcript.json", transcript)
            p.unroute("**/transcript/replace", replace)
        # Leave the panel as the later steps expect it.
        p.reload()
        root.locator(".review-open").click()
        expect(units).to_have_count(2)

    def _replace_flow(self, p: Page, ctx, root, open_field, shot, tap: bool, phone=None) -> None:
        """Replace hello with hi through the field, check the panel, the file and the script.

        The step checks 取消, then a stale panel (the server text changes under an open
        field, so 保存 gets 409 and the field stays open), then a real replacement. At the
        end it puts hello back with the all-places option, so that the later steps see the
        text that the fake ASR gave. open_field opens the field for unit 0 and may be called
        again. shot saves the screenshot with the field open. phone, when set, checks the
        field again after the input has the focus.
        """
        field = root.locator(".transcript-replace")
        box = field.locator(".transcript-replace-input")
        status = field.locator(".transcript-replace-status")
        units = root.locator(".transcript-unit")
        text = root.locator(".transcript-text")
        cut = re.compile(r"transcript-cut")

        def press(locator) -> None:
            locator.tap() if tap else locator.click()

        def stored() -> str:
            return ctx.request.get(self.base + root.get_attribute("data-transcript")).json()["text"]

        def server_replace(word: str) -> None:
            r = ctx.request.post(
                self.base + root.get_attribute("data-replace"),
                data={"start": 0, "end": 1, "text": word},
            )
            if not r.ok:
                raise StepError(f"the direct replace of the first unit answered {r.status}")

        def save() -> dict:
            with p.expect_request(lambda r: r.url.endswith("/transcript/replace")) as info:
                press(field.locator(".transcript-replace-save"))
            return info.value.post_data_json

        def use_script(want: str) -> None:
            p.once("dialog", lambda d: d.accept())
            press(root.locator(".transcript-use"))
            expect(p.locator("#script-status")).not_to_be_empty()
            p.reload()
            got = p.locator("#script").input_value()
            if got != want:
                raise StepError(f"the script after 用作脚本 and a reload is {got!r}, want {want!r}")
            press(root.locator(".review-open"))
            expect(units).to_have_count(2)

        if stored() != "hello world":
            raise StepError(f"the transcript starts as {stored()!r}, not 'hello world'")
        # On a desktop, the unit after the replaced one has a cut mark, and the mark must stay.
        if not tap:
            units.nth(1).click()
            units.nth(1).click(modifiers=["Shift"])
            root.locator(".transcript-cut-selected").click()
            expect(units.nth(1)).to_have_class(cut)

        # The field opens with the selected text and has the focus.
        open_field()
        expect(field).to_be_visible()
        expect(box).to_have_value("hello")
        expect(box).to_be_focused()
        expect(field.locator(".transcript-replace-all")).not_to_be_checked()
        if phone:
            phone(field)

        # 取消 closes the field and changes nothing.
        box.fill("zzz")
        press(field.locator(".transcript-replace-cancel"))
        expect(field).to_be_hidden()
        if stored() != "hello world":
            raise StepError("取消 changed the stored transcript")
        # On a phone the selection stays after 取消, and its menu comes back (#68).
        if tap:
            expect(root.locator(".transcript-menu")).to_be_visible()
            expect(units.nth(0)).to_have_class(re.compile(r"transcript-selected"))

        # A stale panel: the text changes on the server while the field is open.
        open_field()
        expect(box).to_have_value("hello")
        server_replace("yo")
        box.fill("hi")
        self.expect_conflict = True
        try:
            with p.expect_response(lambda r: r.url.endswith("/transcript/replace")) as info:
                press(field.locator(".transcript-replace-save"))
            expect(status).to_be_visible()
        finally:
            self.expect_conflict = False
        if info.value.status != 409:
            raise StepError(f"保存 on a stale panel got {info.value.status}, want 409")
        expect(status).to_be_visible()
        expect(status).not_to_be_empty()
        expect(field).to_be_visible()
        expect(box).to_have_value("hi")
        if stored() != "yo world":
            raise StepError(f"the stale 保存 changed the transcript to {stored()!r}")
        press(field.locator(".transcript-replace-cancel"))
        expect(field).to_be_hidden()
        server_replace("hello")

        # A real replacement. The request holds server indices, and end is exclusive.
        open_field()
        box.fill("hi")
        shot()
        body = save()
        want = {"start": 0, "end": 1, "text": "hi", "all": False, "old": "hello"}
        if body != want:
            raise StepError(f"保存 sent {body!r}, want {want!r}")
        expect(text).to_have_text("hi world")
        expect(field).to_be_hidden()
        expect(units.nth(0)).not_to_have_class(re.compile(r"transcript-selected"))
        if stored() != "hi world":
            raise StepError(f"the stored transcript is {stored()!r}, want 'hi world'")
        if not tap:
            expect(units.nth(1)).to_have_class(cut)
        use_script("hi world")

        # Put hello back with the all-places option, and check that the flag is sent.
        open_field()
        expect(box).to_have_value("hi")
        box.fill("hello")
        press(field.locator(".transcript-replace-all"))
        body = save()
        want = {"start": 0, "end": 1, "text": "hello", "all": True, "old": "hi"}
        if body != want:
            raise StepError(f"保存 with all sent {body!r}, want {want!r}")
        expect(text).to_have_text("hello world")
        if not tap:
            units.nth(1).click()
            units.nth(1).click(modifiers=["Shift"])
            root.locator(".transcript-restore-selected").click()
            expect(units.nth(1)).not_to_have_class(cut)
        use_script("hello world")

    def transcript_phone(self) -> None:
        """The phone edit in Chromium."""
        self._phone(self.browser, "chromium")

    def transcript_phone_webkit(self) -> None:
        """The phone edit in WebKit, the engine of every browser on an iPhone."""
        browser = self.pw.webkit.launch(headless=not self.headed)
        try:
            self._phone(browser, "webkit")
        finally:
            browser.close()

    def _phone(self, browser, engine: str) -> None:
        """At 390 px, in a touch context, the user does the whole edit with taps and long presses.

        The context has a touch screen and no mouse. A listener in the page records the
        type of every pointer event, and the step fails if one is a mouse event. Playwright
        sends a tap as a touch. In Chromium, a long press and a swipe need the raw touch
        events, so they go through the DevTools protocol. WebKit has no DevTools protocol:
        there the step sends pointer events with pointerType "touch" from the page. They are
        synthetic (isTrusted is false), and the page code does not check that. A manual check
        on an iPhone covers real input. The step opens the same project as the desktop
        steps and uses the same page-problem handlers.
        """
        ctx = browser.new_context(
            viewport={"width": NARROW, "height": 844},
            has_touch=True,
            is_mobile=True,
            device_scale_factor=2,
            base_url=self.base,
        )
        try:
            ctx.add_init_script(
                """(() => {
                    window.__pointerTypes = [];
                    for (const type of ["pointerdown", "pointerup"]) {
                        document.addEventListener(type, (e) => window.__pointerTypes.push(
                            e.pointerType), true);
                    }
                })();"""
            )
            p = ctx.new_page()
            p.set_default_timeout(SHORT_MS)
            p.on("console", self._console)
            p.on("pageerror", lambda e: self.issues.append(f"page error: {e}"))
            p.on("requestfailed", self._failed)
            p.on("response", self._response)
            self._phone_edit(ctx, p, engine)
        finally:
            ctx.close()

    def _phone_edit(self, ctx, p: Page, engine: str) -> None:
        p.goto(self.page.url)
        root = p.locator(".review").first
        root.locator(".review-open").tap()
        units = root.locator(".transcript-unit")
        expect(units).to_have_count(2)
        # The action group in the page flow, and the menu at the selection.
        bar = root.locator(".transcript-actions")
        menu = root.locator(".transcript-menu")
        selected = re.compile(r"transcript-selected")
        cut = re.compile(r"transcript-cut")
        mids = (0.25, 0.8)
        root.locator('.preview-mode[data-mode="source"]').tap()
        cdp = ctx.new_cdp_session(p) if engine == "chromium" else None

        def segments() -> list[dict]:
            return ctx.request.get(self.base + root.get_attribute("data-edl")).json()["segments"]

        def covered() -> list[bool]:
            return [
                any((iv := applied_cut(s)) and iv[0] <= m < iv[1] for s in segments()) for m in mids
            ]

        def centre(i: int) -> tuple[float, float]:
            units.nth(i).scroll_into_view_if_needed()
            # The nested text box and the page both scroll. Centre the unit in both, so the
            # point that a synthetic WebKit event uses is on the unit.
            units.nth(i).evaluate("e => e.scrollIntoView({ block: 'center' })")
            p.wait_for_timeout(50)
            b = units.nth(i).bounding_box()
            return b["x"] + b["width"] / 2, b["y"] + b["height"] / 2

        def touch(kind: str, points: list[dict]) -> None:
            cdp.send("Input.dispatchTouchEvent", {"type": kind, "touchPoints": points})

        def pointer(kind: str, i: int, dy: float = 0) -> None:
            # WebKit only: a synthetic pointer event of a finger, sent to unit i at the
            # centre of the unit, moved by dy px.
            units.nth(i).evaluate(
                """(e, [kind, dy]) => {
                    const r = e.getBoundingClientRect();
                    e.dispatchEvent(new PointerEvent(kind, {
                        bubbles: true, cancelable: true, composed: true, pointerType: "touch",
                        pointerId: 7, isPrimary: true, button: 0,
                        buttons: kind === "pointerup" ? 0 : 1,
                        clientX: r.left + r.width / 2, clientY: r.top + r.height / 2 + dy }));
                }""",
                [kind, dy],
            )

        def long_press(i: int) -> None:
            x, y = centre(i)
            if cdp:
                touch("touchStart", [{"x": x, "y": y}])
            else:
                pointer("pointerdown", i)
            # A browser may send a mouse move at an old mouse position after a scroll, while
            # the finger is down. That move must not cancel the long press.
            p.wait_for_timeout(100)
            p.evaluate(
                """() => document.dispatchEvent(new PointerEvent("pointermove", {
                    bubbles: true, pointerType: "mouse", pointerId: 1, clientX: 2, clientY: 2 }))"""
            )
            # The page waits LONG_PRESS_MS (400 ms) before it selects.
            p.wait_for_timeout(600)
            if cdp:
                touch("touchEnd", [])
            else:
                pointer("pointerup", i)

        def swipe(i: int) -> None:
            x, y = centre(i)
            if cdp:
                touch("touchStart", [{"x": x, "y": y}])
            else:
                pointer("pointerdown", i)
            for step in range(1, 7):
                if cdp:
                    touch("touchMove", [{"x": x, "y": y - 8 * step}])
                else:
                    pointer("pointermove", i, -8 * step)
                p.wait_for_timeout(20)
            # The finger stays down longer than a long press. A scroll must not select.
            p.wait_for_timeout(700)
            if cdp:
                touch("touchEnd", [])
            else:
                pointer("pointerup", i, -48)

        def states(*want: bool) -> None:
            for i, w in enumerate(want):
                (
                    expect(units.nth(i)).to_have_class
                    if w
                    else expect(units.nth(i)).not_to_have_class
                )(selected)
            # The page-flow group and the menu show and hide together.
            for group in (bar, menu):
                (expect(group).to_be_visible if any(want) else expect(group).to_be_hidden)()

        def stays_at(want: float, what: str) -> None:
            try:
                p.wait_for_function(f"w => Math.abs(({POS_JS})() - w) < 0.05", arg=want)
            except PlaywrightTimeoutError as e:
                raise StepError(f"{what}: the preview did not stay at {want} s") from e

        def check_cut(want: bool, what: str) -> None:
            for i in (0, 1):
                unit = expect(units.nth(i))
                (unit.to_have_class if want else unit.not_to_have_class)(cut)
            got = covered()
            if got != [want, want]:
                raise StepError(f"{what}: the stored EDL covers the units as {got}, want {want}")

        def shot(name: str) -> None:
            # A page screenshot, not an element one: only the page shows the menu on the text.
            path = self.out / f"{name}-{NARROW}{'' if engine == 'chromium' else '-' + engine}.png"
            p.screenshot(path=path)
            self.shots.append(path)
            print(f"screenshot {path}", flush=True)

        def select_both() -> None:
            long_press(0)
            states(True, False)
            units.nth(1).tap()
            states(True, True)

        # A tap seeks, and it selects nothing.
        units.nth(1).tap()
        stays_at(0.6, "a tap on the second unit")
        states(False, False)

        # A long press selects one unit and does not seek.
        long_press(0)
        states(True, False)
        stays_at(0.6, "a long press")

        # A tap on the other unit sets the other end, and does not seek.
        units.nth(1).tap()
        states(True, True)
        stays_at(0.6, "a tap on the other end")

        # A tap inside the selection keeps it and does not seek.
        units.nth(0).tap()
        states(True, True)
        stays_at(0.6, "a tap inside the selection")

        # The menu is at the selection: inside the screen, not fixed, not over the selected
        # units, and its buttons are easy to hit.
        self._check_menu(p, bar)
        size = p.evaluate(
            "e => parseFloat(getComputedStyle(e).fontSize)", units.nth(0).element_handle()
        )
        if size < 18:
            raise StepError(f"the transcript text is {size}px, under 18px")
        shot("transcript-phone-select")

        # A scroll of the page moves the menu with the selection: it keeps its place
        # next to the units, above or below, still inside the screen.
        # The step fails when the page did not scroll: then the check would prove nothing.
        before = p.evaluate("window.scrollY")
        p.evaluate("window.scrollBy(0, 60)")
        if p.evaluate("window.scrollY") == before:
            p.evaluate("window.scrollBy(0, -60)")
        p.wait_for_timeout(100)
        if p.evaluate("window.scrollY") == before:
            raise StepError("the page did not scroll, so the scroll check proves nothing")
        self._check_menu(p, bar)

        # 取消 in the menu clears the selection.
        menu.locator('[data-act="cancel"]').tap()
        states(False, False)

        # A swipe over the transcript selects nothing.
        swipe(0)
        states(False, False)
        stays_at(0.6, "a swipe")

        # A tap outside the transcript clears the selection.
        long_press(1)
        states(False, True)
        p.touchscreen.tap(4, 4)
        states(False, False)

        # iOS Safari sends no click for a tap on plain text or background. Chromium
        # does, so the step blocks every click that is not on a button for this tap.
        # The selection must clear from the pointer events alone.
        long_press(1)
        states(False, True)
        p.evaluate(
            """() => {
                window.__blockClick = (e) => {
                    if (!e.target.closest("button")) e.stopImmediatePropagation();
                };
                window.addEventListener("click", window.__blockClick, true);
            }"""
        )
        p.touchscreen.tap(4, 4)
        states(False, False)
        p.evaluate("window.removeEventListener('click', window.__blockClick, true)")

        # A tap on a menu button must not leave the focus in the aria-hidden menu.
        # 试听 keeps the selection, so the menu stays open with the focus moved out.
        select_both()
        menu.locator('[data-act="audition"]').tap()
        states(True, True)
        if p.evaluate("!!document.activeElement.closest('[aria-hidden=\"true\"]')"):
            raise StepError("the focus stays in the aria-hidden menu after a tap on 试听")
        menu.locator('[data-act="cancel"]').tap()
        states(False, False)

        # 删除所选 cuts both units.
        select_both()
        menu.locator('[data-act="cut"]').tap()
        states(False, False)
        check_cut(True, "删除 in the menu")
        shot("transcript-phone-cut")

        # 恢复所选 in the page-flow group restores them.
        select_both()
        bar.get_by_role("button", name="恢复所选").tap()
        states(False, False)
        check_cut(False, "恢复所选")
        shot("transcript-phone-restore")

        # 改字 in the menu opens the field. The field is a separate element, outside the
        # aria-hidden menu, so the focus leaves the menu.
        def open_field() -> None:
            if bar.is_visible():
                bar.locator(".transcript-cancel").tap()
                states(False, False)
            long_press(0)
            states(True, False)
            menu.locator('[data-act="replace"]').tap()

        def field_in_view() -> bool:
            return p.evaluate(
                """() => {
                    const f = document.querySelector(".review .transcript-replace");
                    const r = f.getBoundingClientRect();
                    const v = window.visualViewport;
                    return getComputedStyle(f).position === "fixed"
                        && r.top >= v.offsetTop - 1
                        && r.bottom <= v.offsetTop + v.height + 1
                        && r.left >= v.offsetLeft - 1
                        && r.right <= v.offsetLeft + v.width + 1;
                }"""
            )

        def phone_field(field) -> None:
            if p.evaluate("!!document.activeElement.closest('[aria-hidden=\"true\"]')"):
                raise StepError("the focus stays in the aria-hidden menu after 改字")
            if not field_in_view():
                raise StepError("the 改字 field is not fixed inside the visual viewport")
            size = p.evaluate(
                "e => parseFloat(getComputedStyle(e).fontSize)",
                field.locator(".transcript-replace-input").element_handle(),
            )
            if size < 16:
                raise StepError(f"the 改字 input is {size}px, under 16px, so iOS would zoom")
            for button in field.locator("button").all():
                b = button.bounding_box()
                if b["width"] < 44 or b["height"] < 44:
                    raise StepError(f"a 改字 button is {b['width']}x{b['height']} px, under 44x44")
            # A keyboard shrinks the visual viewport. A test browser shows no keyboard, so the
            # step shrinks the viewport, and the field must follow the new bottom edge.
            p.set_viewport_size({"width": NARROW, "height": 480})
            try:
                p.wait_for_function(
                    """() => {
                        const f = document.querySelector(".review .transcript-replace");
                        const r = f.getBoundingClientRect();
                        const v = window.visualViewport;
                        return r.bottom <= v.offsetTop + v.height + 1 && r.bottom > v.height - 80;
                    }"""
                )
            except PlaywrightTimeoutError as e:
                raise StepError("the 改字 field did not follow the shrunken viewport") from e
            if not field_in_view():
                raise StepError("the 改字 field is outside the shrunken visual viewport")
            p.set_viewport_size({"width": NARROW, "height": 844})
            p.wait_for_timeout(100)

        self._replace_flow(
            p,
            ctx,
            root,
            open_field,
            lambda: shot("transcript-phone-replace"),
            tap=True,
            phone=phone_field,
        )
        states(False, False)

        # With text around the selection, the menu must not sit on a unit that the user can
        # still tap. The step adds filler units (not part of the transcript data), first
        # before the two real units, then after them. A tap on a filler does nothing.
        def filler(where: str) -> None:
            p.evaluate(
                """(where) => {
                    const t = document.querySelector(".review .transcript-text");
                    const at = where === "before" ? t.firstChild : null;
                    for (let i = 0; i < 80; i++) {
                        const b = document.createElement("button");
                        b.type = "button";
                        b.className = "transcript-unit";
                        b.dataset.filler = "1";
                        b.textContent = "filler" + i;
                        t.insertBefore(b, at);
                        t.insertBefore(document.createTextNode(" "), at);
                    }
                }""",
                where,
            )

        units = root.locator(".transcript-unit:not([data-filler])")
        for where in ("before", "after"):
            filler(where)
            select_both()
            self._check_menu(p, bar, adjacent=where == "before")
            menu.locator('[data-act="cancel"]').tap()
            states(False, False)

        # Every pointer event of the step came from a finger.
        types = set(p.evaluate("window.__pointerTypes"))
        if not types or types - {"touch"}:
            raise StepError(f"the step saw pointer types {sorted(types)}, want only touch")

    def _check_menu(self, p: Page, bar, adjacent: bool = True) -> None:
        """The selection menu and the page-flow action group, while two units are selected.

        The menu covers no unit that shows. With adjacent set, it also touches the
        selection: its bottom edge is MENU_GAP px above the first selected unit, or its
        top edge is MENU_GAP px below the last one. Without it, the menu may sit at the
        edge of the text box, because text above and below the selection leaves no room.
        """
        info = p.evaluate(
            """() => {
                const box = (e) => { const x = e.getBoundingClientRect();
                    return { x: x.left, y: x.top, w: x.width, h: x.height }; };
                const root = document.querySelector(".review");
                const menu = root.querySelector(".transcript-menu");
                const bar = root.querySelector(".transcript-actions");
                const text = root.querySelector(".transcript-text");
                const cut = [...root.querySelectorAll(
                    '.transcript-cut-selected, [data-act="cut"]')];
                return {
                    menu: box(menu),
                    menuPos: getComputedStyle(menu).position,
                    barPos: getComputedStyle(bar).position,
                    bar: box(bar),
                    text: box(text),
                    transcript: box(root.querySelector(".transcript")),
                    selected: [...root.querySelectorAll(".transcript-selected")].map(box),
                    units: [...root.querySelectorAll(".transcript-unit")].map(box),
                    buttons: [...menu.querySelectorAll("button")].map(
                        (e) => ({ label: e.textContent, tab: e.tabIndex, ...box(e) })),
                    range: menu.querySelector(".transcript-range").textContent.trim(),
                    width: window.innerWidth,
                    height: window.innerHeight,
                    menuHidden: !!menu.closest('[aria-hidden="true"]'),
                    announced: cut.filter((e) => !e.closest('[aria-hidden="true"]')).length,
                };
            }"""
        )
        m = info["menu"]
        if info["menuPos"] == "fixed" or info["barPos"] == "fixed":
            raise StepError(f"a fixed action group: menu {info['menuPos']}, bar {info['barPos']}")
        if info["menuPos"] != "absolute":
            raise StepError(f"the menu position is {info['menuPos']}, want absolute")
        if m["x"] < -0.5 or m["x"] + m["w"] > info["width"] + 0.5:
            raise StepError(f"the menu is wider than the screen: x {m['x']}, width {m['w']}")
        if m["y"] < -0.5 or m["y"] + m["h"] > info["height"] + 0.5:
            raise StepError(f"the menu is outside the visible area: y {m['y']}, height {m['h']}")
        t = info["transcript"]
        if m["x"] < t["x"] - 0.5 or m["x"] + m["w"] > t["x"] + t["w"] + 0.5:
            raise StepError("the menu leaves the transcript box sideways")
        # The menu covers no unit that shows: a tap on that unit would hit a menu button.
        text = info["text"]
        for i, s in enumerate(info["units"]):
            # The text box clips a unit. Only the part inside the box shows.
            top = max(s["y"], text["y"])
            bottom = min(s["y"] + s["h"], text["y"] + text["h"])
            if bottom <= top:
                continue
            s = {**s, "y": top, "h": bottom - top}
            apart = (
                m["y"] + m["h"] <= s["y"] + 0.5
                or s["y"] + s["h"] <= m["y"] + 0.5
                or m["x"] + m["w"] <= s["x"] + 0.5
                or s["x"] + s["w"] <= m["x"] + 0.5
            )
            if not apart:
                raise StepError(f"the menu covers the unit {i}: menu {m}, unit {s}, text {text}")
        if adjacent:
            first, last = info["selected"][0], info["selected"][-1]
            gap_above = first["y"] - (m["y"] + m["h"])
            gap_below = m["y"] - (last["y"] + last["h"])
            near_above = abs(gap_above - MENU_GAP) <= GAP_SLACK
            near_below = abs(gap_below - MENU_GAP) <= GAP_SLACK
            if not (near_above or near_below):
                raise StepError(
                    f"the menu is not next to the selection: {gap_above:.1f} px above the "
                    f"first unit, {gap_below:.1f} px below the last, want {MENU_GAP} px"
                )
        if not info["menuHidden"]:
            raise StepError("the menu has no aria-hidden")
        if info["announced"] != 1:
            raise StepError(f"{info['announced']} action groups are announced, want 1")
        labels = [b["label"] for b in info["buttons"]]
        if labels != ["删除", "恢复", "试听", "改字", "取消"]:
            raise StepError(f"the menu buttons are {labels}")
        for b in info["buttons"]:
            if b["w"] < 44 or b["h"] < 44:
                raise StepError(f"the menu button {b['label']} is {b['w']}x{b['h']}, under 44x44")
            if b["tab"] != -1:
                raise StepError(f"the menu button {b['label']} is in the tab order")
        if not info["range"]:
            raise StepError("the menu shows no time range")
        # The group in the page flow is below the text and inside the screen width.
        bar_box = info["bar"]
        if bar_box["y"] < info["text"]["y"] + info["text"]["h"] - 0.5:
            raise StepError("the page-flow action group is not under the transcript text")
        if bar_box["x"] < -0.5 or bar_box["x"] + bar_box["w"] > info["width"] + 0.5:
            raise StepError("the page-flow action group is wider than the screen")
        expect(bar).to_be_visible()
        for label in ("删除所选", "恢复所选", "试听所选", "取消"):
            b = bar.get_by_role("button", name=label).bounding_box()
            if b["width"] < 44 or b["height"] < 44:
                raise StepError(f"the button {label} is {b['width']}x{b['height']}, under 44x44")

    def review(self) -> None:
        p = self.page
        root = p.locator(".review").first
        root.locator(".review-open").click()
        items = root.locator(".review-list li")
        expect(items.first).to_be_visible()
        count = items.count()
        # Segment 0 is accepted and segment 1 is rejected. With one segment, the same
        # one gets both decisions, one after the other.
        reject_at = 1 if count > 1 else 0
        for idx, button, decision in (
            (0, ".review-accept", "accepted"),
            (reject_at, ".review-reject", "rejected"),
        ):
            items.nth(idx).locator(button).click()
            expect(items.nth(idx)).to_have_attribute("data-decision", decision)
        wave = root.locator(".review-wave")
        expect(wave.locator("canvas").first).to_be_visible()
        # A drag that starts on a segment region does not select. Drag in the widest
        # stretch that no segment covers.
        edl = self.context.request.get(self.base + root.get_attribute("data-edl")).json()
        total = edl["source_duration"]
        edges = [0.0]
        for seg in sorted(edl["segments"], key=lambda s: s["start"]):
            edges += [seg["start"], seg["end"]]
        edges.append(total)
        gaps = [(b - a, a, b) for a, b in zip(edges[0::2], edges[1::2], strict=True)]
        width, a, b = max(gaps)
        if width < 0.3:
            raise StepError(f"no free stretch of 0.3 s on the waveform for a manual cut: {gaps}")
        mid, half = (a + b) / 2, min(width / 4, 0.3)
        box = wave.bounding_box()
        y = box["y"] + box["height"] / 2
        p.mouse.move(box["x"] + box["width"] * (mid - half) / total, y)
        p.mouse.down()
        p.mouse.move(box["x"] + box["width"] * (mid + half) / total, y, steps=8)
        p.mouse.up()
        root.locator(".review-cut").click()
        try:
            expect(
                root.locator(".review-list li .review-text", has_text="手动剪切").first
            ).to_be_visible()
        except AssertionError as e:
            status = (root.locator(".review-status").text_content() or "").strip()
            raise StepError(f"no manual cut in the list; the status says {status!r}") from e
        self.shot("review", ".review")

    def play(self) -> None:
        p = self.page
        root = p.locator(".review").first
        status = root.locator(".preview-status")
        for mode in ("source", "cleaned"):
            root.locator(f'.preview-mode[data-mode="{mode}"]').click()
            expect(root.locator(f'.preview-mode[data-mode="{mode}"]')).to_have_attribute(
                "aria-pressed", "true"
            )
            start = p.evaluate(POS_JS)
            root.locator(".preview-play").click()
            try:
                p.wait_for_function(f"from => ({POS_JS})() >= from + 0.3", arg=start)
            except Exception as e:
                msg = (status.text_content() or "").strip()
                raise StepError(
                    f"the play time did not advance in {mode} mode (preview status {msg!r})"
                ) from e
            if status.get_attribute("data-state") == "error":
                raise StepError(
                    f"the preview shows an error in {mode} mode: {status.text_content()}"
                )
            # Stop, so the next mode starts from a known state.
            if (root.locator(".preview-play").text_content() or "").strip() == "停止":
                root.locator(".preview-play").click()

    def seek(self) -> None:
        """Seek bar, keyboard and waveform click in each mode, and one audio request.

        The expected times come from the stored EDL with the rule of edl.TimeMap, the
        same one that transcript_marks uses for the marks.
        """
        p = self.page
        root = p.locator(".review").first
        edl = self.context.request.get(self.base + root.get_attribute("data-edl")).json()
        source = edl["source_duration"]
        cuts, kept = time_map(edl)
        if not cuts:
            raise StepError("the EDL has no applied cut, so 处理后 would equal 原声")
        # A click in the last long kept stretch has cuts before it: the two modes differ.
        long_kept = [k for k in kept if k[1] - k[0] >= 0.3]
        if not long_kept:
            raise StepError(f"no kept stretch of 0.3 s to click in: {kept}")
        a, b = long_kept[-1]
        t = (a + b) / 2
        totals = {"source": source, "cleaned": source - sum(y - x for x, y in cuts)}
        wanted = {"source": t, "cleaned": to_output(cuts, t)}
        wave = root.locator(".review-wave")
        bar = root.locator(".preview-seek")
        for mode in ("source", "cleaned"):
            root.locator(f'.preview-mode[data-mode="{mode}"]').click()
            expect(root.locator(f'.preview-mode[data-mode="{mode}"]')).to_have_attribute(
                "aria-pressed", "true"
            )
            total = totals[mode]
            try:
                p.wait_for_function(f"w => Math.abs(({TOTAL_JS})() - w) < 0.02", arg=total)
            except PlaywrightTimeoutError as e:
                raise StepError(
                    f"the total time in {mode} mode is {p.evaluate(TOTAL_JS)} s, not {total:.2f} s"
                ) from e
            if abs(float(bar.get_attribute("max")) - total) > 0.02:
                raise StepError(f"the seek bar max in {mode} mode is {bar.get_attribute('max')}")
            # The seek bar, with a fill and then with the keyboard.
            target = round(total / 2, 1)
            # Playwright cannot fill a range input. Set the value as a user drag would:
            # one input event, then one change event.
            bar.evaluate(
                """(el, v) => { el.value = v;
                  el.dispatchEvent(new Event("input", { bubbles: true }));
                  el.dispatchEvent(new Event("change", { bubbles: true })); }""",
                str(target),
            )
            self.wait_pos(target, f"the seek bar in {mode} mode")
            bar.focus()
            p.keyboard.press("ArrowRight")
            self.wait_pos(target + 0.1, f"the arrow key on the seek bar in {mode} mode")
            # A click on the waveform at the source time t.
            box = wave.bounding_box()
            p.mouse.click(box["x"] + box["width"] * t / source, box["y"] + box["height"] / 2)
            self.wait_pos(wanted[mode], f"the waveform click at {t:.2f} s in {mode} mode")
            head = p.evaluate(PLAYHEAD_JS)
            if abs(head - 100 * t / source) > 1.0:
                raise StepError(
                    f"the playhead is at {head:.1f} % in {mode} mode, "
                    f"not at {100 * t / source:.1f} % (source time {t:.2f} s)"
                )
            # A drag that comes back to its start is a drag, not a click: no seek.
            x2 = box["x"] + box["width"] * 0.1
            y = box["y"] + box["height"] / 2
            p.mouse.move(x2, y)
            p.mouse.down()
            p.mouse.move(x2 + 40, y, steps=5)
            p.mouse.move(x2, y, steps=5)
            p.mouse.up()
            self.wait_pos(wanted[mode], f"a drag back to its start in {mode} mode (no seek)")
            # A scrub of the seek bar that ends with no change event shows the real
            # position again. Send input only, then end the pointer.
            bar.evaluate(
                """(el) => { el.value = "0";
                  el.dispatchEvent(new Event("input", { bubbles: true })); }"""
            )
            self.wait_pos(0.0, f"the scrub of the seek bar in {mode} mode")
            p.evaluate(
                "() => document.dispatchEvent(new PointerEvent('pointerup', { bubbles: true }))"
            )
            self.wait_pos(wanted[mode], f"the display after a scrub with no change in {mode} mode")
        # One request for the audio, for the waveform and the preview together. Neither
        # the waveform nor the play step above may have made a second one.
        if len(self.audio_requests) != 1:
            raise StepError(
                f"the page made {len(self.audio_requests)} audio requests, not 1: "
                f"{self.audio_requests}"
            )

    def wait_pos(self, want: float, what: str) -> None:
        p = self.page
        try:
            p.wait_for_function(f"w => Math.abs(({POS_JS})() - w) < 0.05", arg=want)
        except PlaywrightTimeoutError as e:
            raise StepError(
                f"{what} did not give {want:.2f} s (the page shows {p.evaluate(POS_JS)} s)"
            ) from e

    def retry(self) -> None:
        """A failed load shows a message and 重试, and 重试 loads the audio."""
        p = self.page
        self.tolerate_preview_failure = True
        try:
            p.route(PREVIEW_URL, lambda route: route.abort())
            p.reload()
            root = p.locator(".review").first
            root.locator(".review-open").click()
            status = root.locator(".preview-status")
            retry = root.locator(".preview-retry")
            expect(retry).to_be_visible()
            if status.get_attribute("data-state") != "error":
                raise StepError("the preview status is not an error after a failed load")
            if not (status.text_content() or "").strip():
                raise StepError("the failed load shows no message")
            p.unroute(PREVIEW_URL)
            self.audio_requests.clear()
        finally:
            self.tolerate_preview_failure = False
        retry.click()
        expect(retry).to_be_hidden()
        expect(root.locator(".review-wave canvas").first).to_be_visible()
        expect(status).to_have_text("")
        if len(self.audio_requests) != 1:
            raise StepError(f"the retry made {len(self.audio_requests)} audio requests, not 1")

    def render(self) -> None:
        p = self.page
        root = p.locator(".render").first
        root.locator(".render-btn").click()
        out = root.locator(".render-out")
        p.wait_for_function(
            """() => { const o = document.querySelector(".render-out");
              return !!o.querySelector("audio") || !!o.querySelector(".error"); }""",
            timeout=RENDER_MS,
        )
        if out.locator(".error").count():
            raise StepError(
                f"the render failed: {out.locator('.error').first.text_content().strip()}"
            )
        expect(out.locator("audio").first).to_be_attached()
        for fmt in ("wav", "mp3"):
            href = out.locator(f'a[href*="format={fmt}"]').get_attribute("href")
            status = self.context.request.get(self.base + href).status
            if status != 200:
                raise StepError(f"the {fmt} link answered {status}")
        self.shot("render", ".render")

    def shot(self, name: str, selector: str | None = None) -> None:
        """Write the screenshots of one state at both widths."""
        p = self.page
        try:
            for width in (WIDE, NARROW):
                p.set_viewport_size({"width": width, "height": 900})
                path = self.out / f"{name}-{width}.png"
                if width == NARROW:
                    over = p.evaluate(
                        "() => document.documentElement.scrollWidth"
                        " - document.documentElement.clientWidth"
                    )
                    if over > 0:
                        raise StepError(
                            f"the page scrolls sideways by {over}px at {width}px in {name}"
                        )
                    seek = p.locator(".preview-seek:visible")
                    if seek.count() and seek.first.bounding_box()["width"] < 128:
                        raise StepError(f"the seek bar is under 8rem wide at {width}px")
                if selector:
                    p.locator(selector).first.screenshot(path=path)
                else:
                    p.screenshot(path=path, full_page=True)
                self.shots.append(path)
                print(f"screenshot {path}", flush=True)
        finally:
            p.set_viewport_size({"width": WIDE, "height": 900})

    def run(self) -> None:
        for name, fn in (
            ("make a project", self.make_project),
            ("save the script and reload", self.save_script),
            ("record", self.record),
            ("find pauses", self.find_pauses),
            ("review: accept, reject, manual cut", self.review),
            ("play source and cleaned", self.play),
            ("seek in both modes, one audio request", self.seek),
            ("load error and retry", self.retry),
            ("transcript: show, seek, use as script", self.transcript),
            ("transcript: select, cut, restore", self.transcript_select),
            ("transcript: replace on desktop", self.transcript_replace),
            ("transcript: replace with an empty unit", self.transcript_replace_index),
            ("transcript: phone menu in Chromium", self.transcript_phone),
            ("transcript: phone menu in WebKit", self.transcript_phone_webkit),
            ("render", self.render),
        ):
            self.step(name, fn)
        # A problem can arrive after the last step ended. One round trip to the page
        # lets its pending events reach this process.
        self.step("no page problem at the end", lambda: self.page.evaluate("1"))

    def write_summary(self) -> None:
        lines = ["| Step | Result | Reason | Time |", "|---|---|---|---|", *self.rows]
        lines += ["", *self.notes, "", "Screenshots:", *(f"- {s.name}" for s in self.shots)]
        path = self.out / "summary.md"
        path.write_text("\n".join(lines) + "\n")
        print(f"summary {path}", flush=True)


def _term(_signum, _frame) -> None:
    raise KeyboardInterrupt


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawTextHelpFormatter)
    ap.add_argument(
        "--out",
        type=Path,
        help="folder for screenshots and summary.md (default: e2e-out in the demo folder)",
    )
    ap.add_argument("--headed", action="store_true", help="show the browser window")
    args = ap.parse_args(argv)
    out = (args.out or module_dir() / "e2e-out").resolve()
    out.mkdir(parents=True, exist_ok=True)
    # An old screenshot must never sit next to the summary of a new run.
    # Delete only the names that this tool writes: --out can hold other files.
    old_files = [out / "summary.md"]
    for name in ("project", "review", "transcript", "transcript-replace", "render"):
        old_files += [out / f"{name}-{width}.png" for width in (WIDE, NARROW)]
    old_files += [
        out / f"transcript-phone-{state}-{NARROW}{suffix}.png"
        for state in ("select", "cut", "restore", "replace")
        for suffix in ("", "-webkit")
    ]
    for old in old_files:
        old.unlink(missing_ok=True)
    # Ctrl-C, TERM and HUP (a closed terminal) all unwind through the finally blocks below.
    signal.signal(signal.SIGTERM, _term)
    signal.signal(signal.SIGHUP, _term)
    check: Check | None = None
    try:
        with work_dir() as work, running_studio(work) as studio, sync_playwright() as pw:
            wav, webm = make_audio(work)
            check = Check(pw, studio.url, out, wav, webm, args.headed)
            try:
                check.run()
            except StepError as e:
                print(f"FAIL {e}", file=sys.stderr, flush=True)
                print("server log:\n" + studio.log(), file=sys.stderr, flush=True)
                return 1
            finally:
                check.write_summary()
                check.close()
    except KeyboardInterrupt:
        print("FAIL stopped", file=sys.stderr)
        return 130
    except Exception as e:  # setup problems: build, start, browser launch
        print(f"FAIL setup: {e}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
