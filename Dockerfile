ARG BUILDPLATFORM=linux/amd64

# Stage 1: Build the React + TypeScript WebUI
FROM --platform=$BUILDPLATFORM node:lts-alpine AS webui
WORKDIR /src/webui
COPY webui/package.json webui/package-lock.json ./
RUN npm ci
COPY webui/ ./
RUN npm run build

# Stage 2: Build the static Go ariazero-server binary with embedded WebUI
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS server
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN rm -rf ./internal/web/dist && mkdir -p ./internal/web/dist
COPY --from=webui /src/webui/dist ./internal/web/dist
RUN TARGETOS="${TARGETOS:-linux}" && \
    TARGETARCH="${TARGETARCH:-amd64}" && \
    CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/ariazero-server ./cmd/ariazero-server

# Stage 3: Download and verify pinned aria2-zero binary for TARGETARCH
FROM --platform=$BUILDPLATFORM debian:trixie-slim AS aria2-builder
ARG TARGETARCH=amd64
ARG ARIA2_ZERO_AMD64_VERSION=v2026.06.10-release.1
ARG ARIA2_ZERO_AMD64_SHA256=5f5e5a6c37f62f756f7064f281a93c62728556eb88705da27d3c340ee23877b4
ARG ARIA2_ZERO_ARM64_VERSION=v2025.04.06-release.1
ARG ARIA2_ZERO_ARM64_SHA256=a1839a678ceced073deaef8ced518cc671be4d073f29c014e768f0a8ab71aad1

RUN apt-get update && apt-get install -y --no-install-recommends \
    curl \
    ca-certificates \
    unzip \
    && rm -rf /var/lib/apt/lists/*

RUN set -eu; \
    ARCH="${TARGETARCH:-amd64}"; \
    mkdir -p /tmp/aria2; \
    case "$ARCH" in \
        amd64|x86_64) \
            URL="https://github.com/zeromake/aria2-zero/releases/download/${ARIA2_ZERO_AMD64_VERSION}/aria2-linux-x86_64.zip"; \
            EXPECTED_SHA256="${ARIA2_ZERO_AMD64_SHA256}"; \
            ;; \
        arm64|aarch64) \
            URL="https://github.com/zeromake/aria2-zero/releases/download/${ARIA2_ZERO_ARM64_VERSION}/aria2-linux-arm64-v8a.zip"; \
            EXPECTED_SHA256="${ARIA2_ZERO_ARM64_SHA256}"; \
            ;; \
        *) \
            echo "Unsupported architecture: $ARCH" >&2; exit 1; \
            ;; \
    esac; \
    curl -fsSL -o /tmp/aria2.zip "$URL"; \
    echo "${EXPECTED_SHA256}  /tmp/aria2.zip" | sha256sum -c -; \
    unzip -q /tmp/aria2.zip -d /tmp/aria2; \
    chmod +x /tmp/aria2/bin/aria2c

# Stage 4: Final Debian trixie-slim runtime image
FROM debian:trixie-slim AS final

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    tzdata \
    tini \
    gosu \
    python3 \
    libexpat1 \
    zlib1g \
    libsqlite3-0 \
    libstdc++6 \
    libgcc-s1 \
    && rm -rf /var/lib/apt/lists/*

COPY --from=aria2-builder /tmp/aria2/bin/aria2c /usr/local/bin/aria2c
COPY --from=server /out/ariazero-server /usr/local/bin/ariazero-server
COPY disk_space_api.py /usr/local/bin/disk_space_api.py
COPY docker/entrypoint.sh /entrypoint.sh

RUN sed -i 's/\r$//' /entrypoint.sh && \
    chmod +x /usr/local/bin/aria2c /usr/local/bin/ariazero-server /usr/local/bin/disk_space_api.py /entrypoint.sh

EXPOSE 8080 6881 6881/udp
VOLUME ["/config", "/downloads"]
STOPSIGNAL SIGTERM

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s \
    CMD ["/usr/local/bin/ariazero-server", "healthcheck"]

ENTRYPOINT ["/usr/bin/tini", "--", "/entrypoint.sh"]
CMD ["/usr/local/bin/ariazero-server", "serve"]
