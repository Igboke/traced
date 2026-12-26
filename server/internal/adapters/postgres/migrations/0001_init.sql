CREATE TABLE tenants (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    slug text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL
);

CREATE TABLE users (
    id uuid PRIMARY KEY,
    email text NOT NULL UNIQUE,
    name text NOT NULL,
    password_hash text NOT NULL,
    created_at timestamptz NOT NULL
);

CREATE TABLE tenant_memberships (
    tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role text NOT NULL CHECK (role IN ('owner', 'admin', 'member', 'viewer')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, user_id)
);

CREATE INDEX tenant_memberships_user_idx ON tenant_memberships (user_id);

CREATE TABLE projects (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    name text NOT NULL,
    slug text NOT NULL,
    retention_seconds bigint CHECK (retention_seconds IS NULL OR retention_seconds > 0),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    UNIQUE (tenant_id, slug)
);

CREATE INDEX projects_tenant_idx ON projects (tenant_id);

CREATE TABLE api_keys (
    id uuid PRIMARY KEY,
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name text NOT NULL,
    key_prefix text NOT NULL UNIQUE,
    key_hash bytea NOT NULL,
    scopes text[] NOT NULL,
    created_at timestamptz NOT NULL,
    last_used_at timestamptz,
    revoked_at timestamptz
);

CREATE INDEX api_keys_project_idx ON api_keys (project_id);

CREATE TABLE sessions (
    token_hash bytea PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_expires_idx ON sessions (expires_at);

CREATE TABLE traces (
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    trace_id text NOT NULL,
    root_span_id text NOT NULL DEFAULT '',
    root_service text NOT NULL DEFAULT '',
    root_operation text NOT NULL DEFAULT '',
    start_time bigint NOT NULL,
    duration_ms bigint NOT NULL DEFAULT 0,
    status text NOT NULL DEFAULT 'ok' CHECK (status IN ('ok', 'error')),
    span_count integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, trace_id)
);

CREATE INDEX traces_list_idx ON traces (project_id, start_time DESC, trace_id ASC);
CREATE INDEX traces_retention_idx ON traces (project_id, start_time);

CREATE TABLE spans (
    project_id uuid NOT NULL,
    trace_id text NOT NULL,
    span_id text NOT NULL,
    parent_span_id text NOT NULL DEFAULT '',
    service text NOT NULL,
    operation text NOT NULL,
    start_time bigint NOT NULL,
    end_time bigint NOT NULL CHECK (end_time >= start_time),
    status text NOT NULL CHECK (status IN ('ok', 'error')),
    tags jsonb NOT NULL DEFAULT '{}'::jsonb,
    received_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, trace_id, span_id),
    FOREIGN KEY (project_id, trace_id) REFERENCES traces (project_id, trace_id)
        ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
);

CREATE INDEX spans_trace_idx ON spans (project_id, trace_id, start_time ASC, span_id ASC);
