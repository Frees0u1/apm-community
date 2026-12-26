"""Build and run the Voiceover Studio server for one check, and make the test audio."""

from __future__ import annotations

import contextlib
import os
import signal
import socket
import subprocess
import tempfile
import time
import urllib.request
from collections.abc import Iterator
from dataclasses import dataclass
from pathlib import Path

# 7 s of a 440 Hz tone that is on for 1.5 s and off for 1.5 s. That leaves two
# silences of 1.5 s, above min_pause_ms (700 ms). The file holds no voice.
TONE_FILTER = "sine=frequency=440:duration=7,volume='lt(mod(t,3),1.5)':eval=frame"

START_TIMEOUT_S = 30


def module_dir() -> Path:
    """The Go module of the demo: the folder above e2e/."""
    return Path(__file__).resolve().parents[3]


def make_audio(directory: Path) -> tuple[Path, Path]:
    """Write the test audio. Returns a WAV file (fake microphone) and a WebM file (upload)."""
    wav = directory / "tones.wav"
    webm = directory / "tones.webm"
    for out, codec in ((wav, "pcm_s16le"), (webm, "libopus")):
        cmd = [
            "ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
            "-f", "lavfi", "-i", TONE_FILTER,
            "-ar", "48000", "-ac", "1", "-c:a", codec, str(out),
        ]  # fmt: skip
        done = subprocess.run(cmd, capture_output=True, text=True)
        if done.returncode != 0:
            raise RuntimeError(f"ffmpeg could not make the test audio: {done.stderr.strip()}")
    return wav, webm


def free_addr() -> str:
    """Ask the OS for a free loopback port."""
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return f"127.0.0.1:{s.getsockname()[1]}"


@dataclass
class Studio:
    url: str
    log_path: Path
    proc: subprocess.Popen

    def log(self) -> str:
        return self.log_path.read_text(errors="replace") if self.log_path.exists() else ""


def _kill(proc: subprocess.Popen) -> None:
    """End the server and the ffmpeg processes that it started (one process group)."""
    if proc.poll() is None:
        with contextlib.suppress(ProcessLookupError):
            os.killpg(proc.pid, signal.SIGKILL)
    with contextlib.suppress(subprocess.TimeoutExpired):
        proc.wait(timeout=5)


@contextlib.contextmanager
def running_studio(work: Path) -> Iterator[Studio]:
    """Build ./cmd/server into work and run it. Stops it on exit, however the block ends.

    The server runs with work as its working directory, so a config.local.toml of the
    developer is not read. Every provider setting comes from the environment: the fake
    ASR and the fake LLM need no model and no network.
    """
    mod = module_dir()
    binary = work / "server"
    built = subprocess.run(
        ["go", "build", "-o", str(binary), "./cmd/server"],
        cwd=mod, capture_output=True, text=True,
    )  # fmt: skip
    if built.returncode != 0:
        raise RuntimeError(f"build the server: {built.stderr.strip()}")
    addr = free_addr()
    data = work / "data"
    data.mkdir()
    # Drop every VOICEOVER_STUDIO_* variable of the developer, so that only the values
    # below and the embedded defaults apply.
    env = {
        **{k: v for k, v in os.environ.items() if not k.startswith("VOICEOVER_STUDIO_")},
        "VOICEOVER_STUDIO_ADDR": addr,
        "VOICEOVER_STUDIO_DATA_DIR": str(data),
        "VOICEOVER_STUDIO_ASR_PROVIDER": "fake",
        "VOICEOVER_STUDIO_LLM_PROVIDER": "fake",
    }
    log_path = work / "server.log"
    with log_path.open("wb") as log:
        proc = subprocess.Popen(
            [str(binary)], cwd=work, env=env, stdout=log, stderr=log, start_new_session=True
        )
    studio = Studio(url=f"http://{addr}", log_path=log_path, proc=proc)
    try:
        _wait_ready(studio)
        yield studio
    finally:
        _kill(proc)


def _wait_ready(studio: Studio) -> None:
    deadline = time.monotonic() + START_TIMEOUT_S
    while time.monotonic() < deadline:
        if studio.proc.poll() is not None:
            raise RuntimeError(f"the server exited at start:\n{studio.log()}")
        try:
            with urllib.request.urlopen(studio.url + "/", timeout=2) as r:
                if r.status == 200:
                    return
        except OSError:
            time.sleep(0.1)
    raise RuntimeError(f"the server did not answer GET / in {START_TIMEOUT_S} s:\n{studio.log()}")


@contextlib.contextmanager
def work_dir() -> Iterator[Path]:
    """A temporary folder that is deleted on exit."""
    with tempfile.TemporaryDirectory(prefix="voiceover-e2e-") as d:
        yield Path(d)
