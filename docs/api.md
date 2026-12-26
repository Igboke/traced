# API reference

All JSON responses use snake_case. Errors have the shape `{"error":"message"}`. The interactive
reference at `/docs/` and the OpenAPI file at `/openapi.yaml` document the original v1
contract; this page also covers the v2 endpoints.

Base URLs in the Compose quickstart:

- Console and same-origin API proxy: `http://localhost:8081`
- Direct API/OTLP listener: `http://localhost:8080`

## Authentication model

How a request is authorised depends on `AUTH_ENABLED`.

| Mode | Ingestion | Trace reads | Management API |
|---|---|---|---|
| `AUTH_ENABLED=false` | No credentials; fixed default project | No credentials; fixed default project | `403` (except listing the default project) |
| `AUTH_ENABLED=true` | `X-API-Key` or `Authorization: Bearer` with an `ingest`-scoped key | Same header with a `read`-scoped key, or a browser session (v2 project routes) | Browser session cookie only |

API keys are prefixed `trc_`. Only a prefix and SHA-256 hash are stored; the full value is
returned once by key creation. Keys are scoped to a single project and carry one or both
scopes:

- `ingest` — allowed to call `POST /spans` and `POST /v1/traces`.
- `read` — allowed to call `GET /traces`, `GET /traces/{trace_id}`, and the v2 project trace
  endpoints for that key's project.

A project path in a v2 URL must match the API key's project; keys never grant access to another
project.

### Sessions

`POST /api/v1/auth/login` accepts `{"email","password"}` and sets an `HttpOnly`,
`SameSite=Lax` cookie named `traced_session` (adds `Secure` when `COOKIE_SECURE=true`). The
cookie is valid for `SESSION_TTL`. Logout deletes it. Passwords are stored as bcrypt hashes;
sessions are stored hashed/opaque server-side in the `sessions` table.

### Roles

Roles belong to a user's workspace membership:

| Role | Create/update projects | Issue/revoke project keys | View projects/keys/traces | Manage tenant users/settings |
|---|---|---|---|---|
| `owner` | yes | yes | yes | yes |
| `admin` | yes | yes | yes | yes |
| `member` | no | yes | yes | no |
| `viewer` | no | no | yes | no |

## Health, readiness, metrics, meta

| Method and path | Response |
|---|---|
| `GET /health` | `200 {"status":"ok"}` — process liveness |
| `GET /ready` | `200 {"status":"ready"}` when storage is reachable; `503 {"status":"not ready"}` otherwise. In Postgres mode this checks the database. |
| `GET /metrics` | Prometheus text exposition (request/ingest counters, gauges; includes version). |
| `GET /api/v1/meta` | `{"auth_enabled":bool,"version":"..."}` — safe to call without auth. |

## Native ingestion — `POST /spans`

Request:

```json
{
  "spans": [
    {
      "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
      "span_id": "00f067aa0ba902b7",
      "parent_span_id": "a2fb4a1d1a96d312",
      "service": "checkout",
      "operation": "place_order",
      "start_time": 1766770000000000000,
      "end_time": 1766770000120000000,
      "status": "ok",
      "tags": {"http.route": "POST /orders"}
    }
  ]
}
```

- `spans`: required, 1–500 spans. All spans are validated; one invalid span rejects the whole
  batch with `400` (all-or-nothing).
- IDs: `trace_id` accepts a UUID or 32 lowercase/uppercase hex chars; `span_id` and optional
  `parent_span_id` accept a UUID or 16 hex chars. IDs are normalised to lowercase. Omit
  `parent_span_id` for a root span.
- `start_time` / `end_time`: Unix nanoseconds; `end_time >= start_time` required.
- `status`: `"ok"` or `"error"`.
- `tags`: optional map of string keys to string values; at most 50 entries, keys ≤ 128 code
  points, values ≤ 1024 code points.
- `service` and `operation`: 1–256 characters.
- A span is dropped silently if its `start_time` is before the project's retention cutoff.
  Fresh spans are stored; re-sending the same `(trace_id, span_id)` replaces it.
- Request body limit: 32 MiB (`Content-Encoding: gzip` supported).
- Success: `202 {"status":"ok"}`.

## Trace reads

Both v1 and v2 read paths apply the project's retention cutoff (inclusive `start_time >= cutoff`)
and return `404 {"error":"trace not found"}` when a trace is absent, expired, or rootless on v1.

Trace summary object (v2 adds `incomplete`):

```json
{
  "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
  "root_service": "checkout",
  "root_operation": "place_order",
  "span_count": 3,
  "duration_ms": 120,
  "start_time": 1766770000000000000,
  "status": "error"
}
```

- Root selection: among spans with no parent, the earliest `start_time` wins; ties break on
  lexicographically smallest `span_id`.
- `duration_ms` is the span range `(max end_time - min start_time)` in milliseconds.
- `status` is `error` if any span in the trace is `error`, otherwise `ok`.
- Traces with no root span are `incomplete`; their v2 summary has empty root fields and their
  anchor `start_time` is the earliest span start.

### v1: `GET /traces` and `GET /traces/{trace_id}`

- `GET /traces?limit=&after=&before=`: returns `{"traces":[...],"total":N}` with rooted traces
  only, ordered newest first (tie-break on trace ID). `limit` defaults to 20, range 1–1000.
  `after` and `before` are Unix nanoseconds; `after` is inclusive, `before` is exclusive.
- `GET /traces/{trace_id}`: returns `{"trace_id","spans":[...]}`. Rootless traces are not
  visible here. Spans are ordered by `start_time` ascending, then `span_id`.

### v2: `GET /api/v1/projects/{project_id}/traces`

Requires a `read`-scoped API key for that project or a session belonging to the project's
workspace.

