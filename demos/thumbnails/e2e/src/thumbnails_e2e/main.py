import argparse
import json
import os
import select
import signal
import struct
import subprocess
import threading
import zlib
from contextlib import contextmanager
from email import policy
from email.parser import BytesParser
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

DEMO = Path(__file__).resolve().parents[3]
STATES = ("empty", "drag-over", "busy", "result", "error")
VIEWS = [(width, mode) for width in (1280, 390) for mode in ("light", "dark")]


def png(width, height):
    def chunk(kind, data):
        return (
            struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
        )

    row = b"\0" + bytes.fromhex("2363ac") * width
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0))
        + chunk(b"IDAT", zlib.compress(row * height))
        + chunk(b"IEND", b"")
    )


def preview_loaded(page, src):
    """Require exactly one image on the page: the preview, loaded from `src`."""
    expect(page.locator("#preview-img")).to_have_attribute("src", src)
    page.wait_for_function("""() => document.images.length === 1 && [...document.images].every(
        img => /^https?:/.test(img.src) && img.complete && img.naturalWidth > 0)""")
    expect(page.locator("img")).to_have_count(1)
    expect(page.locator("#preview-img")).to_be_visible()


class Gate:
    def __init__(self):
        self.files = {}
        self.received = threading.Event()
        self.release = threading.Event()


class Upload(BaseHTTPRequestHandler):
    def send_data(self, kind, data):
        self.send_response(200)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        if urlsplit(self.path).path != "/upload":
            return self.send_error(404)
        body = self.rfile.read(int(self.headers["Content-Length"]))
        mime = f"Content-Type: {self.headers['Content-Type']}\r\n\r\n".encode()
        form = BytesParser(policy=policy.default).parsebytes(mime + body)
        file = None
        for part in form.iter_parts():
            if part.get_param("name", header="content-disposition") == "file":
                file = part
                break
        if file is None or file.get_content_type() != "image/webp":
            return self.send_error(400)
        data = file.get_payload(decode=True)
        if data[8:12] != b"WEBP":
            return self.send_error(400)
        gate = self.server.gate
        path = "/file/" + file.get_filename()
        gate.files[path] = data
        gate.received.set()
        if not gate.release.wait(20):
            return self.send_error(504)
        self.send_data("application/json", json.dumps([{"src": path}]).encode())

    def do_GET(self):
        data = self.server.gate.files.get(self.path)
        if data is None:
            return self.send_error(404)
        self.send_data("image/webp", data)


@contextmanager
def servers():
    env = {
        k: v
        for k, v in os.environ.items()
        if not k.upper().startswith("IMGBED_") and k.upper() != "THUMBNAILS_DOTENV"
    }
    with ThreadingHTTPServer(("127.0.0.1", 0), Upload) as server:
        host = f"http://127.0.0.1:{server.server_port}"
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            with subprocess.Popen(
                [
                    "bun",
                    "--no-env-file",
                    str(Path(__file__).with_name("launch.ts")),
                    str(DEMO / "src/server.ts"),
                    host,
                ],
                env=env,
                stdout=subprocess.PIPE,
            ) as bun:
                try:
                    if not select.select([bun.stdout], [], [], 10)[0]:
                        raise TimeoutError("Bun startup")
                    port = int(bun.stdout.readline())
                    yield server, host, f"http://127.0.0.1:{port}"
                finally:
                    bun.terminate()
                    try:
                        bun.wait(3)
                    except subprocess.TimeoutExpired:
                        bun.kill()
        finally:
            server.shutdown()
            thread.join()


