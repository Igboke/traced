# Operations runbook

This runbook covers day-two operation of a self-hosted Traced stack: health checks, logs,
metrics, common failures, retention, backups, and recovery. See
[Self-hosting](self-hosting.md) for configuration, TLS, and production hardening.

## Service topology and ports

| Service | Host port | Health endpoint | Purpose |
|---|---|---|---|
| `nginx` | `8081` (→ container 80) | `GET /health` (proxied) | Console, docs, API proxy |
| `api` | `8080` | `GET /health`, `GET /ready` | Go API, OTLP receiver, retention sweeper |
| `db` | not published | `pg_isready` | PostgreSQL 16 with volume `traced-pgdata` |

Check everything at once:

```bash
docker compose ps
curl -sS http://localhost:8080/health
curl -sS http://localhost:8080/ready
curl -sS http://localhost:8081/api/v1/meta
```

Expected:

- `/health` → `{"status":"ok"}` while the API process is alive.
- `/ready` → `{"status":"ready"}` when the store is reachable; `503 {"status":"not ready"}`
  when Postgres is unreachable or migrations have not completed. Use `/ready` for load balancer
  and orchestrator readiness checks, `/health` only for liveness.
- `/api/v1/meta` → `{"auth_enabled":false,"version":"dev"}` (version matches your build).
- Compose marks `api` healthy only after `/health` succeeds; `nginx` depends on `api` being
  healthy and `api` depends on `db` being healthy.

## Logs

All services log to stdout/stderr; Docker rotates based on daemon config.

```bash
docker compose logs -f nginx api db
docker compose logs --tail=100 api
docker compose logs db | grep -i 'error\|fatal'
```

The API uses structured `slog` text logs. Startup lines include:

```text
msg="database migrations applied" count=1
msg="traced api starting" port=8080 version=v2.0.0 storage=postgres auth_enabled=true window_minutes=30
```

Request failures log the internal error at `level=ERROR msg="request failed with internal error"`
and return a generic `500` to clients. Malformed client input does not log at error level.

## Metrics and monitoring

`GET /metrics` (API `:8080` and proxied through nginx) exports Prometheus text format:

- `traced_http_requests_total{method,status}` — counter of HTTP requests by method and status.
- `traced_ingest_calls_total` — ingestion calls processed.
- `traced_ingest_spans_total` and related ingest counters (accepted, dropped, OTLP/native).
- `traced_build_info`/version gauge where exposed.

Example Prometheus scrape config:

```yaml
scrape_configs:
  - job_name: traced
    static_configs:
      - targets: ["127.0.0.1:8080"]
```

Protect `/metrics` at your reverse proxy if needed; there is no built-in auth on it (it does
not contain secrets or user data, only counts and version).

Useful queries/alerts:

- `rate(traced_http_requests_total{status=~"5.."}[5m]) > 0` — server errors.
- `rate(traced_ingest_spans_total[5m])` — ingestion throughput.
- Watch `/ready` from outside for database outages.
- Postgres: `pg_database_size('traced')`, long-running transactions, disk space on the
  volume, and replication/backup freshness.

## Common failure modes

