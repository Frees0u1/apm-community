# Voiceover Studio image. Two stages: build, then runtime.
# Build the image from this folder: docker build -t voiceover-studio .

FROM golang:1.24-bookworm AS build

ARG WHISPER_CPP_TAG=v1.7.6

RUN apt-get update \
    && apt-get install -y --no-install-recommends cmake \
    && rm -rf /var/lib/apt/lists/*

# whisper-cli: a static ggml build, without OpenMP. GGML_NATIVE=OFF stops the build
# from using the CPU of the build host. On x86-64, ggml still enables AVX2, so the
# image needs a CPU with AVX2 (the README says this).
RUN git clone --depth 1 --branch "${WHISPER_CPP_TAG}" \
        https://github.com/ggml-org/whisper.cpp /src/whisper.cpp \
    && cmake -S /src/whisper.cpp -B /src/whisper.cpp/build \
        -DCMAKE_BUILD_TYPE=Release \
        -DBUILD_SHARED_LIBS=OFF \
        -DGGML_NATIVE=OFF \
        -DGGML_OPENMP=OFF \
        -DWHISPER_BUILD_TESTS=OFF \
        -DWHISPER_BUILD_EXAMPLES=ON \
    && cmake --build /src/whisper.cpp/build --config Release -j 4 --target whisper-cli \
    && mkdir -p /out \
    && cp /src/whisper.cpp/build/bin/whisper-cli /out/whisper-cli

# The server binary embeds config.toml, web/ and prompts/.
WORKDIR /src/app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/server ./cmd/server

FROM debian:bookworm-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends ffmpeg ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 studio \
    && useradd --uid 10001 --gid 10001 --no-create-home --shell /usr/sbin/nologin studio \
    && mkdir /data /app \
    && chown studio:studio /data

COPY --from=build /out/server /usr/local/bin/server
COPY --from=build /out/whisper-cli /usr/local/bin/whisper-cli

ENV VOICEOVER_STUDIO_ADDR=0.0.0.0:8080 \
    VOICEOVER_STUDIO_DATA_DIR=/data

WORKDIR /app
USER studio
EXPOSE 8080
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/server"]
