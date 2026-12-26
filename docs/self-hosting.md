# Self-hosting and operations

Traced v2 is designed to run from one Docker Compose stack on a small VPS with PostgreSQL.
This guide covers configuration, connecting to Postgres, production hardening, backups,
restores, migrations, and upgrades.

## Architecture on a host

```text
Browser / exporters
       │
       ▼  :443 (your TLS reverse proxy: Caddy, Traefik, nginx, …)
  ┌───────────────┐       :8081 on localhost
  │ console nginx │──────────────┐
  └───────────────┘              ▼
                        ┌──────────────────┐      ┌──────────────┐
                        │ api (Go, :8080)  │─────▶│ PostgreSQL 16│
                        │ native + OTLP    │      │ volume       │
                        └──────────────────┘      └──────────────┘
```

Compose publishes `8081` (console/API proxy) and `8080` (API direct) on the host. PostgreSQL
is only reachable on the Compose network. In production put a TLS-terminating reverse proxy
in front of port 8081 and restrict the published ports to loopback if you do not need direct
API access.

## Environment reference

Copy `.env.example` to `.env` and edit. Compose interpolates these values; unset values use
the defaults shown.

### Core

| Variable | Default | Notes |
|---|---|---|
| `PORT` | `8080` | API listener inside the container (fixed in Compose). |
| `WINDOW_MINUTES` | `30` | Compatibility-mode default project retention in minutes; also the official emitter window. Must stay aligned with the emitter when using the harness. |
| `TRACED_VERSION` | `dev` | Build arg stamped into the binary; shown in `/api/v1/meta`, `/metrics`, and the console footer. |
| `DATABASE_URL` | built from `POSTGRES_*` in Compose | Full PostgreSQL DSN. Set directly when using a managed/external database. |
| `AUTO_MIGRATE` | `true` | Apply embedded migrations on API startup. Set `false` when migrations are run as a separate release step. |
| `DB_MAX_CONNS` | `10` | pgx pool maximum. |
| `DB_MIN_CONNS` | `0` | pgx pool minimum. Must be ≤ max. |
| `RETENTION_INTERVAL` | `10s` | How often the background retainer sweeps expired traces. |

### PostgreSQL service (Compose only)

| Variable | Default | Notes |
|---|---|---|
| `POSTGRES_USER` | `traced` | Database role. |
| `POSTGRES_PASSWORD` | `traced` | Change this. Use a URL-safe value or set `DATABASE_URL` with percent-encoding. |
| `POSTGRES_DB` | `traced` | Database name. |

The Compose stack creates `DATABASE_URL` as:

```text
postgres://<POSTGRES_USER>:<POSTGRES_PASSWORD>@db:5432/<POSTGRES_DB>?sslmode=disable
```

If you set `DATABASE_URL` explicitly it wins. If the password contains reserved URI
characters (`@`, `:`, `/`, `#`, `%`), either percent-encode them in `DATABASE_URL` or leave
`DATABASE_URL` unset and choose a URL-safe `POSTGRES_PASSWORD`.

### Auth and security

| Variable | Default | Notes |
|---|---|---|
| `AUTH_ENABLED` | `false` | `true` enables login, workspaces, projects, and scoped keys; PostgreSQL is mandatory. |
| `SESSION_TTL` | `168h` | Session cookie lifetime (Go duration syntax). |
| `BCRYPT_COST` | `12` | Password hashing cost (4–31). |
| `COOKIE_SECURE` | `false` | Set `true` when served over HTTPS so the session cookie gets the `Secure` attribute. |
| `CORS_ORIGINS` | `*` | Comma-separated origins or `*`. Use explicit origins in production. |
| `BOOTSTRAP_EMAIL` | empty | Optional first admin email. |
| `BOOTSTRAP_PASSWORD` | empty | Must be at least 8 characters and at most 72 bytes; set together with the email. |
| `BOOTSTRAP_NAME` | empty | Optional display name; defaults to `Admin`. |

## Connecting to PostgreSQL

The bundled `db` service keeps its data in the named volume `traced-pgdata`.

### Run SQL inside the container

```bash
docker compose exec db psql -U traced -d traced
```

Useful inspection queries:

```sql
SELECT id, name, retention_seconds FROM projects;
SELECT count(*) FROM traces;
SELECT count(*) FROM spans;
SELECT pg_size_pretty(pg_database_size('traced'));
```

### Connect from the host or a GUI client

The database port is not published by default. Options:

1. Use a temporary Compose override that binds Postgres to loopback:

   ```yaml
   # docker-compose.override.yml
   services:
     db:
       ports:
         - "127.0.0.1:5432:5432"
   ```

   Then connect to `postgres://traced:<password>@127.0.0.1:5432/traced?sslmode=disable`.

2. Use SSH port forwarding to the VPS and the same override.
3. Use an external/managed Postgres by setting `DATABASE_URL` and removing or disabling the
   `db` service in your deployment.

### SQL connection guidance for applications

- Use the full DSN form:
  `postgres://USER:PASSWORD@HOST:5432/DBNAME?sslmode=require`.
- On managed providers use `sslmode=require` (or stricter); `sslmode=disable` is only for
  the local Compose network.
