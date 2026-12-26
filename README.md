# Traced

An open-source, self-hosted tracing platform for distributed and non-distributed applications.
Traced accepts spans out of order, assembles them into traces, persists them in PostgreSQL with
per-project retention, accepts native JSON and OpenTelemetry OTLP/HTTP (protobuf or JSON,
optional gzip), and ships a custom browser console plus a multi-tenant management API.

Written in Go 1.26, with a vanilla-JavaScript console (no build step) and an optional thin
standard-library Python exporter SDK.

## Features

- **Durable PostgreSQL storage** — batch upsert of spans and trace summaries in one
  transaction, with project-scoped queries and indexed trace listing.
- **Out-of-order trace assembly** — children can arrive before parents; a trace appears in the
  default list once it has a root span (rootless "incomplete" traces are kept and queryable).
- **Multi-tenancy and auth** — workspaces (tenants), users with roles, projects with isolated
  trace data, and project API keys with `ingest`/`read` scopes (prefix + SHA-256 hash stored;
  plaintext shown once). Passwords are bcrypt hashed; sessions use HttpOnly cookies.
- **Per-project retention** — keep forever (`retention_seconds: null`), or an event-time window
  applied at ingest, query, and a background sweeper (advisory-locked for multi-replica safety).
- **Polyglot ingestion** — native `POST /spans` (v1-compatible) plus OTLP/HTTP
  `POST /v1/traces` for any OpenTelemetry SDK or Collector.
- **Custom console** — trace list with filters and duration rails, trace detail with a tree
  waterfall and span inspector, project/key/settings management, local self-hosted fonts.
- **Two modes** — frictionless auth-off compatibility mode for local evaluation and the
  official v1 harness, and `AUTH_ENABLED=true` multi-tenant mode backed by PostgreSQL.
- **Operations** — `/health`, `/ready`, Prometheus `/metrics`, embedded forward-only
  migrations, CLI administration, Docker Compose deployment, GHCR multi-arch release builds.

## Quick start

Prerequisites: Docker with Compose. Go 1.26 is only needed for tests or running the API outside
Docker; Python 3.9+ for the optional SDK.

```bash
make up          # builds/starts db (Postgres), api (:8080), nginx console (:8081)
curl -s http://localhost:8080/health
curl -s http://localhost:8080/ready
make emit        # official v1 emitter + verifier (60s default run)
make logs        # follow nginx, api, db logs
make down        # stop everything (add -v via docker compose to delete data)
```

- Console: <http://localhost:8081> — opens directly into the default project when
  `AUTH_ENABLED=false` (the default).
- Interactive API docs: <http://localhost:8081/docs>; OpenAPI: <http://localhost:8081/openapi.yaml>.
- Send a first trace:

```bash
PYTHONPATH=sdk/python python3 examples/python/quickstart.py
python3 examples/otlp/otlp_http.py
```

Without `make`:

```bash
cp .env.example .env
docker compose up -d --build
docker compose --profile tools run --rm emitter
docker compose down
```

### Enable accounts and multi-tenancy

Edit `.env`:

```dotenv
AUTH_ENABLED=true
POSTGRES_PASSWORD=change-me
BOOTSTRAP_EMAIL=admin@example.com
BOOTSTRAP_PASSWORD=change-me-now
BOOTSTRAP_NAME=Admin
```

Restart with `docker compose up -d --build` (recreate the `api` container so it reads the new
environment). On startup the API applies embedded migrations and idempotently creates the first
owner, workspace, and a default project with 30-day retention. Sign in at
<http://localhost:8081/login>, create projects, configure retention, and issue scoped API keys.

> Do not expose an `AUTH_ENABLED=false` instance publicly: anyone can read and write the default
> project.

## Documentation

| Guide | Contents |
|---|---|
| [Documentation index](docs/README.md) | Concepts, modes, repository map |
| [Getting started](docs/getting-started.md) | First trace, console tour, auth setup, harness |
| [Self-hosting and operations](docs/self-hosting.md) | VPS deployment, Postgres connection, backups/restores, migrations, upgrades, hardening |
| [API reference](docs/api.md) | Endpoints, auth/scopes/roles, filters, cursor pagination, errors, CLI |
| [OTLP/HTTP ingestion](docs/otlp.md) | Collector/SDK setup, formats, attribute mapping, validation |
| [Python SDK](docs/python-sdk.md) | Buffered exporter, context linking, retries, configuration |
| [Operations runbook](docs/operations.md) | Health, logs, metrics, failure modes, retention, recovery |
| [Development guide](docs/development.md) | Code layout, tests (incl. Postgres integration), console conventions, migrations |
| [`TRADEOFFS.md`](TRADEOFFS.md) | Architectural tradeoffs and limits (v1 reflection) |