| Symptom | Likely cause | Resolution |
|---|---|---|
| `api` exits with `AUTH_ENABLED=true requires DATABASE_URL and PostgreSQL` | Auth mode without a database | Set `DATABASE_URL` (Compose provides it) or switch to `AUTH_ENABLED=false`. |
| `api` unhealthy, `/ready` 503 | Postgres not started/healthy, wrong DSN, migrations failing | `docker compose ps db`, `docker compose logs db api`; check `POSTGRES_*`/`DATABASE_URL` and credentials; if password changed after volume creation, recreate volume or alter the role password. |
| `docker compose exec db psql` login fails | `POSTGRES_USER`/`POSTGRES_PASSWORD` mismatch or existing volume retained old password | Use correct user/password; `ALTER ROLE ... WITH PASSWORD` or remove/recreate `traced-pgdata` for local resets. |
| Login fails with `401` | Wrong password/email, or auth disabled | Check `AUTH_ENABLED`, reset by creating a new admin via CLI or from backup; in auth-off mode login UI intentionally shows guidance. |
| API returns `403` for all management routes | `AUTH_ENABLED=false` | Expected; enable auth with Postgres to manage workspaces/projects/keys. |
| Management route `403` for a member | Role lacks permission (viewer cannot issue keys; member cannot edit projects) | Use an owner/admin for project settings; grant appropriate role. |
| `401` on ingestion/read with key | Missing/revoked key, auth enabled but no header, or wrong header format | Send `X-API-Key: trc_...` or `Authorization: Bearer trc_...`; check the key belongs to the intended project and has the needed scope. |
| `403` on ingestion/read with valid key | Key lacks `ingest` or `read`, or v2 URL project differs from key project | Issue a key with the needed scope for the correct project. |
| Traces disappear after some time | Retention window | Check project `retention_seconds` (default 30 days for new projects; default compat project uses `WINDOW_MINUTES`). Emitter/verifier requires matching `WINDOW_MINUTES`. |
| Old spans rejected/never appear | Span `start_time` older than retention cutoff (stale ingestion drop) | Send current timestamps or set project retention appropriately (CLI/API/console). |
| `make emit` verifier reports missing traces | Emitter and API `WINDOW_MINUTES` mismatch, or API restarted during run | Ensure `.env` `WINDOW_MINUTES` matches API env; don't restart during run; use a quiet DB or expect extra traces are fine (`missing=0`, `span_mismatches=0` matter). |
| `/docs/` or `/openapi.yaml` 404 | nginx mounts missing or wrong paths | Compose mounts `dashboard/docs` to `/usr/share/nginx/docs` and `spec/openapi.yaml` to `/spec/openapi.yaml`; verify paths and reload nginx. |
| Deep link like `/p/<id>/traces` 404 | SPA history fallback missing | Use bundled `web/nginx/nginx.conf` `try_files ... /index.html`. |
| OTLP `415` | Unsupported content type | Use `application/x-protobuf` (or none, defaults to protobuf) or `application/json`. |
| OTLP `400` with gzip error | Bad `Content-Encoding` or corrupt gzip | Send valid gzip body with `Content-Encoding: gzip` (no other encodings supported). |
| `413` or `400 request body is too large` | Body > 32 MiB decoded | Reduce batch size; gzip helps but decoded limit still applies. |
| Python SDK `close()` raises `TracedError` | Background flush failed (network/non-2xx) and no `on_error` handler was set | Check `TRACED_URL`, API key, and server logs; set `on_error` to log failures; failed batches are requeued for retry on next flush. |
| Console table is empty | No traces in retention, filters applied, or only rootless traces exist | Click Reset, clear `include_incomplete`, confirm recent ingest and correct project. |
| Browser shows API errors after enabling auth | Old anonymous session or `CORS_ORIGINS` misconfigured for separate origins | Sign in again; use same-origin console via nginx or set explicit `CORS_ORIGINS` matching console origin and `COOKIE_SECURE` for HTTPS. |

## Retention and storage

- Each project's `retention_seconds` is nullable: `NULL` means forever; a positive number is
  an event-time window.
- Ingestion drops spans older than the cutoff; reads filter with inclusive cutoff; a
  background sweeper every `RETENTION_INTERVAL` (default 10s) deletes expired trace anchors
  and cascading spans. In Postgres multi-replica deployments the sweeper takes a Postgres
  advisory lock, so only one replica sweeps at a time.
- Changing retention takes effect for queries immediately and sweeping on the next tick. It
  does not rewrite already-deleted data; shortening retention can make old traces vanish on
  next read/sweep.
- Check storage size and largest tables:

```sql
SELECT pg_size_pretty(pg_total_relation_size('spans')) AS spans,
       pg_size_pretty(pg_total_relation_size('traces')) AS traces,
       pg_size_pretty(pg_database_size('traced')) AS database;
SELECT count(*) AS spans, count(DISTINCT (project_id, trace_id)) AS traces FROM spans;
```

If disk usage grows unexpectedly despite retention, check that the sweeper is running (API
logs have no errors, `RETENTION_INTERVAL` valid, no orphaned projects with `retention_seconds`
NULL intended forever).

## Backup and restore drills

Follow [Self-hosting → Backups and restores](self-hosting.md#backups-and-restores). A backup
is only useful if restores are tested:

1. Take a dump: `docker compose exec -T db pg_dump -U traced -d traced -Fc > backup.dump`.
2. Start an ephemeral verification Postgres, restore, and run:
   `SELECT count(*) FROM spans; SELECT count(*) FROM projects;`.
3. Check login works and the console lists traces for a known project.

The dump includes password hashes and API key hashes — store it encrypted and restrict access.

## Upgrades and rollback

1. Back up Postgres first.
2. Pull/build the new version with `TRACED_VERSION` set to the tag.
3. If `AUTO_MIGRATE=false`, run `docker compose run --rm api migrate`.
4. Start the API; wait for healthy; check `/ready` and login.
5. Rollback means restoring the matching pre-upgrade dump and running the older binary;
   migrations are forward-only and there are no automatic down migrations.

## Resetting a local stack

Destroy all data including the Postgres volume:

```bash
docker compose down -v
```

Use this only for disposable local environments. For production, restore from backup instead.

## Security checklist

- Do not expose `AUTH_ENABLED=false` to the internet.
- Change `POSTGRES_PASSWORD` before first start and keep `.env` out of version control.
- Terminate TLS in front of nginx; set `COOKIE_SECURE=true`.
- Use explicit `CORS_ORIGINS` in production.
- Rotate API keys by creating a new key, deploying it, then revoking the old key.
- Limit who can reach `/metrics` and the Docker/Postgres host.
- Keep dependencies and base images updated; rebuild and redeploy deliberately.
