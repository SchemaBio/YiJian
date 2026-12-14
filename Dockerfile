# syntax=docker/dockerfile:1.7

# Optional named build context for building against an unreleased local or
# branch checkout of SchemaBio/Octopus:
#   docker build --build-context octopus=../Octopus -t schemabio/yijian:latest .
# When omitted, the build pulls the pinned github.com/SchemaBio/Octopus version in server/go.mod.
FROM scratch AS octopus

# ---- Stage 1: Build Next.js Frontend (web/) ----
FROM node:22-alpine3.22 AS web-builder

RUN corepack enable && corepack prepare pnpm@9.15.9 --activate

WORKDIR /src/web

ARG NEXT_PUBLIC_PASSWORD_HASH_ENABLED=false
ARG NEXT_PUBLIC_PRIVACY_CONSENT_REQUIRED=true
ARG NEXT_PUBLIC_ASSESSMENT_OPTIMIZED=false
ARG NEXT_PUBLIC_DEV_MOCK_AUTH=false
ENV NEXT_PUBLIC_PASSWORD_HASH_ENABLED=$NEXT_PUBLIC_PASSWORD_HASH_ENABLED
ENV NEXT_PUBLIC_PRIVACY_CONSENT_REQUIRED=$NEXT_PUBLIC_PRIVACY_CONSENT_REQUIRED
ENV NEXT_PUBLIC_ASSESSMENT_OPTIMIZED=$NEXT_PUBLIC_ASSESSMENT_OPTIMIZED
ENV NEXT_PUBLIC_DEV_MOCK_AUTH=$NEXT_PUBLIC_DEV_MOCK_AUTH
ENV NEXT_TELEMETRY_DISABLED=1

RUN if [ "$NEXT_PUBLIC_DEV_MOCK_AUTH" = "true" ]; then \
      echo "NEXT_PUBLIC_DEV_MOCK_AUTH=true is not allowed in YiJian images" >&2; \
      exit 1; \
    fi

COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
COPY web/patches ./patches

RUN --mount=type=cache,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile

COPY web/ ./

RUN pnpm typecheck && pnpm build

# ---- Stage 2: Build Go Backend (server/ on Octopus core framework) ----
FROM golang:1.25-alpine3.22 AS server-builder

RUN --mount=type=bind,source=server/scripts/apk-install.sh,target=/tmp/apk-install.sh \
    sh /tmp/apk-install.sh ca-certificates git

WORKDIR /src/server

COPY --from=octopus / /octopus/
COPY server/go.mod server/go.sum ./

ARG GOPROXY="https://proxy.golang.org|https://mirrors.tencent.com/go/|direct"
RUN --mount=type=cache,target=/go/pkg/mod \
    if [ -f /octopus/go.mod ]; then \
      go mod edit -replace github.com/SchemaBio/Octopus=/octopus && \
      go mod download; \
    else \
      go mod download; \
    fi

COPY server/cmd ./cmd
COPY server/internal ./internal

ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags="-s -w -buildid=" -o /out/yijian-server ./cmd/yijian-server

# ---- Stage 3: Unified Runtime (Web + Server + MiniWDL) ----
FROM node:22-bookworm-slim AS runner

ARG NEXT_PUBLIC_PASSWORD_HASH_ENABLED=false
ARG NEXT_PUBLIC_PRIVACY_CONSENT_REQUIRED=true
ARG MINIWDL_VERSION=1.15.0
ARG PIP_INDEX_URL="https://pypi.org/simple"

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata curl python3 python3-venv \
    && python3 -m venv /opt/miniwdl \
    && /opt/miniwdl/bin/pip install --no-cache-dir --index-url "${PIP_INDEX_URL}" "miniwdl==${MINIWDL_VERSION}" \
    && ln -s /opt/miniwdl/bin/miniwdl /usr/local/bin/miniwdl \
    && rm -rf /var/lib/apt/lists/*

ENV TZ=Asia/Shanghai \
    NODE_ENV=production \
    NEXT_TELEMETRY_DISABLED=1 \
    YIJIAN_RUN_MODE=all \
    PORT=3000 \
    WEB_INTERNAL_PORT=3001 \
    HOSTNAME=0.0.0.0 \
    GIN_MODE=release \
    SCHEMABIO_PRODUCT=germline \
    YIJIAN_API_URL=/api \
    YIJIAN_BACKEND=octopus \
    YIJIAN_DEFAULT_LOCALE=zh-CN \
    NEXT_PUBLIC_PASSWORD_HASH_ENABLED=$NEXT_PUBLIC_PASSWORD_HASH_ENABLED \
    NEXT_PUBLIC_PRIVACY_CONSENT_REQUIRED=$NEXT_PUBLIC_PRIVACY_CONSENT_REQUIRED \
    MINIWDL_PATH=/opt/miniwdl/bin/miniwdl \
    OUTPUT_DIR=/data/output \
    ARCHIVE_DIR=/data/archive \
    STORAGE_LOCAL_DIR=/data/uploads \
    TEMPLATE_DIR=/data/templates \
    STORAGE_PROVIDER=local

# Reuse existing UID/GID 1000 (node user in official node:22-bookworm-slim) so
# mounted host directories match standard Linux/WSL UID 1000 without permission mismatch.
RUN mkdir -p /app/web /data/output /data/archive /data/uploads /data/templates \
    && chown -R 1000:1000 /app /data

WORKDIR /app

# Go backend binary (with legacy octopus symlink)
COPY --from=server-builder --chown=1000:1000 /out/yijian-server /app/yijian-server
RUN ln -s /app/yijian-server /app/octopus

# Next.js standalone web bundle
COPY --from=web-builder --chown=1000:1000 /src/web/.next/standalone /app/web/
COPY --from=web-builder --chown=1000:1000 /src/web/.next/static /app/web/.next/static
COPY --from=web-builder --chown=1000:1000 /src/web/public /app/web/public
COPY --from=web-builder --chown=1000:1000 /src/web/scripts/phenotype /app/web/scripts/phenotype

# Unified entrypoint
COPY --chown=1000:1000 docker-entrypoint.sh /app/docker-entrypoint.sh
RUN sed -i 's/\r$//' /app/docker-entrypoint.sh && chmod +x /app/docker-entrypoint.sh

USER 1000:1000

EXPOSE 3000

LABEL org.opencontainers.image.title="YiJian" \
      org.opencontainers.image.description="SchemaBio unified germline analysis platform (single-port Go server on Octopus framework + Next.js Web UI + MiniWDL)" \
      org.opencontainers.image.source="https://github.com/SchemaBio/YiJian"

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD sh -c 'case "${YIJIAN_RUN_MODE:-all}" in \
    web) curl -fsS -m 3 http://127.0.0.1:${PORT:-3000}/ >/dev/null ;; \
    server) curl -fsS -m 3 http://127.0.0.1:${SERVER_PORT:-8080}/health >/dev/null ;; \
    *) curl -fsS -m 3 http://127.0.0.1:${PORT:-3000}/health >/dev/null && curl -fsS -m 3 http://127.0.0.1:${PORT:-3000}/ >/dev/null ;; \
  esac'

STOPSIGNAL SIGTERM
ENTRYPOINT ["/app/docker-entrypoint.sh"]
