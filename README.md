<p align="center">
  <strong>English</strong> | <a href="README.zh-CN.md">简体中文</a>
</p>

# APM Community

Projects built with [APM](https://github.com/Frees0u1/apm), the program manager for AI coding agents. Each demo here was planned, coded, reviewed and verified by APM agents, and approved by a human maintainer.

## Demos

| Demo | Stack | What it shows |
|---|---|---|
| [APM homepage](demos/apm-homepage) | Python, Jinja2, static HTML/CSS | The APM website in keynote style: one huge number and one line per slide, bilingual, from one content file |
| [Voiceover Studio](demos/voiceover-studio) | Go, net/http, htmx | A local voiceover tool in one binary (skeleton: server, config, provider stubs) |
| [thumbnails](demos/thumbnails) | TypeScript, Bun, sharp | CLI and local drag-and-drop page: make WebP thumbnails, upload them to an image host and get Markdown for docs, issues, PRs or blog posts |
| [design-draft-host](demos/design-draft-host) | Go, net/http | Host design drafts and their revisions (store, safe unpack, an admin listener and a read-only view listener with a gallery and a preview): each upload is checked, then kept unchanged |

More demos follow. Each demo is one folder under [`demos/`](demos) with its own README.

## Run a demo

You need [uv](https://docs.astral.sh/uv/) for the Python demos. The thumbnails demo needs [Bun](https://bun.sh).

```sh
uv sync --all-packages
uv run pytest
uv run apm-homepage        # writes demos/apm-homepage/dist/
```

## Contribute

Read [Contributing](CONTRIBUTING.md) to add a demo. Agents read [AGENTS.md](AGENTS.md).

## License

[MIT](LICENSE)
