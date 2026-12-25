"""Render the APM homepage into a static directory.

Each locale in content/site.toml becomes one page: the default locale at
dist/index.html, every other locale at dist/<locale>/index.html.
"""

from __future__ import annotations

import argparse
import shutil
import tomllib
from pathlib import Path

from jinja2 import Environment, PackageLoader, StrictUndefined, select_autoescape

PACKAGE_DIR = Path(__file__).parent
PROJECT_DIR = PACKAGE_DIR.parent.parent
DEFAULT_CONTENT = PROJECT_DIR / "content" / "site.toml"
DEFAULT_OUT = PROJECT_DIR / "dist"


def load_content(path: Path) -> dict:
    with path.open("rb") as f:
        content = tomllib.load(f)
    if content["site"]["default_locale"] not in content["locales"]:
        raise ValueError("site.default_locale must name a table under [locales]")
    return content


def page_path(locale: str, default_locale: str) -> Path:
    return Path("index.html") if locale == default_locale else Path(locale) / "index.html"


def build(content_path: Path = DEFAULT_CONTENT, out_dir: Path = DEFAULT_OUT) -> list[Path]:
    content = load_content(content_path)
    site = content["site"]
    default_locale = site["default_locale"]
    env = Environment(
        loader=PackageLoader("apm_homepage"),
        autoescape=select_autoescape(),
        undefined=StrictUndefined,
        trim_blocks=True,
        lstrip_blocks=True,
    )
    template = env.get_template("index.html.j2")

    if out_dir.exists():
        shutil.rmtree(out_dir)
    shutil.copytree(PACKAGE_DIR / "static", out_dir / "static")

    vendors = {
        svg.stem: svg.read_text(encoding="utf-8")
        for svg in (PACKAGE_DIR / "static" / "img" / "vendors").glob("*.svg")
    }
    switch = [
        {"code": code, "label": loc["label"], "path": page_path(code, default_locale).as_posix()}
        for code, loc in content["locales"].items()
    ]
    written = []
    for code, loc in content["locales"].items():
        rel = page_path(code, default_locale)
        root = "../" * (len(rel.parts) - 1)
        html = template.render(
            site=site, t=loc, locale=code, root=root, switch=switch, vendors=vendors
        )
        target = out_dir / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(html, encoding="utf-8")
        written.append(target)
    return written


PAGES_HOME = "home"

REDIRECT_PAGE = """<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>APM</title>
<meta http-equiv="refresh" content="0; url={target}">
<link rel="canonical" href="{target}">
<script>location.replace("{target}");</script>
</head>
<body>
<p><a href="{target}">Open the APM homepage</a></p>
</body>
</html>
"""


def build_pages(content_path: Path = DEFAULT_CONTENT, out_dir: Path = DEFAULT_OUT) -> list[Path]:
    """Write the GitHub Pages layout: the site in out_dir/home, a redirect at out_dir."""
    if out_dir.exists():
        shutil.rmtree(out_dir)
    written = build(content_path, out_dir / PAGES_HOME)
    index = out_dir / "index.html"
    index.write_text(REDIRECT_PAGE.format(target=f"{PAGES_HOME}/"), encoding="utf-8")
    written.append(index)
    return written


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--content", type=Path, default=DEFAULT_CONTENT)
    parser.add_argument("--out", type=Path, default=DEFAULT_OUT)
    parser.add_argument(
        "--pages",
        type=Path,
        metavar="DIR",
        help="write the GitHub Pages layout (site in DIR/home, redirect at DIR) instead of --out",
    )
    args = parser.parse_args(argv)
    if args.pages:
        written = build_pages(args.content, args.pages)
    else:
        written = build(args.content, args.out)
    for path in written:
        print(f"wrote {path}")
    return 0
