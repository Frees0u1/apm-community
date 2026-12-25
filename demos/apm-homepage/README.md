# APM homepage

The homepage of [APM](https://github.com/Frees0u1/apm), built as a static site with Python and Jinja2.

- Keynote style, as in the APM promo video: each slide is one label, one huge word or number, one line and a footnote.
- All copy is in `content/site.toml`, one table per locale (English and Simplified Chinese).
- `src/apm_homepage/build.py` renders `dist/index.html` and `dist/<locale>/index.html`, and copies `static/`.

## Live site

The site is at <https://frees0u1.github.io/apm-community/home/>. The Chinese page is at <https://frees0u1.github.io/apm-community/home/zh-CN/>. The site root, <https://frees0u1.github.io/apm-community/>, redirects to `home/`.

The Pages workflow (`.github/workflows/pages.yml`) builds this layout with `uv run apm-homepage --pages <dir>` and deploys it on each push to `main`. After each deploy, it checks that the pages, the CSS and an image return HTTP 200, and that the root redirects.

## Run

```sh
uv sync                                  # from the repository root
uv run apm-homepage                      # writes demos/apm-homepage/dist/
python3 -m http.server -d demos/apm-homepage/dist 8000
```

## Check

```sh
uv run ruff check . && uv run ruff format --check .
uv run pytest
```
