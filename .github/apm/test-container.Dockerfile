# Test container for `apm-flow test`: Python 3.12 and uv, run as user 1000.
# The kit builds this file from stdin with no build context: do not COPY or ADD local files.
FROM python:3.12-slim-bookworm

COPY --from=ghcr.io/astral-sh/uv:0.10.12 /uv /uvx /bin/

RUN apt-get update \
    && apt-get install -y --no-install-recommends git \
    && rm -rf /var/lib/apt/lists/* \
    && useradd -u 1000 -m apm \
    && mkdir -p /apm-cache \
    && chown 1000:1000 /apm-cache

# The container gets no host environment variables, so every uv setting is here.
# The virtual environment stays outside the copied checkout: a host .venv in the copy is never used.
ENV UV_CACHE_DIR=/apm-cache/uv \
    UV_PROJECT_ENVIRONMENT=/tmp/apm-venv \
    UV_PYTHON_DOWNLOADS=never \
    UV_LINK_MODE=copy

USER 1000:1000
