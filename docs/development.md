# Development guide

This guide explains the code layout and how to run tests, the server, and the console from a
checkout. The project is deliberately dependency-light on the frontend and standard-library-first
on the backend, while using PostgreSQL and official OTLP packages where they add real value.

## Prerequisites

- Go 1.26 for the server and tests.
- Docker with Compose for the full stack and Postgres integration tests.
- Python 3.9+ for the optional SDK and examples (no third-party packages).
- A browser for the console; there is no JavaScript build step.

## Repository layout

```text
server/
  cmd/traced/          main, CLI (serve, migrate, admin …)
  internal/domain/     pure types, validation, IDs, scopes, roles, retention helpers
  internal/ports/      interfaces (TraceRepository, RetentionSweeper, IdentityRepository)
  internal/app/        use cases: ingestion/query Service, IdentityService, retention worker
  internal/adapters/
    memory/            in-memory TraceRepository (tests, auth-off non-DB dev)
    postgres/          pgx store, embedded SQL migrations, identity + trace repos
    httpapi/           net/http routes, middleware, auth, OTLP, management, metrics
    system/            clock/ID/logging adapters
  internal/config/     environment parsing and defaults
  Dockerfile           multi-stage API/CLI image
web/                   Traced console (ES modules, CSS, local fonts, nginx config)
sdk/python/            Thin buffered Python exporter (stdlib only) + tests
examples/              Python SDK and raw OTLP examples
docs/                  User, operator, and developer documentation
spec/openapi.yaml      Official v1 OpenAPI contract (preserved for the harness)
dashboard/             Official v1 harness dashboard and API docs (preserved)
emitter/               Official v1 emitter and verifier (preserved)
```

Dependency direction is inward: `domain` has no imports of adapters; `app` depends on `ports`;
adapters implement ports; `cmd/traced` wires everything. Keep HTTP DTOs in `httpapi`, storage
queries and SQL in `postgres`, and business rules in `domain`/`app`.

## Running locally

Fastest path is Compose:

```bash
make up
make logs
```

For Go development without Docker, you still need a Postgres for persistence:

```bash
export DATABASE_URL='postgres://traced:traced@127.0.0.1:5432/traced?sslmode=disable'
cd server
go run ./cmd/traced                 # defaults to serve, AUTH_ENABLED=false
AUTH_ENABLED=true BOOTSTRAP_EMAIL=admin@example.com BOOTSTRAP_PASSWORD=password123 \
  go run ./cmd/traced
```

The server automatically applies embedded migrations when `AUTO_MIGRATE=true` (default). In
normal runs, `DATABASE_URL` is used even when `AUTH_ENABLED=false`. If `DATABASE_URL` is empty
and auth is disabled, the server falls back to the in-memory adapter (useful for local UI
experiments, but data is lost on restart).

The console is static files under `web/`. It expects the API on the same origin at `/api/...`,
`/traces`, etc. Easiest is to run the nginx service via Compose; otherwise use any static
server with a proxy, or open through the Compose nginx on port 8081.

## Tests

```bash
cd server
go test ./...
go vet ./...
go test -race ./...
```

Postgres integration tests are skipped unless `TRACED_TEST_DATABASE_URL` points at a disposable
database:

```bash
docker run -d --name traced-test-pg -p 127.0.0.1:55432:5432 \
  -e POSTGRES_USER=traced -e POSTGRES_PASSWORD=traced -e POSTGRES_DB=traced postgres:16-alpine

TRACED_TEST_DATABASE_URL='postgres://traced:traced@127.0.0.1:55432/traced?sslmode=disable' \
  go test -race ./...
```

The integration suite covers migrations, trace upsert/rootless/filter/cursor behaviour,
project isolation, eviction/retention sweeping, identity/session/API keys, and RBAC. From the
repository root, `make test-integration` runs the Postgres package with whatever
`TRACED_TEST_DATABASE_URL` is exported.

Python SDK tests use only the standard library:

```bash
make sdk-test
# or: cd sdk/python && python3 -m unittest discover -s tests -v
```

The HTTP API tests live in `server/internal/adapters/httpapi/handler_test.go` and `v2_test.go`
and run against the memory adapter with a fake clock; they cover v1 compatibility, auth/scopes,
project isolation, OTLP JSON/protobuf/gzip/all-or-nothing validation, v2 filters/cursor,
readiness, metrics, and management endpoints.

## Continuous integration and releases

- [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) runs on pushes to `main` and pull
  requests (and can be run manually): `go vet`, Go race tests with a PostgreSQL service
  (`TRACED_TEST_DATABASE_URL`), Python SDK tests, console JavaScript syntax checks, Compose
  config validation, and an API image build with `push: false`.
- [`.github/workflows/release.yml`](../.github/workflows/release.yml) is tag-only (`v*`). It
  re-runs the Go + PostgreSQL and Python tests, then publishes the multi-arch API/CLI image to
  GHCR. Tagging is the explicit publish action; do not push a `v*` tag until you want an image
  published.
- There is no deployment/CD workflow. Production rollout is manual via Compose on your host; see
  [Self-hosting](self-hosting.md) and the README's “Cutting a release” steps.

## Console conventions

`web/` is vanilla ES modules with no bundler. Views live in `web/js/views/` and export a
`renderX(container, ctx)` function; `js/app.js` handles history routing, the shell, project
selection, and session boot. `js/api.js` centralises requests and error/401 handling.
`js/util.js` formats IDs, durations, timestamps, and retention and must be used for escaping
untrusted strings via `escapeHTML`. Fonts and favicon are local under `web/assets/`.

Keep the design language: mineral-paper background, ink text, ultramarine accents, signal red
reserved for errors, deep-pine sidebar, editorial trace rows with duration rails, and a tree
waterfall plus sticky span inspector on detail pages. Avoid introducing a framework or build
step just for convenience.

## OTLP and IDs

Native IDs accept both legacy v1 UUIDs and OpenTelemetry hex IDs. Internally IDs are stored as
lowercase strings. OTLP protobuf spans map 16-byte trace IDs and 8-byte span IDs to 32/16 hex
characters; OTLP JSON has its hex IDs normalised to lowercase before unmarshalling. Keep this
normalisation if you change ingestion so native and OTLP spans for the same trace assemble
together.

## Migrations

SQL migrations are embedded in `server/internal/adapters/postgres/migrations/` via `embed` and
are forward-only. `0001_init.sql` creates tenants, users, memberships, projects, API keys,
sessions, traces, and spans with indexes. To add a migration, create the next numbered
`NNNN_name.sql` file and add tests to `postgres_test.go` (run against a fresh/empty database
or relying on the migrator's idempotent version tracking). Never edit an applied migration.

Batch ingest upserts spans and recomputes trace summaries in one transaction with sorted
per-trace advisory locks. Keep that transactional/atomic behaviour when changing storage.

## Preserving v1 compatibility

`emitter/`, `dashboard/`, `spec/openapi.yaml`, and `match_README.md` are official harness files
and intentionally unchanged. Any modifications to `/spans`, `/traces`, `/traces/{id}`,
`WINDOW_MINUTES` retention in auth-off mode, response shapes, or sorting can break the
verifier. Run the official harness before merging:

```bash
make up
make emit   # ends with "missing=0 span_mismatches=0" and "all checks passed"
```

`TRADEOFFS.md` (≤1000 words) records the reasoning behind the architecture; update it
consciously when a major tradeoff changes.
