# Traced

**Self-hosted, open-source tracing for distributed and non-distributed applications.**

Traced is a lightweight, production-oriented tracing platform: a Go API, PostgreSQL persistence,
an OpenTelemetry-compatible OTLP/HTTP receiver, a native JSON ingestion API, and a custom browser
console for exploring traces and managing workspaces, projects, and scoped API keys. Spans can
arrive out of order from any language, and Traced assembles them into complete traces with
per-project retention.

It runs as one Docker Compose stack on a laptop or a small VPS, and the legacy v1 harness contract
is preserved for compatibility.

[Quick start](#quick-start) · [Use it from your app](#use-traced-from-your-application) ·
[Documentation](#documentation) · [Self-hosting](docs/self-hosting.md) · [API reference](docs/api.md) ·
[OTLP/HTTP](docs/otlp.md) · [Python SDK](docs/python-sdk.md)

![Traced console — trace explorer](docs/images/console-traces.png)

## Table of contents

- [Why Traced](#why-traced)
- [Core concepts](#core-concepts)
- [Quick start](#quick-start)
- [Use Traced from your application](#use-traced-from-your-application)
- [Console tour](#console-tour)
- [Documentation](#documentation)
- [Configuration](#configuration)
- [Self-hosting in production](#self-hosting-in-production)
- [API reference](#api-reference)
- [Architecture](#architecture)
- [Administration CLI](#administration-cli)
- [Development and tests](#development-and-tests)
- [Docker image and releases](#docker-image-and-releases)
- [Troubleshooting](#troubleshooting)
- [Limits and roadmap](#limits-and-roadmap)
- [Preserving v1 harness compatibility](#preserving-v1-harness-compatibility)
- [Contributing](#contributing)
- [License](#license)

## Why Traced

- **Durable PostgreSQL storage** — spans and derived trace summaries are upserted atomically in
  one transaction, with project-scoped queries and indexed trace listing.
- **Out-of-order trace assembly** — children can arrive before parents. A trace appears in the
  default list once it has a root span; rootless (“incomplete”) traces are kept and can be
  queried or inspected explicitly.
- **Polyglot ingestion** — standard OTLP/HTTP (`POST /v1/traces`) accepts protobuf or JSON, with
  optional gzip, for any OpenTelemetry SDK or Collector. A native JSON API (`POST /spans`) and an
  optional standard-library Python SDK are also included.
- **Multi-tenancy and auth** — workspaces (tenants), users with roles, isolated projects, bcrypt
  passwords, HttpOnly sessions, and project API keys with `ingest`/`read` scopes. Only a key
  prefix and SHA-256 hash are stored; the full key is shown once.
- **Per-project retention** — keep traces forever (`retention_seconds: null`) or apply an
  event-time window at ingest, query, and a background sweeper (advisory-locked for multi-replica
  safety).
- **Custom console** — trace explorer with filters and duration rails, trace detail with a tree
  waterfall and span inspector, plus project, API-key, retention, and login management. Zero
  frontend build step; fonts are self-hosted.
- **Operations-ready** — `/health`, `/ready`, Prometheus `/metrics`, embedded forward-only
  migrations, CLI administration, Docker Compose deployment, and a multi-arch GHCR release
  workflow.
- **Two operating modes** — frictionless `AUTH_ENABLED=false` compatibility mode for local
  evaluation and the official v1 harness, and `AUTH_ENABLED=true` multi-tenant mode backed by
  PostgreSQL for real deployments.

## Core concepts

| Term | Meaning |
|---|---|
| **Workspace (tenant)** | A team or organisation. Users join workspaces with a role: `owner`, `admin`, `member`, or `viewer`. |
| **Project** | An isolated trace namespace inside a workspace, with its own retention policy and API keys. |
| **API key** | A project-scoped credential with `ingest` and/or `read` scopes. Plaintext is shown once at creation. |
| **Trace** | All spans sharing a trace ID. Visible in the default list once a root span exists; rootless traces are “incomplete”. |
| **Span** | One timed operation with a service, operation name, status, parent ID, and string tags. |
| **Retention** | Per-project event-time window. `retention_seconds = null` means keep forever; a positive number applies a cutoff to ingest, queries, and the background sweeper. |
| **Compatibility mode** | `AUTH_ENABLED=false` maps every request to one fixed default project with no login, preserving v1 quickstart and harness behavior. |

## Quick start

### Prerequisites

- Docker Engine with Compose v2 (`docker compose version`).
- `make` is convenient but optional.
- `curl` for the examples below.
- Go 1.26 is only needed for running tests or the API outside Docker; Python 3.9+ is only needed
  for the optional SDK and examples.

### 1. Start the stack

```bash
make up
```

This copies `.env.example` to `.env` if needed and starts three long-running services:

| Service | Host port | Purpose |
|---|---|---|
| `nginx` | `8081` | Custom console, API proxy, `/docs/`, `/openapi.yaml` |
| `api` | `8080` | Go API, OTLP receiver, retention sweeper |
| `db` | internal only | PostgreSQL 16 with named volume `traced-pgdata` |

Check that it is ready:

```bash
curl -s http://localhost:8080/health   # {"status":"ok"}
curl -s http://localhost:8080/ready    # {"status":"ready"}
curl -s http://localhost:8081/api/v1/meta
# {"auth_enabled":false,"version":"dev"}
```

Then open:

- **Console:** <http://localhost:8081> — opens directly into the default project because
  `AUTH_ENABLED=false` is the default.
- **Interactive API docs:** <http://localhost:8081/docs/>
- **OpenAPI contract:** <http://localhost:8081/openapi.yaml>

Without `make`:

```bash
cp .env.example .env
docker compose up -d --build
docker compose down          # add -v to also delete the Postgres volume
```

### 2. Send your first trace

With the default compatibility mode, no API key or headers are required:

```bash
NOW=$(( $(date +%s) * 1000000000 ))
curl -sS -X POST http://localhost:8081/spans \
  -H 'Content-Type: application/json' \
  -d "{\"spans\":[{\"trace_id\":\"4bf92f3577b34da6a3ce929d0e0e4736\",\"span_id\":\"00f067aa0ba902b7\",\"service\":\"checkout\",\"operation\":\"place_order\",\"start_time\":$NOW,\"end_time\":$((NOW + 120000000)),\"status\":\"ok\",\"tags\":{\"http.route\":\"POST /orders\"}}]}"
# 202 {"status":"ok"}
```

Other ways to send a first trace:

```bash
# Python SDK (no dependencies; run from the repository root)
PYTHONPATH=sdk/python python3 examples/python/quickstart.py

# Raw OTLP/HTTP JSON without dependencies
python3 examples/otlp/otlp_http.py
```

Refresh <http://localhost:8081>: the trace appears in the list. Click it to open the waterfall,
select a span, and inspect its timing and tags. The default project keeps traces for
`WINDOW_MINUTES` (30 minutes) so v1 rolling-window behavior stays compatible; send a current
timestamp, not a fixed old one.

### 3. Stop or reset

```bash
make down                   # stop services, keep the Postgres volume
docker compose down -v      # also delete volumes (destroys local trace data)
make logs                   # follow nginx, api, and db logs
make emit                   # run the official v1 emitter + verifier (60s)
```

> **Security warning:** `AUTH_ENABLED=false` is for local evaluation only. Anyone who can reach
> the instance can read and write the default project. Enable auth before exposing Traced to a
> network.

## Use Traced from your application

This is the end-to-end path for hooking a real application up to Traced.

### 1. Choose a mode

| Mode | `AUTH_ENABLED` | Storage | Credentials | Use for |
|---|---|---|---|---|
| Compatibility | `false` (default) | PostgreSQL (or in-memory when `DATABASE_URL` is empty) | None; all requests map to one fixed default project | Local evaluation, example scripts, official v1 harness |
| Multi-tenant | `true` | PostgreSQL required | Session cookie for console/management; API keys for sending and reading traces | Real deployments with workspaces, users, and isolated projects |

### 2. Enable accounts and create a project key

Edit `.env`:

```dotenv
AUTH_ENABLED=true
BOOTSTRAP_EMAIL=admin@example.com
BOOTSTRAP_PASSWORD=change-me-now
BOOTSTRAP_NAME=Admin
```

If you are starting from a fresh database, also set a strong `POSTGRES_PASSWORD` before the first
start. If you already ran the quick start, the `traced-pgdata` volume was initialised with the
password `traced`: either keep `POSTGRES_PASSWORD=traced` for local development, recreate the
volume with `docker compose down -v`, or update the role in the running database first (then
edit `.env`):

```bash
docker compose exec db psql -U traced -d traced -c "ALTER ROLE traced WITH PASSWORD 'change-me';"
```

Then recreate the API so it reads the new environment:

```bash
docker compose up -d --build
docker compose logs api | tail -n 5
# database migrations applied; bootstrap admin created; traced api starting ... auth_enabled=true
```

On startup, if the bootstrap email does not exist yet, the API creates the first owner account,
a workspace, and a `Default` project with 30-day retention. The bootstrap step is idempotent. Sign
in at <http://localhost:8081/login> with the bootstrap email and password.

Then, in the console:

1. Open **All projects** → **New project** and give your application a project name and
   retention policy (new projects default to 30 days; choose **Keep forever** if you want no
   expiry).
2. Open the project → **API keys** → **Create key**.
3. Select scopes:
   - `ingest` — required to send spans to `POST /spans` and `POST /v1/traces`.
   - `read` — needed if services or scripts will read traces through the API key. (The console
     itself uses your browser session.)
4. Copy the `trc_...` key immediately. It is shown once; only its prefix and hash are stored.
   Revoking a key takes effect immediately.

Your project ID is the UUID in the console URL: `http://localhost:8081/p/<project-id>/traces`.
An API key is bound to exactly one project; the project for ingest is determined by the key, not
by the request URL.

> **Alternative without the browser:** create an admin/user/project/key with the CLI. See
> [Administration CLI](#administration-cli).

### 3. Instrument your application

Pick one integration. OTLP/HTTP is recommended for production and multi-service applications;
the Python SDK and native API are lighter-weight options.

#### Option A — OpenTelemetry / OTLP/HTTP (recommended)

Instrument your service with the OpenTelemetry SDK or auto-instrumentation for your language and
point its OTLP/HTTP exporter at Traced. Traced supports `http/protobuf` and `http/json`, with
optional gzip. Most SDKs and collectors honour these standard environment variables:

```bash
export OTEL_SERVICE_NAME=checkout
export OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
export OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://localhost:8081/v1/traces
export OTEL_EXPORTER_OTLP_HEADERS='Authorization=Bearer trc_...'   # omit when AUTH_ENABLED=false
```

Use `http://localhost:8080/v1/traces` for the direct API port. The key must have `ingest` scope.
For an OpenTelemetry Collector, set the `otlphttp/traced` exporter's `traces_endpoint` to the full
`.../v1/traces` URL and add the `Authorization` header. See
[OTLP/HTTP ingestion](docs/otlp.md) for Collector YAML, attribute mapping, and format details.

#### Option B — Python SDK

The SDK is a thin, dependency-free buffered exporter for the native API (Python 3.9+):

```bash
pip install ./sdk/python                  # or: PYTHONPATH=sdk/python
export TRACED_API_KEY='trc_...'           # omit when AUTH_ENABLED=false
export TRACED_URL='http://localhost:8081'
PYTHONPATH=sdk/python python3 examples/python/quickstart.py
```

Or use it in code — nested `span_context` blocks share a trace and link parent spans
automatically; exceptions mark the span as an error and still propagate:

```python
import os
from traced import TracedClient

with TracedClient(
    "http://localhost:8081",
    api_key=os.environ.get("TRACED_API_KEY"),
    service_name="checkout",
    batch_size=200,
    flush_interval=2.0,
) as client:
    with client.span_context("place_order", tags={"order.id": "ord_123"}) as root:
        root.set_tag("http.route", "POST /orders")
        with client.span_context("reserve_stock", service="inventory") as stock:
            stock.set_tag("warehouse", "eu-1")
        with client.span_context("authorise", service="payment") as payment:
            payment.set_tag("amount", 42.5)
    print("trace", root.trace_id)
```

See [Python SDK](docs/python-sdk.md) for configuration, retries/requeueing, and manual spans.

#### Option C — Native HTTP API

Any language can post JSON spans directly to `POST /spans`:

```bash
NOW=$(( $(date +%s) * 1000000000 ))
END=$((NOW + 120000000))

curl -sS -X POST http://localhost:8081/spans \
  -H 'Content-Type: application/json' \
  -H "X-API-Key: $TRACED_API_KEY" \
  -d @- <<JSON
{
  "spans": [
    {
      "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
      "span_id": "00f067aa0ba902b7",
      "service": "checkout",
      "operation": "place_order",
      "start_time": $NOW,
      "end_time": $END,
      "status": "ok",
      "tags": {"http.route": "POST /orders"}
    }
  ]
}
JSON
```

Set `TRACED_API_KEY` to your `trc_...` key when auth is enabled (omit the header when it is
off). Send 1–500 spans per request. A child span adds `"parent_span_id": "..."`; omit it for a
root span. IDs accept 32-hex trace IDs /
16-hex span IDs (or legacy UUIDs) and are normalised to lowercase. Limits: `service` and
`operation` are 1–256 characters; at most 50 tags with keys ≤128 and values ≤1024 code points;
body ≤32 MiB decoded; status is `ok` or `error`. One invalid span rejects the whole batch with
`400`. Success is `202 {"status":"ok"}`. Full schema and fields: [API reference](docs/api.md).

### 4. Verify ingestion

Refresh the console or query the v2 API with a `read`-scoped key (use `include_incomplete=true`
to include rootless traces):

```bash
curl -sS -H "X-API-Key: trc_..." \
  "http://localhost:8081/api/v1/projects/<project-id>/traces?limit=10"
```

You should see your service's trace in the list. From the console you can filter by service,
status, minimum duration, time range, or incomplete state, and drill into the span waterfall and
tags.

### 5. Manage retention and keys

- **Settings** in the console changes a project's name, slug, and retention. Changes apply to
  queries immediately and to deletion on the next retention sweep (`RETENTION_INTERVAL`, default
  10s). Extending retention cannot recover already-deleted traces.
- **API keys** lists prefixes/scopes/timestamps, creates new keys, and revokes old ones. Rotate a
  key by creating a new one, deploying it to your application, then revoking the old key.
- **Projects** are isolated per workspace. Users can belong to multiple workspaces with roles;
  only `owner`/`admin` can create or edit projects, and `member` or above can manage keys.
- **CLI** supports break-glass admin operations and migrations. See
  [Administration CLI](#administration-cli).

## Console tour

| Trace detail: waterfall + span inspector | New project: workspace, slug, and retention |
|---|---|
| ![Trace waterfall and inspector](docs/images/console-trace-detail.png) | ![New project dialog](docs/images/console-new-project.png) |

- **Trace explorer** — editorial rows with service, root operation, trace ID, span count,
  proportional duration rail, and status; filters for service, status, minimum duration, and
  incomplete traces; cursor pagination; auto-refresh.
- **Trace detail** — span tree with timing ruler, clickable spans, sticky inspector with parent
  link, start/end/offset timing, and tags; deep-linkable trace URLs.
- **Projects & workspaces** — create projects, see retention, open traces/keys/settings, and see
  your workspace role.
- **API keys** — create scoped keys with one-time reveal, list prefixes, revoke with confirmation.
- **Settings** — edit project name/slug/retention with a live retention hint and copyable ingest
  snippets.
- **Login / compatibility guidance** — session login/logout with pending-path redirect when auth
  is on; clear setup guidance instead of broken management controls when auth is off.

## Documentation

| Guide | What it covers |
|---|---|
| [Documentation index](docs/README.md) | Concepts, operating modes, repository map |
| [Getting started](docs/getting-started.md) | First trace, console tour, auth setup, harness |
| [Self-hosting and operations](docs/self-hosting.md) | VPS deployment, Postgres connection/DSN, backups/restores, migrations, upgrades, hardening |
| [API reference](docs/api.md) | Endpoints, auth/scopes/roles, filters, cursor pagination, errors, CLI |
| [OTLP/HTTP ingestion](docs/otlp.md) | Collector/SDK setup, formats, attribute mapping, validation |
| [Python SDK](docs/python-sdk.md) | Buffered exporter, context linking, retries, configuration |
| [Operations runbook](docs/operations.md) | Health, logs, metrics, failure modes, retention, recovery |
| [Development guide](docs/development.md) | Code layout, tests (incl. Postgres integration), console conventions, migrations |
| [`TRADEOFFS.md`](TRADEOFFS.md) | Architectural tradeoffs and limits (v1 reflection) |

## Configuration

Copy [`.env.example`](.env.example) to `.env` and adjust. Full descriptions are in
[Self-hosting → Environment reference](docs/self-hosting.md#environment-reference). The most
important variables:

| Variable | Default | Notes |
|---|---|---|
| `AUTH_ENABLED` | `false` | `true` enables accounts, workspaces, projects, and scoped keys; requires PostgreSQL. |
| `DATABASE_URL` | built from `POSTGRES_*` in Compose | PostgreSQL DSN. In auth-off mode an empty value falls back to in-memory storage. |
| `POSTGRES_USER` / `POSTGRES_PASSWORD` / `POSTGRES_DB` | `traced` / `traced` / `traced` | Compose Postgres service; change the password before first production start. |
| `AUTO_MIGRATE` | `true` | Apply embedded migrations on API startup. |
| `DB_MAX_CONNS` / `DB_MIN_CONNS` | `10` / `0` | pgx connection pool bounds. |
| `WINDOW_MINUTES` | `30` | Compatibility-mode default project retention (minutes) and emitter window; keep aligned with `.env`. |
| `RETENTION_INTERVAL` | `10s` | Background retention sweep interval. |
| `SESSION_TTL` | `168h` | Console session lifetime (Go duration). |
| `BCRYPT_COST` | `12` | Password hashing cost. |
| `COOKIE_SECURE` | `false` | Set `true` behind HTTPS so session cookies get `Secure`. |
| `CORS_ORIGINS` | `*` | Comma-separated allowed browser origins; set explicit origins in production. |
| `BOOTSTRAP_EMAIL` / `BOOTSTRAP_PASSWORD` / `BOOTSTRAP_NAME` | empty | Optional first admin created on startup when auth is enabled and the email does not exist. Password 8+ chars, max 72 bytes. |
| `TRACED_VERSION` | `dev` | Build version stamped into the API image and shown by `/api/v1/meta`, `/metrics`, and the console footer. |
| `TARGET_URL`, `WORKERS`, `RATE_PER_WORKER`, `BATCH_SIZE`, `DURATION`, `OUT_OF_ORDER_PROB`, `VERIFY` | see `.env.example` | Official v1 emitter/verifier settings. |

## Self-hosting in production

Traced runs on a single host with Docker Compose, or with an external/managed PostgreSQL database
by setting `DATABASE_URL`. Before exposing it publicly:

1. **Set a strong Postgres password before first start**, then enable auth
   (`AUTH_ENABLED=true`) with a strong bootstrap password; clear `BOOTSTRAP_*` once you have
   created your admin, if you prefer.
2. **Terminate TLS** with Caddy/Traefik/nginx in front of `localhost:8081`, set
   `COOKIE_SECURE=true`, and set `CORS_ORIGINS=https://traces.example.com`.
3. **Restrict published ports** to loopback (`127.0.0.1:8081:80`, optionally
   `127.0.0.1:8080:8080`).
4. **Back up Postgres** with `pg_dump -Fc`, store dumps and `.env` separately and securely, and
   test restores. The full procedure is in
   [Self-hosting → Backups and restores](docs/self-hosting.md#backups-and-restores).
5. **Restrict `/metrics`** at your reverse proxy if you do not want it public; it has no built-in
   auth and contains counters/version, not trace data.
6. **Upgrade safely** — take a backup, pull/build the new version, optionally run
   `docker compose run --rm api migrate` when `AUTO_MIGRATE=false`, and check `/ready`.

See [Self-hosting and operations](docs/self-hosting.md) for production hardening, Postgres
connection guidance, backups/restores, and upgrades, and the [Operations runbook](docs/operations.md)
for day-two health checks, metrics, and failure modes.

## API reference

All JSON uses `snake_case`; errors have the shape `{"error":"message"}`. The interactive API
reference at `/docs/` and [`spec/openapi.yaml`](spec/openapi.yaml) document the original v1
contract; [the API guide](docs/api.md) also documents every v2 endpoint.

### Authentication at a glance

| Mode | Ingestion | Trace reads | Management API |
|---|---|---|---|
| `AUTH_ENABLED=false` | No credentials; fixed default project | No credentials; fixed default project | `403` (except listing the default project) |
| `AUTH_ENABLED=true` | `X-API-Key: trc_...` or `Authorization: Bearer trc_...` with `ingest` | Same header with `read`, or a browser session on v2 project routes | Browser session cookie only |

A v2 URL's project ID must match the API key's project; keys never grant access to another
project. API keys cannot call management endpoints. Sessions are stored server-side; passwords
are bcrypt hashed; API keys are stored as prefix + SHA-256 hash.

### Endpoints

| Endpoint | Behaviour |
|---|---|
| `GET /health`, `GET /ready`, `GET /metrics` | Liveness, storage readiness (`503` when Postgres is unreachable), Prometheus metrics. |
| `POST /spans` | Validate and store a batch of 1–500 spans; stale spans (older than retention cutoff) are dropped silently. Re-sending a fresh `(trace_id, span_id)` replaces the old span. `202 {"status":"ok"}`. |
| `GET /traces`, `GET /traces/{trace_id}` | v1-compatible read API: rooted trace summaries (newest first) and span detail. Under auth, accepts a `read` key or a session. |
| `POST /v1/traces` | OTLP/HTTP trace export: `application/x-protobuf` or `application/json`, optional gzip, up to 10,000 spans per request, whole-request atomic validation. |
| `GET /api/v1/projects/{id}/traces`, `/traces/{trace_id}` | v2 project-scoped reads with `service`, `status`, `min_duration_ms`, `include_incomplete`, time bounds (`after`/`before`), and opaque cursor pagination; detail includes `incomplete` and rootless traces. |
| `POST /api/v1/auth/{login,logout}`, `GET /api/v1/auth/me` | Session login/logout and current-user info. |
| `GET /api/v1/tenants`, `GET/POST /api/v1/projects`, `GET/PATCH /api/v1/projects/{id}` | Workspace/project listing and management (session-only, role-enforced). |
| `GET/POST /api/v1/projects/{id}/api-keys`, `DELETE /api/v1/projects/{id}/api-keys/{key_id}` | List/create/revoke project API keys; creation returns plaintext `key` once. |
| `GET /api/v1/meta` | `{"auth_enabled":bool,"version":"..."}` — safe to call without auth. |

### Trace and span semantics

- **Out-of-order assembly:** spans are accepted in any order; a child can arrive before its
  parent; there is no parent lookup on write. A trace is visible in the default list once a root
  span exists; rootless traces are stored and flagged `incomplete`.
- **Root selection:** earliest root `start_time`, then lexicographically smallest span ID.
  `duration_ms` is `max(end_time) - min(start_time)` in milliseconds; trace `status` is `error` if
  any span is `error`, otherwise `ok`.
- **Deduplication:** `span_count` counts distinct stored spans; re-sending a span replaces it
  rather than double-counting.
- **Retention boundary:** `cutoff = now - retention_seconds`. Ingest drops `start_time < cutoff`;
  reads filter inclusively (`start_time >= cutoff`); the sweeper deletes anchors strictly older
  than the cutoff. A trace at exactly the cutoff is retained.
- **Validation:** body limit 32 MiB decoded; all-or-nothing batch validation; JSON errors
  `{"error":"..."}`; status codes `400` validation, `401` credentials, `403` forbidden,
  `404` not found/inaccessible, `409` duplicate, `415` OTLP media type, `413` body too large,
  `500` internal.
- **IDs:** native APIs accept UUIDs or OpenTelemetry 32-hex trace / 16-hex span IDs, normalised to
  lowercase; OTLP protobuf bytes become lowercase hex. Native and OTLP spans for the same trace
  assemble together.

## Architecture

```text
Browser / exporters (native JSON, OTLP protobuf/JSON, gzip)
                  │
                  ▼
        nginx :8081 (console SPA, /docs/, /openapi.yaml, API proxy) ──► api :8080
                                                                          │
                         httpapi (routes, auth/session/key resolution, scopes, management,
                                  OTLP decoding, validation DTOs, metrics, CORS, recovery)
                             │
                             ▼
                         app.Service / app.IdentityService / app.RetentionWorker
                             │ ports.TraceRepository · ports.IdentityRepository · RetentionSweeper
                             ▼
                         postgres.Store (pgx pool, embedded migrations, transactions,
                                         per-trace advisory locks, trace summary recompute)
                             │
                             ▼
                         PostgreSQL 16 (volume traced-pgdata)
```

Repository layout:

| Path | Responsibility |
|---|---|
| `server/internal/domain` | Types, validation, IDs, scopes, roles, retention helpers |
| `server/internal/ports` | Repository, sweeper, identity, and clock interfaces |
| `server/internal/app` | Ingestion/query use cases, identity/RBAC, retention worker |
| `server/internal/adapters/postgres` | Migrations and project-scoped stores; integration tests gated on `TRACED_TEST_DATABASE_URL` |
| `server/internal/adapters/memory` | In-memory repository for tests and non-DB auth-off development |
| `server/internal/adapters/httpapi` | v1/v2/OTLP/auth/management HTTP layer and metrics |
| `server/internal/config` | Environment parsing and validation |
| `server/cmd/traced` | Server/CLI composition (`serve`, `migrate`, `admin ...`, `version`) |
| `web/` | Console ES modules, styles, local fonts, and nginx config |
| `sdk/python/`, `examples/` | Optional buffered Python exporter and Python/OTLP examples |
| `docs/` | User, operator, API, and development documentation |
| `dashboard/`, `emitter/`, `spec/`, `match_README.md` | Official v1 harness files, kept unchanged |

Batch ingest upserts spans and recomputes trace summaries in a single transaction using sorted
per-trace advisory transaction locks, keeping concurrent ingestion of the same trace consistent.
The retention sweeper runs on an interval and takes a database advisory lock so multiple API
replicas do not duplicate sweeps.

## Administration CLI

The `traced` binary exposes `serve` (default), `migrate`, `version`, and an `admin` command group
for break-glass operations. With Compose:

```bash
docker compose run --rm api version
docker compose run --rm api migrate
docker compose run --rm api admin help

# First admin (or initial setup when not using BOOTSTRAP_*)
docker compose run --rm api admin bootstrap --email admin@example.com --password 'change-me-now' --name Admin
docker compose run --rm api admin list-tenants
docker compose run --rm api admin list-projects --tenant-id <tenant-uuid>

# Manage projects, users, and keys
docker compose run --rm api admin create-project --tenant-id <tenant-uuid> --name billing --retention 7d
docker compose run --rm api admin update-project --project-id <project-uuid> --retention forever
docker compose run --rm api admin create-api-key --project-id <project-uuid> --name ci --scopes ingest,read
docker compose run --rm api admin create-user --email dev@example.com --password password123 --name Dev --tenant-name Dev
docker compose run --rm api admin add-user --tenant-id <tenant-uuid> --email viewer@example.com --password password123 --role viewer
```

`create-project` defaults to 30-day retention; retention accepts values such as `7d`, `720h`, or
`forever`. Admin CLI commands connect via `DATABASE_URL` and apply migrations before acting.
Full CLI and role details are in [docs/api.md](docs/api.md#cli-administration).

## Development and tests

Every push to `main` and every pull request runs [`.github/workflows/ci.yml`](.github/workflows/ci.yml):
`go vet` and race tests with PostgreSQL integration, Python SDK tests, console JavaScript syntax
checks, Compose config validation, and an API image build without pushing. Run the same checks
locally:

```bash
make test              # go test ./...
make test-race         # go test -race ./...
make vet               # go vet ./...
make sdk-test          # Python SDK stdlib unittest suite
make test-integration  # Postgres adapter tests; set TRACED_TEST_DATABASE_URL
make emit              # official end-to-end emitter + verifier (server must be up)
```

Run the PostgreSQL integration tests against a disposable database:

```bash
docker run -d --name traced-test-pg -p 127.0.0.1:55432:5432 \
  -e POSTGRES_USER=traced -e POSTGRES_PASSWORD=traced -e POSTGRES_DB=traced postgres:16-alpine
TRACED_TEST_DATABASE_URL='postgres://traced:traced@127.0.0.1:55432/traced?sslmode=disable' \
  make test-integration
```

Run the Go server without Docker (with a reachable Postgres):

```bash
export DATABASE_URL='postgres://traced:traced@127.0.0.1:5432/traced?sslmode=disable'
cd server
go run ./cmd/traced                 # AUTH_ENABLED=false by default
AUTH_ENABLED=true BOOTSTRAP_EMAIL=admin@example.com BOOTSTRAP_PASSWORD=password123 \
  go run ./cmd/traced
```

The console is static files under `web/` with no build step; the bundled nginx config proxies the
API on the same origin. The official verifier's success line is:

```text
INFO verification summary expected=... found=... missing=0 span_mismatches=0
INFO all checks passed
```

See the [development guide](docs/development.md) for architecture conventions, migrations, and
testing details.

## Docker image and releases

CI never publishes an image. Publishing is a separate, tag-only workflow
([`.github/workflows/release.yml`](.github/workflows/release.yml)): pushing a `v*` tag re-runs the
Go (including PostgreSQL integration) and Python tests, then publishes the API/CLI image to GitHub
Container Registry for `linux/amd64` and `linux/arm64`:

```text
ghcr.io/igboke/traced:<version>    # e.g. v2.0.0, v2.0, 2.0.0, latest
```

### Cutting a release

Do this only when you are ready to publish an image:

```bash
# 1. Merge everything to main and wait for CI to pass.
git checkout main
git pull --ff-only

# 2. Create an annotated semantic-version tag and push the commit + tag.
git tag -a v2.0.0 -m "Traced v2.0.0"
git push origin main
git push origin v2.0.0
```

Pushing the tag triggers the release workflow; do not push the tag if you are not ready to
publish to GHCR. Use pre-release tags such as `v2.1.0-rc.1` when testing the pipeline; `latest` is
only updated for stable tags. There is intentionally no deploy/CD workflow — deploying the image
to a server is a manual step using Compose and the guidance in
[Self-hosting](docs/self-hosting.md).

The server [`Dockerfile`](server/Dockerfile) takes a `VERSION` build arg stamped into the binary
and runs as a non-root user. To deploy from a published image, point the `api` service in your
Compose file at `image: ghcr.io/igboke/traced:<tag>` instead of `build:` and keep the same
environment and `depends_on: db`. The API/CLI image contains the Go binary; the console is static
files plus the nginx config under `web/`, so deploy those alongside your Compose file or from a
checkout. See [Self-hosting → Published Docker image](docs/self-hosting.md#published-docker-image)
for details.

## Troubleshooting

| Symptom | Likely fix |
|---|---|
| `POST /spans` or `/v1/traces` returns `202`/`200` but no trace appears | `start_time` is older than the project's retention cutoff (use current Unix nanoseconds; the compat default project uses 30 minutes), you are looking at a different project, or the trace is rootless — enable **Include incomplete traces** or query `include_incomplete=true`. |
| `401` on ingest or read | Auth is enabled and the key is missing/revoked; send `X-API-Key: trc_...` or `Authorization: Bearer trc_...`. |
| `403` with a valid key | Key lacks `ingest`/`read` for this operation, or the v2 URL project ID differs from the key's project. |
| `AUTH_ENABLED=true` API exits or `/ready` returns `503` | Postgres is missing/unreachable or credentials changed; check `docker compose logs api db` and the Postgres password caveat in [Enable accounts](#2-enable-accounts-and-create-a-project-key). |
| Management pages return `403` / no login screen | Auth is off (`AUTH_ENABLED=false`). Follow [Enable accounts](#2-enable-accounts-and-create-a-project-key). |
| Console assets or deep links return `404` | `web/` is not mounted or the bundled nginx config is not in use; recreate nginx after a checkout/merge with `docker compose up -d --force-recreate nginx`. |
| `make emit` reports missing traces | `WINDOW_MINUTES` in `.env` must match the API; do not restart the API during the 60s run. See [Operations runbook](docs/operations.md). |

The full failure-mode table, logs, metrics, and recovery steps are in the
[operations runbook](docs/operations.md).

## Limits and roadmap

Deliberate current limits, documented rather than hidden:

- OTLP is **HTTP only**; gRPC OTLP is not implemented.
- OTLP span events, links, scope metadata, `kind`, and resource attributes other than
  `service.name` are not stored.
- No SSO/OAuth, password-reset UI, audit log, rate limiting, or billing.
- Migrations are forward-only; rollback means restoring a backup and running the older binary.
- Trace summaries are recomputed per ingest transaction; write amplification grows with the
  number of spans in a touched trace. This favors a simple correctness argument for normal trace
  sizes.
- The console is deployed as static files; there is no separate published console image yet.
- Compose defaults to an insecure local Postgres password and auth-off mode; both must be
  changed/understood before public exposure.

Natural next steps: OTLP gRPC, incremental summary updates, console packaging, key-rotation UI,
user/password self-service, audit logging, rate limiting, and PostgreSQL load/soak benchmarks.

## Preserving v1 harness compatibility

`dashboard/`, `emitter/`, `spec/`, and `match_README.md` are official challenge files, vendored
unchanged. The default `AUTH_ENABLED=false` mode maps all requests to a fixed default
tenant/project whose retention is `WINDOW_MINUTES`, keeps the v1 endpoints and response shapes,
and lets `make up` / `make emit` pass the official verifier. The v2 additions are additive:
PostgreSQL persistence, auth/management, OTLP, metrics, readiness, the custom console served at
`http://localhost:8081`, and the docs page from `dashboard/docs` still at `/docs/`.

## Contributing

Issues and pull requests are welcome. Before opening a PR:

1. Run `make test`, `make sdk-test`, and (with `TRACED_TEST_DATABASE_URL` set)
   `make test-integration`.
2. If you change ingestion, read semantics, response shapes, or retention in compatibility mode,
   run `make up && make emit` and confirm `missing=0 span_mismatches=0` / `all checks passed`.
3. Keep the official harness files (`emitter/`, `dashboard/`, `spec/openapi.yaml`,
   `match_README.md`) unchanged.
4. Update the relevant page in [`docs/`](docs/README.md) for user-facing changes, and keep
   [`TRADEOFFS.md`](TRADEOFFS.md) at or below 1000 words.

## License

[MIT](LICENSE).
