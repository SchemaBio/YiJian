# YiJian

**English** | [中文](./README.zh-CN.md)

Open-source full-stack germline bioinformatics analysis and variant interpretation platform. It unifies the Next.js web application (`web/`), the germline-specialized Go backend (`server/`, compiling `yijian-server` on top of the shared [Octopus](https://github.com/SchemaBio/Octopus) Go core framework), and self-hosted deployment assets (`deploy/`).

## Repository Layout

- `web/` — Next.js 16 germline web application (DuckDB-WASM, IGV, variant review & reporting UI)
- `server/` — Go germline backend (`cmd/yijian-server`), built as a single binary via `Octopus/pkg/app` + `internal/germline` plugin (pedigree, 7 germline variant classes, ACMG/CNV/experimental SVC v4 & HPO embedded on Octopus AI Runtime, and 100% in-place PostgreSQL `octopus` DB upgrade compatibility)
- `deploy/` — Self-hosted Docker Compose topology (`postgres18-data` volume & `octopus` database preserved for zero-ETL upgrades)

Licensed under the [Apache License 2.0](./LICENSE).

## Detailed Deployment and User Guide

[Deployment Guide](https://www.schema-bio.com/en/docs/yijian/deployment)

[User Guide](https://www.schema-bio.com/en/docs/yijian/user-guide)

## Scope

This repository is the open-source, self-hosted edition. Deployers choose the use case, workflows, data retention, and how results are used. They are responsible for authorization of input data, security, result validation, personnel qualifications, and applicable legal and regulatory requirements.

The software and its output do not automatically constitute a validated medical product or a diagnostic conclusion. If used in a regulated setting, the deployer completes the required validation and procedures. The Apache License does not replace those requirements, and this notice does not add use restrictions beyond the license.

## What it includes

- Dashboard, sample list, and pedigree management
- Data center for sequencing files
- Task center: create tasks, inspect runs, browse variants, QC, IGV, and reports
- Historical findings
- Pipeline center: pipelines, gene lists, BED files, CNV baselines, and report service
- Platform administration and permission settings (platform administrators)
- AI assistance for organizing evidence and screening research candidates

CNV baseline-correction tasks (`baseline_fix`) produce baseline resources, not interpretation reports. Their task-detail route returns 404.

## Requirements

- Node.js 22 & pnpm 9.15.9 (for `web/`)
- Go 1.25+ (for `server/`)
- PostgreSQL 18 (self-hosted or via `deploy/docker-compose.yml`)

## Local development

```sh
# 1. Start the germline Go backend (server/)
cd server
go test ./...
go run ./cmd/yijian-server

# 2. Start the Next.js frontend (web/)
cd web
cp .env.example .env.local
pnpm install
pnpm dev
```

For a complete self-hosted deployment, see [`deploy/README.md`](./deploy/README.md).

## Configuration

YiJian needs an API URL and a backend type. For this open-source edition, the backend is `octopus`.

```env
# Docker runtime
YIJIAN_API_URL=/api
YIJIAN_BACKEND=octopus

# Next.js local development
NEXT_PUBLIC_API_URL=http://localhost:8080/api
NEXT_PUBLIC_BACKEND=octopus
```

Older deployments may still set `YIJIAN_BACKEND_FLAVOR`. New configuration should use `YIJIAN_BACKEND`.

Task-detail routes verify the task on the server. In unified `all` mode, the container defaults to `http://127.0.0.1:3000/api` over container loopback. For split deployments or a custom network/port, set the server-only `YIJIAN_SERVER_API_URL`. Do not put a browser-side localhost address there.

Other runtime settings, with defaults from `.env.example` and `docker-entrypoint.sh`:

| Variable | Default | Purpose |
| --- | --- | --- |
| `YIJIAN_DEFAULT_LOCALE` | `zh-CN` | Deployment default language |
| `YIJIAN_UPLOAD_ORIGINS` | empty | Extra allowed upload origins |
| `YIJIAN_PASSWORD_RESET_ENABLED` | `false` | Password reset |
| `NEXT_PUBLIC_PASSWORD_HASH_ENABLED` | `false` | Client-side password hashing. Baked in at image build time |
| `NEXT_PUBLIC_PRIVACY_CONSENT_REQUIRED` | `true` | Privacy consent. Baked in at image build time |
| `NEXT_PUBLIC_ASSESSMENT_OPTIMIZED` | `false` | Assessment cache/pipeline/index opt-in. Build argument; changing it requires rebuilding the image. Keep disabled pending acceptance |

`NEXT_PUBLIC_DEV_MOCK_AUTH=true` is rejected in production images.

## Docker

YiJian builds into a **single unified, single-port Docker image** (`schemabio/yijian`) bundling the Go `yijian-server` backend (on Octopus), the Next.js web UI, and MiniWDL. In default `all` mode, Go serves `:3000` (`/api/*` and `/health` directly) and reverse-proxies UI routes to internal loopback Next.js (`127.0.0.1:3001`), so no separate backend port needs to be exposed:

```sh
docker build -t schemabio/yijian:latest .
docker run -p 3000:3000 \
  -e YIJIAN_RUN_MODE=all \
  -e DB_DSN="..." \
  -e JWT_SECRET="..." \
  schemabio/yijian:latest
```

Set `YIJIAN_RUN_MODE=all` (default, single-port unified mode), `web`, or `server` (for split deployments behind the Cuttlefish SaaS gateway). The entrypoint writes `web/public/runtime-config.js` from the environment, so API URL, backend, upload origins, password reset, and default locale can change without rebuilding the image. The image runs as a non-root user (UID 1000).

## Interface language

Supported locales: Simplified Chinese (`zh-CN`), generic Traditional Chinese (`zh-Hant`), English (`en`), and Latin American Spanish (`es-419`).

Choose a language under Settings → Personal settings → Interface language, then save. The preference is stored for one year in the current site’s `yijian-locale` cookie. It survives sign-out and is not synced across devices.

The Docker default is `YIJIAN_DEFAULT_LOCALE` (`zh-CN` if unset). The same image supports all four defaults. After changing it, recreate the container; rebuilding the image is not required. An existing browser preference overrides the deployment default. The language is not chosen from the browser locale.

Local development uses `NEXT_PUBLIC_DEFAULT_LOCALE`.

Sample records, report body text, AI output, and original files stay in their source language.

## Verification

```sh
pnpm test
pnpm typecheck
pnpm build
node scripts/check-i18n.cjs
```

Reverse proxy, TLS, and public access control are the deployer’s responsibility.

### Self-hosted business permissions

The platform administrator can assign nine independent business permissions in Platform Management. Administrators always have every permission. All ordinary accounts, including existing accounts and self-registered users, start read-only. Users can browse, query and download local business data shared across the instance; granted permissions allow managing resources created by other local users. Personal preferences and credentials remain private.

Database migrations run automatically on startup of the unified `yijian` container. Permission changes take effect on subsequent API requests without signing in again; the interface refreshes permissions on window focus and permission errors. Running tasks continue after revocation.

## VCF2Anno

VCF2Anno annotates SNPs and indels from a VCF using the same workflow for hg19 and hg38. See the [integration guide](docs/VCF2ANNO.md) for inputs, deployment, configuration, and verification.
