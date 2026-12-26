"""Send a small checkout trace to a running Traced server using the Python SDK."""

import os

from traced import TracedClient

base_url = os.environ.get("TRACED_URL", "http://localhost:8080")
api_key = os.environ.get("TRACED_API_KEY")  # not needed when AUTH_ENABLED=false

with TracedClient(base_url, api_key=api_key, service_name="checkout", flush_interval=1.0) as client:
    with client.span_context("place_order", tags={"order.id": "ord_123", "customer.tier": "gold"}) as root:
        root.set_tag("http.route", "POST /orders")
        with client.span_context("reserve_stock", service="inventory") as stock:
            stock.set_tag("warehouse", "eu-1")
        with client.span_context("authorise", service="payment") as payment:
            payment.set_tag("amount", 42.5)
            payment.set_tag("currency", "EUR")
    print("Sent trace", root.trace_id)
