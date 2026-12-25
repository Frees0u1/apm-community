# Contributing

## Add a demo

1. Open an issue that describes the demo: its goal, its stack and what it shows about APM.
2. Put the demo in `demos/<name>/`, with its own `README.md` that tells how to run and check it.
3. A Python demo is a uv workspace member: a `pyproject.toml` with a `src/` package and `tests/`. The root `pyproject.toml` holds the shared ruff and pytest settings.
4. Add one row to the demo tables in `README.md` and `README.zh-CN.md`.
5. Do not commit build output (`dist/`) or secrets.

## Checks

Run these before each push. CI runs the same commands.

```sh
uv sync --all-packages
uv run ruff check .
uv run ruff format --check .
uv run pytest
```

## Workflow

This repository uses the APM workflow. The settings that all contributors share are in `.github/apm.example.yml`. Your own settings stay in your local APM profile.