## Configuration

Copy [`.env.example`](.env.example) to `.env` and adjust. Full descriptions live in
[docs/self-hosting.md](docs/self-hosting.md#environment-reference); the most important values:

| Variable | Default | Notes |
|---|---|---|
| `AUTH_ENABLED` | `false` | `true` enables accounts/workspaces/projects/scoped keys; requires PostgreSQL. |
| `DATABASE_URL` | built from `POSTGRES_*` in Compose | PostgreSQL DSN. In auth-off mode, an empty value falls back to in-memory storage. |
| `POSTGRES_USER` / `POSTGRES_PASSWORD` / `POSTGRES_DB` | `traced` / `traced` / `traced` | Compose Postgres service; change the password. |
| `AUTO_MIGRATE` | `true` | Apply embedded migrations on API startup. |
| `WINDOW_MINUTES` | `30` | Compatibility-mode default project retention (minutes) and emitter window; keep aligned with `.env`. |
| `RETENTION_INTERVAL` | `10s` | Background retention sweep interval. |
| `SESSION_TTL` | `168h` | Console session lifetime. |
| `BCRYPT_COST` | `12` | Password hashing cost. |
| `COOKIE_SECURE` | `false` | Set `true` behind HTTPS. |
| `CORS_ORIGINS` | `*` | Comma-separated allowed browser origins; set explicit origins in production. |
| `BOOTSTRAP_EMAIL` / `BOOTSTRAP_PASSWORD` / `BOOTSTRAP_NAME` | empty | Optional first admin created on startup when auth is enabled and email does not exist. |
| `TRACED_VERSION` | `dev` | Build version stamped into the API image and shown by `/api/v1/meta`, `/metrics`, console. |
| `TARGET_URL`, `WORKERS`, `RATE_PER_WORKER`, `BATCH_SIZE`, `DURATION`, `OUT_OF_ORDER_PROB`, `VERIFY` | see `.env.example` | Official v1 emitter settings. |

## API overview

The original contract is in [`spec/openapi.yaml`](spec/openapi.yaml); see
[docs/api.md](docs/api.md) for all v2 endpoints.

| Endpoint | Behaviour |
|---|---|
| `GET /health`, `GET /ready`, `GET /metrics` | Liveness, storage readiness, Prometheus metrics. |
| `POST /spans` | Validate and store a batch of 1–500 spans; stale spans (older than retention cutoff) dropped silently. Fresh span with duplicate `(trace_id, span_id)` replaces the old one. `202 {"status":"ok"}`. |
| `GET /traces`, `GET /traces/{trace_id}` | v1-compatible read API: rooted trace summaries (newest first) and full span detail. Under auth, accepts a `read` API key or a session. |
| `POST /v1/traces` | OTLP/HTTP trace export: `application/x-protobuf` or `application/json`, optional `Content-Encoding: gzip`, up to 10,000 spans per request; atomic validation. |
| `GET /api/v1/projects/{id}/traces`, `/traces/{trace_id}` | v2 project-scoped reads with `service`, `status`, `min_duration_ms`, `include_incomplete`, time bounds, and cursor pagination. |
| `/api/v1/auth/{login,logout,me}` | Session login/logout and current-user info. |
| `/api/v1/tenants`, `/api/v1/projects`, `/api/v1/projects/{id}/api-keys` | Management API (session-only), role-enforced; see roles in docs/api.md. |
| `GET /api/v1/meta` | `{"auth_enabled":bool,"version":"..."}`. |

Native IDs accept both v1 UUIDs and OpenTelemetry hex IDs (32-hex trace, 16-hex span), and are
normalised to lowercase so native and OTLP spans for the same trace assemble together.

Key behaviours preserved from v1:

- Spans are accepted in any order; a child can arrive before its parent; no parent lookup on
  write. Traces are visible in the default list once a root span exists.
- `span_count` counts distinct stored spans; re-sending a span replaces it rather than
  double-counting.
- Trace `status` is `"error"` if any span in the trace is `"error"`, otherwise `"ok"`.
- Root selection: earliest root `start_time`, then lexicographically smallest span ID.
- Retention uses event time: `cutoff = now - retention_seconds`; a span/trace at exactly the
  cutoff is retained. Ingest drops `start_time < cutoff`; reads filter inclusively; the sweeper
  deletes anchors strictly older than the cutoff.
- Request body limit is 32 MiB; all-or-nothing batch validation; JSON errors `{"error":"..."}`.

## How it works

```text
Browser / exporters (native JSON, OTLP protobuf/JSON, gzip)
                  │
                  ▼
        nginx :8081 (console SPA, /docs, /openapi.yaml, API proxy) ──► api :8080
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

- **`server/internal/domain`** — types, validation, IDs, scopes, roles, retention helpers.
- **`server/internal/ports`** — repository/sweeper/clock interfaces.
- **`server/internal/app`** — ingestion/query use cases, identity/RBAC, retention worker.
- **`server/internal/adapters/postgres`** — migrations and project-scoped stores; integration
  tests gated on `TRACED_TEST_DATABASE_URL`.
- **`server/internal/adapters/memory`** — in-memory repository for tests and non-DB auth-off dev.
- **`server/internal/adapters/httpapi`** — v1/v2/OTLP/auth/management HTTP layer.
- **`server/internal/config`** — environment parsing and validation.
- **`server/cmd/traced`** — server/CLI composition (`serve`, `migrate`, `admin ...`, `version`).
- **`web/`** — console ES modules, styles, local fonts, nginx config.
- **`sdk/python/`**, **`examples/`** — optional buffered Python exporter and OTLP/SDK examples.
- **`docs/`** — user, operator, API, and development documentation.

Batch ingest upserts spans and recomputes trace summaries in a single transaction using sorted
per-trace advisory transaction locks, keeping concurrent ingestion of the same trace consistent.
The retention sweeper runs on an interval and takes a database advisory lock so multiple API
replicas do not duplicate sweeps.

## Tests and verification

```bash
make test              # go test ./...
make test-race         # go test -race ./...
make vet               # go vet ./...
make sdk-test         # Python SDK stdlib unittest suite
make test-integration  # Postgres adapter tests; set TRACED_TEST_DATABASE_URL
make emit              # official end-to-end emitter + verifier (server must be up)
```

Run the Postgres integration tests against a disposable database:

```bash
docker run -d --name traced-test-pg -p 127.0.0.1:55432:5432 \
  -e POSTGRES_USER=traced -e POSTGRES_PASSWORD=traced -e POSTGRES_DB=traced postgres:16-alpine
TRACED_TEST_DATABASE_URL='postgres://traced:traced@127.0.0.1:55432/traced?sslmode=disable' \
  make test-integration
```

The official verifier's success line is:

```text
INFO verification summary expected=... found=... missing=0 span_mismatches=0
INFO all checks passed
```

## Docker image and releases

Version tags (`v*`) trigger the GitHub Actions workflow to test Go (including PostgreSQL
integration), test the Python SDK, and publish the API/CLI image to GitHub Container Registry
for `linux/amd64` and `linux/arm64`:

```text
ghcr.io/igboke/traced:<version>    # e.g. v2.0.0, v2.0, 2.0.0, latest
```

The server [`Dockerfile`](server/Dockerfile) takes a `VERSION` build arg stamped into the
binary. See [Self-hosting → Published Docker image](docs/self-hosting.md#published-docker-image)
for running a published image with your own Compose file. The console remains static files
under `web/` with the bundled nginx config (no separate build step).

## Preserving v1 harness compatibility

`dashboard/`, `emitter/`, `spec/`, and `match_README.md` are official challenge files, vendored
unchanged. The default `AUTH_ENABLED=false` mode maps all requests to a fixed default
tenant/project whose retention is `WINDOW_MINUTES`, keeps the v1 endpoints and response shapes,
and lets `make up` / `make emit` pass the official verifier. The v2 additions are additive:
PostgreSQL persistence, auth/management, OTLP, metrics, readiness, the custom console served at
`http://localhost:8081`, and the docs page from `dashboard/docs` still at `/docs/`.

## License

[MIT](LICENSE).