- Keep connections alive with sensible pool limits; the API uses pgx with prepared
  statements and transactions for batch upsert.
- Never point two different Traced installations at the same schema.

## Backups and restores

### Logical backup (recommended)

```bash
# Custom-format dump, streamed to a host file
docker compose exec -T db pg_dump -U traced -d traced -Fc > traced-$(date +%F).dump

# Verify the archive is readable
docker compose exec -T db pg_restore -l < traced-$(date +%F).dump | head
```

Schedule this with cron or a backup agent and copy dumps off the host. The dump includes
tenants, users, password hashes, sessions, projects, API key hashes/prefixes, traces, and
spans. It does **not** include `.env`; back that up separately in a secret manager.

### Restore into a fresh stack

```bash
docker compose up -d db
# Wait until db is healthy, then recreate the database and restore:
docker compose exec -T db psql -U traced -d postgres -c 'DROP DATABASE IF EXISTS traced;'
docker compose exec -T db psql -U traced -d postgres -c 'CREATE DATABASE traced OWNER traced;'
docker compose exec -T db pg_restore -U traced -d traced --no-owner < traced-2026-01-01.dump
docker compose up -d api nginx
```

`pg_restore --no-owner` avoids role ownership mismatches if the target user differs. With
`AUTO_MIGRATE=true`, an empty database is migrated on first API start; restore an existing
dump only into a database with the same or older schema.

### Volume snapshot

The volume `traced-pgdata` can be snapshotted with your hosting provider's disk snapshot or
by stopping Postgres (`docker compose stop db`) and archiving the volume. Logical dumps are
more portable and easier to verify.

## Production hardening checklist

1. **Change the Postgres password** in `.env` and restart `db`. Remember existing volumes
   keep the password set at first initialization; recreate the volume or run
   `ALTER ROLE traced WITH PASSWORD '...'` if you change it later.
2. **Enable auth**: `AUTH_ENABLED=true`, set a strong `BOOTSTRAP_PASSWORD`, and clear the
   bootstrap variables after the first successful login if you prefer.
3. **Terminate TLS** with Caddy/Traefik/nginx in front of `localhost:8081`. Set
   `COOKIE_SECURE=true` once HTTPS is active. Set `CORS_ORIGINS=https://traces.example.com`.
4. **Bind published ports to loopback** (edit `docker-compose.yml` or add an override):
   `-"127.0.0.1:8081:80"` for nginx and optionally `-"127.0.0.1:8080:8080"` for direct API
   access. Exporters connect through the proxy/API on your public hostname.
5. **Set `AUTO_MIGRATE=false`** in production if you want migrations to be an explicit
   release step (`docker compose run --rm api migrate` before starting the new API).
   `AUTO_MIGRATE=true` is fine for single-node installs.
6. **Restrict `/metrics`** at your reverse proxy if you do not want it public; it is served
   on both the API and nginx origins with no built-in auth.
7. **Back up Postgres and `.env`** on a schedule and test a restore.
8. **Run `docker compose up -d --build`** after config/image changes. Restarting only the
   container does not pick up new environment values.

Example loopback override:

```yaml
# docker-compose.override.yml
services:
  api:
    ports:
      - "127.0.0.1:8080:8080"
  nginx:
    ports:
      - "127.0.0.1:8081:80"
```

## Migrations and upgrades

Migrations are embedded in the API binary and tracked in the `schema_migrations` table.
Inspect or apply them without starting the HTTP server:

```bash
docker compose run --rm api migrate
# applied 0 migration(s); schema version 1
```

Upgrade procedure:

1. Take a backup (`pg_dump -Fc`).
2. Pull or build the new version (`TRACED_VERSION=v2.x.y` in `.env`, then
   `docker compose up -d --build`), or pull the published API image in your own compose.
3. If `AUTO_MIGRATE=false`, run `docker compose run --rm api migrate` before starting the
   new `api` container.
4. Start the new API and check `curl -s http://localhost:8080/ready`.
5. Verify login and a trace list in the console.

Migrations are forward-only; there are no automatic down migrations. Restore your dump to
roll back to an older binary/schema pair. The current schema is `0001_init.sql`; migrations
are ordinary SQL files embedded in the server binary.

## Published Docker image

Releases publish a multi-stage API image to GitHub Container Registry:

```text
ghcr.io/igboke/traced:<version>    # for example v2.0.0, v2.0, 2.0.0
```

The image contains only the Go API/CLI binary and runs as a non-root user. To deploy from a
published image, point the `api` service in your compose file at `image:` with the desired
tag instead of `build:` (keep the same environment variables and `depends_on: db`). The
console is static files plus the nginx config under `web/`; either build/copy them alongside
your compose file or continue deploying from a checkout. Set `TRACED_VERSION` to the same
tag so `/api/v1/meta` and `/metrics` report the running version.

Release builds:

```bash
docker buildx build \
  --platform linux/amd64,linux/arm64 \
  --build-arg VERSION=v2.0.0 \
  -t ghcr.io/igboke/traced:v2.0.0 \
  -t ghcr.io/igboke/traced:v2.0 \
  --push server
```

The tracked GitHub Actions workflow builds these tags automatically from `v*` git tags.
