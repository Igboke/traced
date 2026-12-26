# Traced Python SDK

A thin, buffered exporter for the Traced native ingestion API. It uses only the Python
standard library. It does not own storage, sampling, or trace assembly: the server
validates, assembles, and retains spans.

```bash
pip install ./sdk/python
# or run directly from a checkout:
PYTHONPATH=sdk/python python examples/python/quickstart.py
```

```python
from traced import TracedClient

client = TracedClient(
    "http://localhost:8081",       # or http://localhost:8080
    api_key="trc_...",             # omit in AUTH_ENABLED=false compatibility mode
    service_name="checkout",
    batch_size=200,
    flush_interval=2.0,
)

with client.span_context("place_order", tags={"order_id": "ord_123"}) as root:
    with client.span_context("reserve_stock", service="inventory") as child:
        child.set_tag("warehouse", "eu-1")

# Context managers record spans; spans flush when a batch fills, on the interval, or on close.
```

Spans are linked automatically inside nested `span_context` blocks (same trace ID, child
parent span ID). Exceptions mark the span `status="error"` and still propagate. For manual
control, construct `traced.Span` objects or call `client.start_span(...)` and
`client.record_span(span)`.

Use the native API when you want the simplest integration. Any language or OpenTelemetry
instrumentation can instead export OTLP/HTTP traces to `POST /v1/traces` on the same API
(`application/x-protobuf` or `application/json`, optional `Content-Encoding: gzip`).
