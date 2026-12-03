# syntax=docker/dockerfile:1
#
# Outpost Hub container image. Build from the repository root:
#
#   docker build -f docker/Dockerfile -t outpost-hub .

ARG GO_VERSION=1.24

# ---- builder: compile a static binary with the web UI embedded ----
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-bookworm AS builder
WORKDIR /src

# Download modules in their own layer so code changes don't refetch them.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

# Sources, including web/ which go:embed compiles into the binary.
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/ web/

ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/outpost-hub ./cmd/server

# /data is where config.toml lives. Creating it here, owned by the
# runtime user, means a new named volume mounted there starts out
# writable, so the default config.toml can be written on first boot.
RUN mkdir -p /out/data && chown 65532:65532 /out/data

# ---- runtime: distroless static, no shell, runs as nonroot (65532) ----
FROM gcr.io/distroless/static-debian12:nonroot AS runtime

COPY --from=builder /out/outpost-hub /usr/local/bin/outpost-hub
COPY --from=builder --chown=65532:65532 /out/data /data

ENV OUTPOST_PORT=8080 \
    OUTPOST_CONFIG=/data/config.toml

USER 65532:65532
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/outpost-hub"]
