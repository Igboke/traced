# Traced documentation

Traced is an open-source, self-hosted tracing platform. It stores traces in PostgreSQL,
assembles spans that arrive out of order, exposes a native HTTP API plus an
OpenTelemetry-compatible OTLP/HTTP receiver, and ships a browser console for exploring traces
and managing workspaces, projects, and scoped API keys.

## Start here

| I want to… | Read |
|---|---|
| Bring Traced up locally and see a trace in the console | [Getting started](getting-started.md) |
| Run Traced on a VPS or production server, back up Postgres, and upgrade safely | [Self-hosting and operations](self-hosting.md) |
| Send traces from OpenTelemetry SDKs or collectors | [OTLP/HTTP ingestion](otlp.md) |
| Send traces from Python with buffered batching and context helpers | [Python SDK](python-sdk.md) |
| Integrate another language or call the REST API directly | [API reference](api.md) |
| Understand the design, run tests, or contribute code | [Development guide](development.md) |
| Check health, readiness, metrics, logs, and common failure modes | [Operations runbook](operations.md) |

Interactive endpoint documentation is also served by the app at `/docs/` and the OpenAPI
contract is at `/openapi.yaml`.

## Core concepts

- **Workspace (tenant)** — a team or organisation. Users belong to workspaces through a role:
  `owner`, `admin`, `member`, or `viewer`.
- **Project** — an isolated trace namespace inside a workspace. Each project has its own
  retention policy and API keys. Project IDs are UUIDs; slugs are unique within a workspace.
- **API key** — a project-scoped credential with `ingest` and/or `read` scopes. Only a prefix
  and SHA-256 hash are stored; the full value is shown once at creation.
- **Trace** — all spans sharing a trace ID. Rooted traces appear in the default list; rootless
  ("incomplete") traces are stored and can be requested explicitly.
- **Retention** — per-project. `null` keeps traces forever; a positive number of seconds
  applies an event-time cutoff to ingestion, queries, and a background sweeper.

## Two operating modes

| Mode | `AUTH_ENABLED` | Storage | Credentials | Use |
|---|---|---|---|---|
| Compatibility | `false` (default) | PostgreSQL when `DATABASE_URL` is set, otherwise in-process memory | None; every request maps to one fixed default project | v1-style quickstart, local experiments, official emitter/verifier harness |
| Multi-tenant | `true` | PostgreSQL required | Session cookie for the console/management API; bearer API keys for ingestion and trace reads | Real deployments with workspaces, users, and isolated projects |

The default `AUTH_ENABLED=false` is deliberately frictionless: open the console, send spans
without a key, and the official harness continues to work. Do not expose an
`AUTH_ENABLED=false` instance to the public internet — anyone can read and write the default
project.

## Repository map

```text
server/           Go API, PostgreSQL adapter, CLI, migrations, Dockerfile
web/              Traced console (vanilla ES modules, no build step) + nginx config
sdk/python/       Optional thin buffered Python exporter (stdlib only)
examples/         Python SDK and raw OTLP/HTTP examples
docs/             User, operator, and developer documentation
spec/openapi.yaml OpenAPI contract (official v1 harness file, kept unchanged)
dashboard/        Official v1 harness dashboard and API docs page (kept unchanged)
emitter/          Official v1 challenge emitter and verifier (kept unchanged)
```

## License

MIT — see [LICENSE](../LICENSE).
