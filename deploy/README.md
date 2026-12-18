# SchemaBio YiJian single-image self-hosted deployment

YiJian ships as a **single unified, single-port container image** (`schemabio/yijian`)
that bundles the Go germline backend (`yijian-server`, built on the Octopus core
framework), the Next.js web UI, and MiniWDL (`1.16.0`).

In unified `all` mode, Go `yijian-server` listens on the container's single
exposed port (`:3000`), handles `/api/*` and `/health` directly (zero proxy
overhead for 32 MiB multipart uploads, IGV BAM/FASTA byte-range streaming, and
AI SSE streams), and transparently reverse-proxies all web pages and static
assets to Next.js bound privately on container loopback (`127.0.0.1:3001`). No
separate backend port (`8080`) is exposed.

Docker Compose runs `yijian`, `sepiida-server`, and PostgreSQL 18.
The germline plugin registers ACMG, CNV gain/loss and experimental SVC with
Octopus AI Runtime. HPO extraction runs synchronously using its provider
profiles. No separate model gateway process or AI token is required.

### Upgrade an existing AI installation

Keep the original AI master key. Stop submissions and drain the old workers.
Back up PostgreSQL and take a consistent SQLite backup including WAL changes.
Use the same DB_DSN, master key and tenant for migration and runtime.
Self-hosted Compose uses `AI_SERVICE_TENANT=local`. The development SaaS
uses the original `octopus-service` principal. The migration is for the
legacy http://sepilens:8080 identity and an empty native AI store.
Run the new image with an offline writable SQLite copy mounted at /migration
and pass the maintenance subcommand directly (or invoke `/app/yijian-server` directly):

```sh
migrate-legacy-ai /migration/legacy.db
```

Verify profile decryption and counts before starting YiJian. Test the settings
and history endpoints. Retain the snapshot and previous deployment for rollback.
Restore both stores together if reverting after new writes. Do not start both
sets of workers at the same time.

Only `sepiida-agent` runs as a lightweight host watcher for workflow archives.

> **In-place upgrades from legacy Octopus deployments**: keep your existing
> `COMPOSE_PROJECT_NAME`, `postgres18-data` volume, `.generated/runtime.env`,
> and `DATA_ROOT`. `deploy.sh install` automatically stops any legacy host
> `octopus` process and upgrades the database schema in place.

## Install

Prepare Docker Engine and Compose v2, Bash, OpenSSL, curl, and `sepiida-agent`
on the Linux/WSL host. The workflow checkout must contain `conf/local.cfg`.

### Option A: Pull or build the unified `schemabio/yijian` image

Build from the repository root (published `Octopus` module version):

```sh
git clone https://github.com/SchemaBio/YiJian.git
cd YiJian
docker build -t schemabio/yijian:latest .
```

For pre-release local development against an adjacent `Octopus` checkout:

```sh
docker build --build-context octopus=../Octopus -t schemabio/yijian:latest .
```

### Option B: Initialize and start self-hosted deployment

```sh
cd YiJian/deploy
bash ./deploy.sh init
```

Edit `.env` to set `WORKFLOW_HOST_DIR` (and optionally `DATA_ROOT`,
`WORKFLOW_REFERENCE_DIR`, `YIJIAN_PORT`).

IGV uses the GRCh37 (hg19) and GRCh38 (hg38) primary assembly FASTAs in
`WORKFLOW_REFERENCE_DIR`, each with an adjacent `.fa.fai` index. Set
`IGV_HG19_FASTA_PATH` or `IGV_HG38_FASTA_PATH` if you use custom paths.

Then validate and start:

```sh
bash ./deploy.sh check
bash ./deploy.sh install
bash ./deploy.sh credentials
```

Use `bash ./deploy.sh status`, `bash ./deploy.sh up`, and `bash ./deploy.sh down`
to inspect, start, or stop the deployment.

## Single-image run modes

The unified `schemabio/yijian` image supports `YIJIAN_RUN_MODE`:

- `all` (default): single-port unified mode — Go `yijian-server` owns `:3000` (`/api/*` & `/health` served directly) and reverse-proxies UI traffic to private loopback Next.js (`127.0.0.1:3001`).
- `web`: runs only the Next.js Web UI (`:3000`), e.g. when split behind the SaaS Cuttlefish gateway.
- `server`: runs only Go `yijian-server` (`:8080`), e.g. when split behind the SaaS Cuttlefish gateway.
- Passing a maintenance subcommand (`bam-retention`, `results-import`, `results-parquet`, etc.) invokes `/app/yijian-server <subcommand>` directly.

## Local access

Open `http://localhost:3000` (or the configured `YIJIAN_PORT`). The browser uses
same-origin `/api` through the same port, while Next.js SSR communicates with
the Go backend over container loopback `http://127.0.0.1:3000/api`.

For an HTTPS deployment, set `PUBLIC_ORIGIN` to the HTTPS origin and point your
reverse proxy's `/` upstream directly to `http://127.0.0.1:${YIJIAN_PORT}` — no
separate `/api/*` backend port split is needed.
