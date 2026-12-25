# Agent instructions for this repository

These rules apply to every agent in this repository. Claude Code reads them through CLAUDE.md. Details: [CONTRIBUTING.md](CONTRIBUTING.md).

- **One demo, one folder.** Each demo lives in `demos/<name>/` with its own README. A change to one demo does not touch another demo.
- **Keep docs in step.** When a demo is added or renamed, update the demo tables in `README.md` and `README.zh-CN.md` in the same PR.
- **Name the human reviewer** when you create a PR: `gh pr create --reviewer <first entry of maintainers in apm-flow config>`.
- **Local tests belong to the implementer.** Before each push, run `uv run ruff check .`, `uv run ruff format --check .` and `uv run pytest`. The PR body names each command, its result and the head it ran on.
- **Other roles run no tests.** They read GitHub CI with `gh pr checks <pr>`. No agent merges; the APM engine merges.
- **Never push to `main`.** Never commit `dist/`, `.github/apm.yml` or the verifier memory.
- **Public repository.** Write no personal names, local paths, hosts or addresses in anything you push or post. The one exception is the public contact email in `demos/apm-homepage/content/site.toml`.
- Write GitHub text in English.
