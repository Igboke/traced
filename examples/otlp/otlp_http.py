"""Send one OTLP/HTTP JSON trace with the Python standard library.

This shows the polyglot OTLP path without requiring an OpenTelemetry SDK:

    TRACED_URL=http://localhost:8080 python examples/otlp/otlp_http.py

Set TRACED_API_KEY for an ingest-scoped key when AUTH_ENABLED=true.
"""

import json
import os
import secrets
import time
import urllib.request

base_url = os.environ.get("TRACED_URL", "http://localhost:8080").rstrip("/")
api_key = os.environ.get("TRACED_API_KEY")
now = time.time_ns()
trace_id = secrets.token_hex(16)
root_id = secrets.token_hex(8)
child_id = secrets.token_hex(8)

payload = {
    "resourceSpans": [
        {
            "resource": {
                "attributes": [
                    {"key": "service.name", "value": {"stringValue": "otlp-demo"}},
                ]
            },
            "scopeSpans": [
                {
                    "spans": [
                        {
                            "traceId": trace_id,
                            "spanId": root_id,
                            "name": "GET /products",
                            "kind": 2,
                            "startTimeUnixNano": str(now),
                            "endTimeUnixNano": str(now + 150_000_000),
                            "attributes": [
                                {"key": "http.method", "value": {"stringValue": "GET"}},
                                {"key": "http.status_code", "value": {"intValue": "200"}},
                            ],
                            "status": {"code": 1},
                        },
                        {
                            "traceId": trace_id,
                            "spanId": child_id,
                            "parentSpanId": root_id,
                            "name": "SELECT products",
                            "kind": 3,
                            "startTimeUnixNano": str(now + 20_000_000),
                            "endTimeUnixNano": str(now + 110_000_000),
                            "attributes": [
                                {"key": "db.system", "value": {"stringValue": "postgresql"}},
                                {"key": "db.rows", "value": {"intValue": "24"}},
                            ],
                            "status": {"code": 1},
                        },
                    ]
                }
            ],
        }
    ]
}

headers = {"Content-Type": "application/json"}
if api_key:
    headers["X-API-Key"] = api_key
request = urllib.request.Request(
    f"{base_url}/v1/traces",
    data=json.dumps(payload).encode("utf-8"),
    headers=headers,
    method="POST",
)
with urllib.request.urlopen(request, timeout=5) as response:
    print("OTLP export status", response.status, "trace", trace_id)