def check(page, gate, host, origin, capture):
    errors = []
    invalid_request = None
    expected_console = False
    api = origin + "/api/shots"

    def record_invalid_request(req):
        nonlocal invalid_request
        if (
            invalid_request is None
            and req.url == api
            and req.method == "POST"
            and b'filename="bad.txt"' in (req.post_data_buffer or b"")
        ):
            invalid_request = req

    def response(reply):
        nonlocal expected_console
        if reply.status == 415 and reply.request == invalid_request:
            expected_console = True
        elif reply.status >= 400:
            errors.append(f"{reply.status} {reply.url}")

    def console(message):
        nonlocal expected_console
        if message.type == "error":
            expected = (
                expected_console
                and message.location["url"] == api
                and message.text.startswith(
                    "Failed to load resource: the server responded with a status of 415"
                )
            )
            if expected:
                expected_console = False
            else:
                errors.append(message.text)

    page.on("console", console)
    page.on("response", response)
    page.on("pageerror", lambda error: errors.append(str(error)))
    page.on("requestfailed", lambda req: errors.append(req.url))
    page.route(
        "**/*",
        lambda route: (
            route.continue_()
            if route.request.url.startswith((origin + "/", host + "/"))
            else route.abort()
        ),
    )
    page.set_default_timeout(5000)
    page.goto(origin)
    zone = page.locator("#dropzone")
    page.keyboard.press("Tab")
    expect(zone).to_be_focused()
    with page.expect_file_chooser() as chooser:
        zone.press("Enter")
    capture("empty", errors)
    zone.dispatch_event("dragover", {"dataTransfer": page.evaluate_handle("new DataTransfer()")})
    expect(page.locator(".is-dragover")).to_be_visible()
    capture("drag-over", errors)
    zone.dispatch_event("dragleave")
    with page.expect_request(api):
        chooser.value.set_files(
            {"name": "sample.png", "mimeType": "image/png", "buffer": png(1600, 800)}
        )
    expect(page.locator("#status")).to_contain_text("uploading")
    if not gate.received.wait(10):
        raise TimeoutError("first upload")
    expect(page.locator(".is-busy")).to_be_visible()
    capture("busy", errors)
    gate.release.set()
    expect(page.locator("#status")).to_have_text("Upload complete.")
    rows = page.locator("#files-body tr")
    expect(rows).to_have_count(4)
    urls = []
    for i, width in enumerate((320, 640, 1280, 1600)):
        name = f"sample-{width if i < 3 else 'full'}.webp"
        path = "/file/" + name
        url = host + path
        urls.append(url)
        data = gate.files[path]
        if i == 3 and data[12:16] != b"VP8L":
            raise ValueError("Expected lossless WebP")
        row = rows.nth(i)
        expect(row.locator("td").first).to_have_text(name)
        expect(row.locator("td").nth(1)).to_have_text(str(width))
        expect(row.locator("td").nth(2)).to_have_text(str(width // 2))
        expect(row.locator("td").nth(3)).to_have_text(str(len(data)))
        expect(row.locator("a")).to_have_attribute("href", url)
        expect(row.locator("a")).to_have_text(url)
        reply = page.request.get(url)
        if (
            reply.status != 200
            or reply.headers["content-type"] != "image/webp"
            or reply.body() != data
        ):
            raise ValueError("Invalid WebP response")
    markdown = f"[![sample]({urls[2]})]({urls[3]})"
    expect(page.locator("#markdown-output")).to_have_text(markdown)
    preview_loaded(page, urls[2])
    capture("result", errors)
    for button, value in [
        (page.locator("#copy-markdown"), markdown),
        (rows.first.locator("button"), urls[0]),
    ]:
        button.click()
        expect(button).to_have_text("Copied")
        if page.evaluate("navigator.clipboard.readText()") != value:
            raise ValueError("Clipboard mismatch")
    try:
        page.locator("#file-input").set_input_files(
            {"name": "tiny.png", "mimeType": "image/png", "buffer": png(200, 100)}
        )
        expect(rows).to_have_count(1)
        small = host + "/file/tiny-full.webp"
        expect(rows.first.locator("td").first).to_have_text("tiny-full.webp")
        expect(rows.first.locator("a")).to_have_attribute("href", small)
        if gate.files["/file/tiny-full.webp"][12:16] != b"VP8L":
            raise ValueError("Expected lossless WebP")
        preview_loaded(page, small)
    except Exception as error:
        raise ValueError(f"small image preview: {error}") from error
    page.on("request", record_invalid_request)
    page.locator("#file-input").set_input_files(
        {"name": "bad.txt", "mimeType": "text/plain", "buffer": b"bad"}
    )
    expect(page.locator("#error")).to_be_visible()
    if invalid_request is None or invalid_request.response().status != 415:
        raise ValueError("Expected HTTP 415")
    capture("error", errors)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--out", type=Path, default=DEMO / "e2e-out")
    parser.add_argument("--headed", action="store_true")
    args = parser.parse_args()
    args.out.mkdir(parents=True, exist_ok=True)
    summary = args.out / "summary.md"
    for width, mode in VIEWS:
        for state in STATES:
            (args.out / f"{width}-{mode}-{state}.png").unlink(missing_ok=True)
    summary.write_text("# Thumbnails browser check\n")

    def stop(signum, frame):
        raise SystemExit(128 + signum)

    for sig in (signal.SIGTERM, signal.SIGHUP, signal.SIGINT):
        signal.signal(sig, stop)
    with servers() as (server, host, origin), sync_playwright() as pw:
        browser = pw.chromium.launch(headless=not args.headed)
        for width, mode in VIEWS:
            server.gate = gate = Gate()
            step = "empty"

            context = browser.new_context(
                viewport={"width": width, "height": 900},
                color_scheme=mode,
                permissions=["clipboard-read", "clipboard-write"],
            )
            page = context.new_page()

            def capture(state, errors, page=page, width=width, mode=mode):
                nonlocal step
                if width == 390 and page.evaluate(
                    "document.documentElement.scrollWidth > document.documentElement.clientWidth"
                ):
                    raise ValueError("Horizontal overflow")
                page.evaluate("""() => Promise.all(document.getAnimations()
                    .filter(a => a.effect.getComputedTiming().iterations !== Infinity)
                    .map(a => a.finished.catch(() => null)))""")
                page.screenshot(path=args.out / f"{width}-{mode}-{state}.png", full_page=True)
                if errors:
                    raise ValueError(errors)
                with summary.open("a") as log:
                    log.write(f"- {width} {mode} {state} passed\n")
                step = {
                    "empty": "drag-over",
                    "drag-over": "busy",
                    "busy": "result",
                    "result": "copy and error",
                    "error": "error",
                }[state]

            try:
                check(page, gate, host, origin, capture)
            except Exception as error:
                raise SystemExit(f"{width} {mode} {step}: {error}") from error
            finally:
                gate.release.set()
                context.close()
        browser.close()
