# Python SDK

The optional Python SDK in `sdk/python/` is a thin buffered exporter for the native `/spans`
API. It uses only the Python standard library (3.9+), owns no storage, performs no sampling,
and does not assemble traces server-side state. It is a lightweight polyglot integration
example — for production instrumentation in Python, OpenTelemetry plus
[OTLP/HTTP](otlp.md) is usually a better fit.

## Install

```bash
pip install ./sdk/python
# or from the repository root without installing:
PYTHONPATH=sdk/python python3 examples/python/quickstart.py
```

## Quick start

```python
from traced import TracedClient

client = TracedClient(
    "http://localhost:8081",       # nginx proxy; http://localhost:8080 also works
    api_key="trc_...",             # omit when AUTH_ENABLED=false
    service_name="checkout",
    batch_size=200,
    flush_interval=2.0,
)

with client.span_context("place_order", tags={"order.id": "ord_123", "customer.tier": "gold"}) as root:
    root.set_tag("http.route", "POST /orders")
    with client.span_context("reserve_stock", service="inventory") as stock:
        stock.set_tag("warehouse", "eu-1")
    with client.span_context("authorise", service="payment") as payment:
        payment.set_tag("amount", 42.5)

print("trace", root.trace_id)
```

Nested `span_context` blocks automatically share the trace ID and set the parent span ID
using a `contextvars.ContextVar`. Exceptions mark the active span `status="error"`, are
re-raised unchanged, and the span is still recorded when the context exits.

Use the client as a context manager (`with TracedClient(...) as client:`) and call
`client.close()` implicitly on exit. This flushes buffered spans and stops the background
flusher thread.

## Manual spans

```python
from traced import Span, TracedClient

client = TracedClient("http://localhost:8081", service_name="worker")
span = client.start_span("reindex", tags={"index": "products"})
# ... do work ...
span.end_time = time.time_ns()
client.record_span(span)
client.flush()
```

`Span` fields mirror the native wire schema: `trace_id`, `span_id`, `parent_span_id`,
`service`, `operation`, `start_time`, `end_time` (Unix nanoseconds), `status` (`"ok"` or
`"error"`), and `tags` (string map). `start_span` uses the current context as parent when one
exists; pass `trace_id`/`parent_span_id` explicitly to link across contexts or processes.
IDs are generated as OpenTelemetry-style random 32-hex trace IDs and 16-hex span IDs.

W3C trace-context propagation across distributed services is outside the SDK's scope; if
you need that, use an OpenTelemetry SDK and export OTLP/HTTP to `/v1/traces`.

## Configuration

| Argument | Default | Meaning |
|---|---|---|
| `base_url` | required | Traced origin, without path; the client posts to `<base_url>/spans`. |
| `api_key` | `None` | Project key with `ingest` scope. Sent as `X-API-Key`. Required when auth is enabled. |
| `service_name` | `"app"` | Default service used by `span_context` and `start_span`. |
| `batch_size` | `200` | Maximum spans per POST (1–500). |
| `flush_interval` | `2.0` | Seconds between background flushes. `None` or `<= 0` disables the background thread; batches still flush when full/on `flush()`/`close()`. |
| `timeout` | `5.0` | Per-request HTTP timeout in seconds. |
| `gzip` | `False` | Gzip request bodies (`Content-Encoding: gzip`). |
| `on_error` | `None` | Callback for background flush exceptions. When unset, the first background error is raised by `close()`. |
| `max_pending` | `2 * batch_size` | Buffered span threshold that triggers a synchronous flush. |

## Reliability behaviour

- Spans buffer in memory until `batch_size` is reached, the flush interval fires, the
  `max_pending` threshold triggers a flush, or you call `flush()`/`close()`.
- If a POST fails (network error, non-2xx response), the unsent batch is put back at the
  front of the buffer so the next `flush()` retries it. The client does not silently drop
  spans on failure.
- `flush()` is synchronous and protected by a lock; `record_span()` is thread-safe. The
  background flusher thread is a daemon and is stopped by `close()`.
- There is no exponential backoff/retry loop inside a single `flush()`; a failed batch stays
  queued and raises a `TracedError` to the caller (or is reported via `on_error` / raised on
  `close()`). Application code should catch/log errors from the background path or monitor
  `on_error`.
- Client-side limits mirror the server schema: at most 50 tags per span, tag values truncated
  to 1024 characters, service/operation truncated to 256. Oversized batches fail validation.
- Background flush errors do not crash the thread; they are captured for `close()` or passed
  to `on_error`.

## Tests

```bash
cd sdk/python
python3 -m unittest discover -s tests -v
```

The tests use a local fake HTTP server and cover batching, headers, context linking, error
status on exceptions, retry requeueing, generated IDs, limits, and closed-client behaviour.
