# Build context: server/ (see deploy/docker-compose.yml)
# Base images are pinned to exact versions; keep them in sync with scripts/*.sh
FROM golang:1.27.2-trixie AS builder

# go-sqlite3 needs cgo
RUN apt-get update && apt-get install -y --no-install-recommends \
    gcc \
    libc6-dev \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=1 GOOS=linux go build -ldflags '-s -w -linkmode external -extldflags "-static"' \
    -o /out/nextflix ./cmd/nextflix

# Claude Code, for AI translation through the owner's Claude subscription (CLAUDE_CODE_OAUTH_TOKEN)
FROM debian:13.7-slim AS claude
ARG TARGETARCH
ARG CLAUDE_VERSION=2.1.358
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
RUN case "$TARGETARCH" in \
      arm64) p=linux-arm64 sum=8e28298e689f84b8fbe66f09ecf9acade601a50383a2bf4631bb33dd1c21c401 ;; \
      *) p=linux-x64 sum=b4867406bbf4053e627d466a46dde08b509962e4f0cd240deefc08ed440617d5 ;; \
    esac \
    && curl -fsSL -o /claude "https://downloads.claude.ai/claude-code-releases/$CLAUDE_VERSION/$p/claude" \
    && echo "$sum  /claude" | sha256sum -c - \
    && chmod 755 /claude

FROM debian:13.7-slim

# ffmpeg remuxes torrent streams to fMP4; sqlite3 is kept for debugging the database
RUN apt-get update && apt-get install -y --no-install-recommends \
    ffmpeg \
    sqlite3 \
    ca-certificates \
    curl \
    && rm -rf /var/lib/apt/lists/*

# UID/GID 999 match the user of the previous image, so migrated volumes keep working
RUN groupadd -r -g 999 nextflix && \
    useradd -r -u 999 -g nextflix -m -d /home/nextflix nextflix && \
    mkdir -p /app/data && chown -R nextflix:nextflix /app

WORKDIR /app

COPY --from=claude /claude /usr/local/bin/claude
COPY --from=builder /out/nextflix /app/nextflix

USER nextflix

EXPOSE 8252

# Probes every 2s while starting, so web (which waits for this) starts right away
HEALTHCHECK --interval=30s --timeout=10s --start-period=30s --start-interval=2s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8252/api/health > /dev/null || exit 1

CMD ["/app/nextflix"]
