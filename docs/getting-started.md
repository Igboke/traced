# Getting started

This walkthrough starts Traced with Docker Compose in its default compatibility mode, sends
a trace, shows it in the console, and then switches to multi-tenant authentication with
PostgreSQL.

## Prerequisites

- Docker Engine with Compose v2 (`docker compose version`).
- `make` is convenient but optional.
- For running tests or the server outside containers: Go 1.26, and Python 3.9+ for the SDK.

## 1. Start the quickstart stack

```bash
make up
```

This creates `.env` from `.env.example` if needed and starts three long-running services:

| Service | Host port | What it does |
|---|---|---|
| `nginx` | `8081` | Serves the Traced console and proxies the API on the same origin |
| `api` | `8080` | Go API and OTLP receiver |
| `db` | internal only | PostgreSQL 16 with a named volume (`traced-pgdata`) |

Open <http://localhost:8081>. Because `AUTH_ENABLED=false`, the console opens directly into
the default project — no login is required, and `POST /spans` needs no credentials.

Check health directly:

```bash
curl -s http://localhost:8080/health        # {"status":"ok"}
curl -s http://localhost:8080/ready         # {"status":"ready"} when Postgres is reachable
```

`GET /ready` returns `503 {"status":"not ready"}` if PostgreSQL is unreachable.

## 2. Send your first trace

Use the console's empty-state snippet, the Python SDK, or plain `curl`. With
`AUTH_ENABLED=false`, no key header is needed:

```bash
NOW=$(date +%s%N)
curl -sS -X POST http://localhost:8081/spans \
  -H 'Content-Type: application/json' \
  -d "{\"spans\":[
    {\"trace_id\":\"4bf92f3577b34da6a3ce929d0e0e4736\",\"span_id\":\"00f067aa0ba902b7\",
     \"service\":\"checkout\",\"operation\":\"place_order\",
     \"start_time\":$NOW,\"end_time\":$((NOW+120000000)),\"status\":\"ok\",
     \"tags\":{\"http.route\":\"POST /orders\"}},
    {\"trace_id\":\"4bf92f3577b34da6a3ce929d0e0e4736\",\"span_id\":\"a2fb4a1d1a96d312\",
     \"parent_span_id\":\"00f067aa0ba902b7\",
     \"service\":\"inventory\",\"operation\":\"reserve_stock\",
     \"start_time\":$((NOW+20000000)),\"end_time\":$((NOW+90000000)),\"status\":\"ok\"}
  ]}"
```

The API responds `202 {"status":"ok"}`. Refresh the console; the trace appears as an
editorial row with its root operation, span count, duration rail, and status. Click it to
open the span tree waterfall and inspect tags, offsets, and parent links.

The default project's retention equals `WINDOW_MINUTES` (30 minutes by default) so that the
v1 rolling-window semantics and verifier stay valid. Use a timestamp near now; older spans
are dropped as stale.

### Send with the Python SDK

```bash
PYTHONPATH=sdk/python python3 examples/python/quickstart.py
```

Set `TRACED_URL=http://localhost:8081` if you prefer to go through nginx. The SDK is optional
and standard-library only; see [Python SDK](python-sdk.md).

### Send with OTLP/HTTP

```bash
python3 examples/otlp/otlp_http.py
```

Any OpenTelemetry SDK or Collector can export to `POST http://localhost:8081/v1/traces`.
Choose `http/protobuf` or `http/json`; gzip is supported. See [OTLP/HTTP ingestion](otlp.md).

## 3. Run the official emitter/verifier

The official v1 harness is preserved. From the repository root:

```bash
make emit
```

It runs for `DURATION=60s`, sends batches, then reads the API directly (`TARGET_URL`) and
prints a summary ending in `missing=0 span_mismatches=0` and `all checks passed`.

## 4. Enable accounts and multi-tenancy

Edit `.env` (or copy overrides from `.env.example`) to set:

```dotenv
AUTH_ENABLED=true
BOOTSTRAP_EMAIL=admin@example.com
BOOTSTRAP_PASSWORD=change-me-now
BOOTSTRAP_NAME=Admin
```

`AUTH_ENABLED=true` also requires `DATABASE_URL` or a Postgres connection supplied by
Compose. Compose builds `DATABASE_URL` from `POSTGRES_USER`, `POSTGRES_PASSWORD`, and
`POSTGRES_DB`. For a production/fresh install, set a strong `POSTGRES_PASSWORD` before the
first start. If you already started the quickstart stack, the volume was initialised with the
original password (`traced`): keep it for local use, recreate the volume with
`docker compose down -v`, or update the role first (then set `POSTGRES_PASSWORD` in `.env`):

```bash
docker compose exec db psql -U traced -d traced -c "ALTER ROLE traced WITH PASSWORD 'change-me';"
```

Then edit `.env` and recreate the API so it reads the new environment:

```bash
docker compose up -d --build
```

On startup the API applies embedded migrations, then creates the first owner account,
workspace, and a default project with 30-day retention if the bootstrap email does not exist
yet. The bootstrap step is idempotent.

Open <http://localhost:8081> and sign in with `BOOTSTRAP_EMAIL` / `BOOTSTRAP_PASSWORD`.
From the console you can create projects, manage retention, and issue project API keys.

To create the admin from the CLI instead of environment variables, leave
`BOOTSTRAP_EMAIL` empty while `AUTH_ENABLED=true` and run:

```bash
docker compose run --rm api admin bootstrap \
  --email admin@example.com --password 'change-me-now' --name Admin
```

The bootstrap account is created on the next startup automatically when supplied through
environment variables; the CLI works independently of startup.

## 5. Send authenticated spans

In the console, open your project → **API keys** → **Create key**, enable **Ingest** (and
optionally **Read**), and copy the `trc_...` value when it is revealed. It cannot be shown
again.

```bash
export TRACED_API_KEY='trc_...'
PYTHONPATH=sdk/python python3 examples/python/quickstart.py
```

Native ingestion accepts the key as `X-API-Key: trc_...` or
`Authorization: Bearer trc_...`. OTLP exporters usually use the header form
`Authorization=Bearer trc_...` in `OTEL_EXPORTER_OTLP_HEADERS`.

## Where next

- [Self-hosting and operations](self-hosting.md) — production hardening, TLS, backups,
  migrations, upgrades.
- [API reference](api.md) — endpoints, filters, scopes, roles, error codes.
- [OTLP/HTTP ingestion](otlp.md) — polyglot OpenTelemetry setup.
- [Python SDK](python-sdk.md) — buffered exporter and context propagation.
- [Development guide](development.md) — architecture, code layout, tests.
