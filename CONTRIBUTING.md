# Contributing

## Add a demo

1. Open an issue that describes the demo: its goal, its stack and what it shows about APM.
2. Put the demo in `demos/<name>/`, with its own `README.md` that tells how to run and check it.
3. A Python demo is a uv workspace member: a `pyproject.toml` with a `src/` package and `tests/`. Add `demos/<name>` to `members` in the root `pyproject.toml`. Run `uv lock` and commit `uv.lock`. The root `pyproject.toml` holds the shared ruff and pytest settings.
4. Add one row to each of the 3 demo tables: `README.md`, `README.zh-CN.md` and `demos/README.md`.
5. Do not commit build output (`dist/`) or secrets.

## Add a demo of another stack

A demo that is not Python follows the steps above, with these changes:

1. Keep the demo out of the uv workspace. Add no entry to `members` in the root `pyproject.toml`.
2. Add its checks to `checks` in `.github/apm/config.yml`. Give each check `paths: ["demos/<name>/**"]`. Add an install check first, if the demo needs one.
3. Add a CI job in `.github/workflows/ci.yml` that runs the same commands.
4. Add a `review.domains` entry in `.github/apm/config.yml` for `demos/<name>/**`.

## Checks

Run the checks that apply to your change before each push. CI runs the same commands.

```sh
uv sync --all-packages
uv run ruff check .
uv run ruff format --check .
uv run pytest
```

A check in `.github/apm/config.yml` with `paths` applies only when a changed file matches one of its `paths`. For example, `uv run apm-homepage` applies to a change under `demos/apm-homepage/`.

`apm-flow test` runs `uv run pytest` in the container from `.github/apm/config.yml`. When no container runtime answers, it runs the command on the host and prints a warning line.

## Workflow

This repository uses the APM workflow. The settings that all contributors share are in `.github/apm/config.yml`. Your own settings stay in your local APM profile. Machine keys go in the `settings.yml` of each machine. For example, put `permissions.loopbackPorts: [8080, 8790, 8791, 8792]` there to reach the voiceover-studio, thumbnails and design-draft-host servers.
