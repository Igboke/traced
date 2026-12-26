# OTLP/HTTP ingestion

Traced accepts OpenTelemetry trace exports at the standard OTLP/HTTP path:

```text
POST http(s)://<traced-host>/v1/traces
```

This is the recommended integration for polyglot applications: instrument services with
the OpenTelemetry SDK for your language, configure an `http/protobuf` (or `http/json`)
exporter, and point it at Traced. No Traced-specific library is required.

## Supported formats

| Aspect | Support |
|---|---|
| Protobuf | `Content-Type: application/x-protobuf` or `application/protobuf` (default when no Content-Type is sent) |
| JSON | `Content-Type: application/json` or any `*+json` |
| Compression | `Content-Encoding: gzip` |
| Auth | `X-API-Key: trc_...` or `Authorization: Bearer trc_...` (only needed when `AUTH_ENABLED=true`; key needs the `ingest` scope) |
| Body limit | 32 MiB after decompression |
| Batch size | Up to 10,000 spans per OTLP request |
| Response | `200` with an empty protobuf body for protobuf, or `200 {}` for JSON |

Errors use Traced's JSON error shape, for example `400 {"error":"..."}`, `401` for missing or
revoked keys, `403` for a key lacking `ingest`, `415` for an unsupported content type, and
`413`/`400` for oversized bodies.

OTLP JSON uses hex strings for `traceId`, `spanId`, and `parentSpanId` (standard OTLP/JSON).
Protobuf fields are 16-byte trace IDs, 8-byte span IDs, and optional 8-byte parent IDs. Traced
normalizes IDs to lowercase hex, so native and OTLP spans for the same trace assemble
together. Trace IDs are 32 hex characters and span IDs are 16 hex characters; native v1
UUIDs are also accepted on the native API.

## Configuration examples

### OpenTelemetry Collector

```yaml
# otel-collector.yaml
receivers:
  otlp:
    protocols:
      grpc:
      http:

processors:
  batch:

exporters:
  otlphttp/traced:
    traces_endpoint: https://traces.example.com/v1/traces
    encoding: proto
    headers:
      Authorization: "Bearer ${env:TRACED_API_KEY}"

service:
  pipelines:
    traces:
      receivers: [otlp]
      processors: [batch]
      exporters: [otlphttp/traced]
```

The Collector's `traces_endpoint` is the full path, so no `/v1/traces` suffix is appended.
Remove the `headers` block when `AUTH_ENABLED=false`.

### Environment variables for OpenTelemetry SDKs

Most OpenTelemetry SDKs/auto-instrumentation agents honour the standard OTLP exporter env
vars:

```bash
export OTEL_SERVICE_NAME=checkout
export OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
export OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=https://traces.example.com/v1/traces
export OTEL_EXPORTER_OTLP_HEADERS='Authorization=Bearer trc_...'
```

`OTEL_EXPORTER_OTLP_ENDPOINT` (without `/v1/traces`) is also accepted by SDKs that append
the standard signal path themselves; make sure the final request URL is `/v1/traces`.
The `/v1/traces` path on Traced requires no trailing slash and no tenant/project path: the
project is determined entirely by the ingest API key's project.

For local Compose use `http://localhost:8081` (through nginx) or `http://localhost:8080`
(direct API).

### Python standard library example

`examples/otlp/otlp_http.py` sends a two-span OTLP JSON trace without installing any
dependencies:

```bash
TRACED_URL=http://localhost:8081 python3 examples/otlp/otlp_http.py
# With auth enabled:
TRACED_URL=http://localhost:8081 TRACED_API_KEY='trc_...' python3 examples/otlp/otlp_http.py
```

## Mapping OTLP to Traced spans

| OTLP field | Traced span field / behaviour |
|---|---|
| `resource.attributes["service.name"]` | `service` (defaults to `unknown_service`, truncated to 256 characters) |
| `span.name` | `operation` (truncated to 256 characters) |
| `spanId` / `traceId` / `parentSpanId` | Lowercase hex IDs; an all-zero parent is treated as no parent (root) |
| `startTimeUnixNano` / `endTimeUnixNano` | `start_time` / `end_time`; `end_time >= start_time` is required |
| `status.code == STATUS_CODE_ERROR` | `status = "error"`; all other codes map to `"ok"` |
| `span.attributes` | `tags` string map |

Attribute encoding rules:

- Keys are truncated to 128 Unicode code points and values to 1024 code points.
- Keys are sorted; at most 50 attributes are kept per span.
- Values become strings: booleans as `true`/`false`, integers in decimal, floats in shortest
  `g` format, bytes as standard base64, arrays as compact JSON arrays, and key-value lists as
  compact JSON objects. Nested values are stringified recursively before JSON encoding.
- Span events, links, resource attributes other than `service.name`, scope metadata, and
  `kind` are not stored in v2. This is a deliberate scope choice; see `TRADEOFFS.md`.

## Validation and assembly

Each OTLP span is validated with the same rules as native spans. A single invalid span
rejects the whole request atomically (no partial ingestion). Valid spans whose
`start_time` is older than the project's retention cutoff are dropped silently and the
request still succeeds, just like the native API.

OTLP spans participate in the same trace assembly as native spans:

- Spans may arrive in any order and from different services/exporters.
- Children are stored before their root arrives; rootless traces are flagged `incomplete`
  and are visible through `include_incomplete=true` and direct trace lookup.
- Re-sending a span replaces the existing `(trace_id, span_id)` record.
- Root selection is deterministic: earliest `start_time` among root spans, then
  lexicographically smallest span ID. Trace duration is the span range in milliseconds; a
  trace is `error` if any span is `error`.
