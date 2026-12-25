# Traced

An implementation of the Traced span ingestion server: a small Go service that accepts
batches of spans, assembles them into traces regardless of arrival order, keeps a rolling
event-time window in memory, evicts expired data in the background, and serves the API used
by the official dashboard, emitter, and verifier.

The server is written in Go 1.26 using only the standard library. Its storage is a sharded
in-memory store with per-shard mutexes and expiry heaps.

## Quick start

Prerequisites: Docker with Compose. Go 1.26 is only needed for running the unit tests
outside Docker.

```bash
make up          # builds/starts the API (:8080) and dashboard (:8081); creates .env if missing
curl -s http://localhost:8080/health
make emit        # official emitter + verifier (60s default run)
make logs        # follow nginx and API logs
make down        # stop everything
```

- Dashboard: <http://localhost:8081> — enter `http://localhost:8080` and click **Connect**.
- API reference and interactive docs: <http://localhost:8081/docs>.

Without `make`:

```bash
docker compose up -d --build
docker compose --profile tools run --rm emitter
docker compose down
```

Local server without Docker:

```bash
cd server
go test ./...
go run ./cmd/traced             # listens on :8080, WINDOW_MINUTES defaults to 30
```

## Configuration

| Variable | Default | Used by | Notes |
|---|---|---|---|
| `PORT` | `8080` | API server | Integer 1–65535; invalid values fail startup. |
| `WINDOW_MINUTES` | `30` | API server and emitter/verifier | Positive integer minutes; the emitter and server values must match. |
| `TARGET_URL` | `http://api:8080` (`.env.example`) | Emitter | Compose service address inside the Compose network. The browser uses `http://localhost:8080`. |
| `WORKERS`, `RATE_PER_WORKER`, `BATCH_SIZE`, `DURATION`, `OUT_OF_ORDER_PROB`, `VERIFY` | see `.env.example` | Emitter | Official emitter settings. |

## API

The contract is in [`spec/openapi.yaml`](spec/openapi.yaml).

| Endpoint | Behaviour |
|---|---|
| `GET /health` | `200 {"status":"ok"}`. |
| `POST /spans` | Validate a batch of 1–500 spans and store fresh spans; valid stale spans are dropped silently. Returns `202 {"status":"ok"}` or `400 {"error":"..."}`. |
| `GET /traces` | List in-window rooted trace summaries ordered by root `start_time` descending. Supports `limit` (1–1000, default 20), `after` (inclusive), `before` (exclusive); returns `{traces, total}`. |
| `GET /traces/{trace_id}` | Full span list ordered by `start_time` ascending. `400` for invalid UUID, `404` for unknown, rootless, or expired traces. |

Key behaviours:

- Spans are accepted in any order. A child can arrive before its parent; no parent lookup is
  required on write. A trace becomes visible in list/detail only once it has a root span
  (no `parent_span_id`).
- `span_count` counts distinct stored spans; re-sending the same `(trace_id, span_id)`
  replaces the stored span instead of double-counting.
- Trace `status` is `"error"` if any span in the trace is `"error"`, otherwise `"ok"`.
- The window uses event time: `cutoff = now - WINDOW_MINUTES`, and a span/trace at exactly
  `cutoff` is still retained. Ingest drops spans with `start_time < cutoff`; list and detail
  also apply the cutoff; background eviction removes traces whose anchor is strictly older
  than the cutoff.
- All responses carry permissive CORS headers (`Access-Control-Allow-Origin: *`) and JSON
  `OPTIONS` preflights return `204`, because the dashboard is served from a different origin
  (`localhost:8081`).

## How it works

```text
POST /spans ──► httpapi (decode, validate DTOs, JSON errors, CORS, recovery)
                  │
                  ▼
               app.Service (clock + window → cutoff; stale filtering; use-case policy)
                  │ ports.TraceRepository
                  ▼
               memory.Store (64 shards by trace_id; shard mutex; trace maps; expiry heaps)
                  ▲
               app.Evictor (background goroutine, 1s ticker, context-cancelled)
```

- **`server/internal/domain`** — record types, validation rules, and sentinel errors.
- **`server/internal/ports`** — `Clock` and `TraceRepository` interfaces.
- **`server/internal/app`** — `Service` (ingest/list/get/evict policy) and `Evictor`.
- **`server/internal/adapters/httpapi`** — JSON DTOs, handlers, error mapping, CORS, recovery.
- **`server/internal/adapters/memory`** — sharded store, per-trace metadata, expiry heaps.
- **`server/internal/adapters/system`** — real wall clock.
- **`server/internal/config`** — environment parsing and validation.
- **`server/cmd/traced/main.go`** — composition root and HTTP server lifecycle.

Writes for one trace take one shard mutex, so unrelated traces do not contend. Each trace
stores flat spans in a map and derived metadata (canonical root, error count, maximum span
start, eviction anchor). When a trace's anchor changes, `{anchor, trace_id}` is pushed onto
that shard's min-heap; eviction pops entries older than the cutoff and deletes a trace only
if the popped anchor still matches the trace's current anchor (lazy invalidation).

`GET /traces` is a per-shard snapshot, not a globally atomic snapshot across all shards.
Each trace's state is atomic, and the returned `total` matches the set scanned.

## Tests and verification

```bash
make test         # go test ./...
make test-race    # go test -race ./...
make vet          # go vet ./...
make emit         # official end-to-end emitter + verifier (server must be up)
```

Tests cover domain and query validation, out-of-order assembly, aggregate trace status,
duplicate replacement, canonical root selection, list filtering/ordering/limits/totals,
detail ordering, rolling-window boundaries, orphan retention and expiry, stale heap entries,
concurrent writes/reads/eviction under the race detector, HTTP contract/error/CORS/body-limit
behaviour, and background eviction driven by a fake clock. Reproducible benchmarks for store
operations live in `server/internal/adapters/memory/store_bench_test.go`.

The official verifier's success line is:

```text
INFO verification summary expected=... found=... missing=0 span_mismatches=0
INFO all checks passed
```

## Harness changes

`dashboard/`, `emitter/`, `spec/`, and `match_README.md` are the official challenge files,
vendored unchanged. The following files were added or adjusted to run the API alongside the
harness:

- `server/` — the Go server and its `Dockerfile` and `.dockerignore`.
- `docker-compose.yml` — added the `api` service (built from `./server`, published on
  `8080`, healthcheck on `/health`) and made `emitter` depend on `api` being healthy; the
  official `nginx` and `emitter` service definitions are otherwise unchanged.
- `Makefile` — `up` now builds images and copies `.env.example` to `.env` if absent; `logs`
  includes `api`; `build` includes `api`; added `run-api`, `test`, `test-race`, and `vet`.
- `.env.example` — populated with working defaults, with `TARGET_URL=http://api:8080` for
  container-to-container access instead of an empty value.

If you copy `.env.example` to `.env` yourself, keep `TARGET_URL=http://api:8080` when using
Compose. Running the API directly on the host requires the emitter's `TARGET_URL` to point at
your host address (for example `http://host.docker.internal:8080` on Docker Desktop).

## Limits

The store is intentionally ephemeral: restarts lose data, state lives in one process, and
memory is the capacity ceiling. The API has no authentication or rate limiting and should not
be exposed publicly as-is. See [`TRADEOFFS.md`](TRADEOFFS.md) for the reasoning, measurements,
and what would break first under higher load.