Query parameters:

| Parameter | Meaning |
|---|---|
| `limit` | 1–1000, default 20 |
| `after`, `before` | Start-time bounds in Unix nanoseconds (`after` inclusive, `before` exclusive) |
| `service` | Match exact `root_service` |
| `status` | `ok` or `error` |
| `min_duration_ms` | Non-negative integer minimum duration |
| `include_incomplete` | `true` includes rootless traces |
| `cursor` | Opaque `next_cursor` from the previous page |

Response:

```json
{
  "traces": [{"trace_id":"...","root_service":"...","root_operation":"...","span_count":3,
              "duration_ms":120,"start_time":1766770000000000000,"status":"error",
              "incomplete":false}],
  "total": 42,
  "next_cursor": "MTc2Njc3MDAwMDAwMDAwMDAwMDo..."
}
```

`total` counts all matches for the filter ignoring limit/cursor. `next_cursor` is present when
the page is full. Ordering is `start_time DESC, trace_id DESC`; the cursor encodes both.

### v2: `GET /api/v1/projects/{project_id}/traces/{trace_id}`

Same auth as the v2 list. Returns `{"trace_id","spans":[...],"incomplete":bool}`. Rootless
traces are available by direct lookup. Span objects have `trace_id`, `span_id`,
`parent_span_id` (omitted for roots), `service`, `operation`, `start_time`, `end_time`,
`status`, and `tags` (omitted when empty).

## OTLP/HTTP — `POST /v1/traces`

See [OTLP/HTTP ingestion](otlp.md) for full mapping details. Summary:

- `application/x-protobuf`/`application/protobuf` (default) → `200` empty protobuf body.
- `application/json` and `*+json` → `200 {}`.
- Optional `Content-Encoding: gzip`.
- Up to 10,000 spans per request; whole-request atomic validation.
- Uses standard OTLP `ExportTraceServiceRequest`/`ExportTraceServiceResponse` messages.
- Auth uses an `ingest`-scoped key; the key's project receives all spans.

## Auth endpoints

| Method and path | Body / behaviour |
|---|---|
| `POST /api/v1/auth/login` | `{"email","password"}`; `200` sets session cookie and returns the `me` shape; wrong credentials `401`. |
| `POST /api/v1/auth/logout` | Clears the cookie; `200 {"status":"ok"}` (idempotent). |
| `GET /api/v1/auth/me` | In auth mode returns `{"auth_enabled":true,"user":{...},"memberships":[...]}` when signed in, or `{"auth_enabled":true,"user":null,"memberships":[]}` when anonymous. In compatibility mode returns `{"auth_enabled":false,"user":null,"memberships":[]}`. |

## Management endpoints

When `AUTH_ENABLED=false`, `GET /api/v1/projects` returns the single default project; other
management routes return `403` with an explanatory message. When enabled, all these routes
require a session cookie (never an API key) and enforce the roles above. Tenant isolation is
enforced server-side.

| Method and path | Role | Notes |
|---|---|---|
| `GET /api/v1/tenants` | any member | Workspaces the user belongs to with roles. |
| `GET /api/v1/projects` | any member | All projects in the user's workspaces, each with `role`. |
| `POST /api/v1/projects` | owner/admin of `tenant_id` | `{"tenant_id","name","slug"?:...,"retention_seconds"?:...}`. Omit `retention_seconds` for the default 30 days; send `null` to keep forever; send positive seconds for a finite window. Returns `201`. |
| `GET /api/v1/projects/{id}` | any member | Project details. |
| `PATCH /api/v1/projects/{id}` | owner/admin | At least one of `name`, `slug`, `retention_seconds`. Explicit `"retention_seconds": null` switches to forever; omitting the field leaves retention unchanged. |
| `GET /api/v1/projects/{id}/api-keys` | any member | Keys with `key_prefix`, `scopes`, timestamps; never the secret. |
| `POST /api/v1/projects/{id}/api-keys` | member+ | `{"name","scopes":["ingest","read"]}`; returns `201` including plaintext `key` once. |
| `DELETE /api/v1/projects/{id}/api-keys/{key_id}` | member+ | Revokes the key; `200 {"status":"ok"}`. |

Status codes: `400` malformed input/validation error, `401` missing or invalid credentials
(includes `WWW-Authenticate: Bearer`), `403` authenticated but not allowed, `404` unknown or
inaccessible resource, `409` duplicate email/slug, `413`/`400` for body limits, `500` internal.

## Retention

Retention is a per-project policy:

- `retention_seconds: null` — keep traces forever (no cutoff at ingestion or query; sweeper
  skips the project).
- positive seconds — cutoff = `now - retention_seconds`. Ingestion drops spans with
  `start_time < cutoff`; queries filter with an inclusive cutoff; a background sweeper
  every `RETENTION_INTERVAL` deletes expired trace anchors, and spans cascade with them.
- The compatibility-mode default project uses `WINDOW_MINUTES * 60`. Newly created platform
  projects use 30 days unless another value is supplied.

## CLI administration

The binary exposes `traced serve` (default), `migrate`, `version`, and an `admin` command
group for break-glass operations. `go run ./cmd/traced admin help` or
`docker compose run --rm api admin help` lists them:

```text
admin bootstrap        --email --password --name
admin create-user      --email --password --name --tenant-name
admin add-user         --tenant-id --email --password --name --role
admin create-project   --tenant-id --name --slug --retention (30d default, e.g. 720h or forever)
admin update-project   --project-id [--name] [--slug] [--retention]
admin create-api-key   --project-id --name --scopes ingest,read
admin list-tenants
admin list-projects    --tenant-id
```

Admin CLI commands connect via `DATABASE_URL` and apply migrations before acting.
