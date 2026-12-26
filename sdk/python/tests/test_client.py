import gzip
import json
import re
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from traced import Span, TracedClient, TracedError, generate_span_id, generate_trace_id


class CaptureHandler(BaseHTTPRequestHandler):
    captured = []
    responses = []
    lock = threading.Lock()

    def do_POST(self):  # noqa: N802 - stdlib naming
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length)
        if self.headers.get("Content-Encoding") == "gzip":
            raw = gzip.decompress(raw)
        payload = json.loads(raw.decode("utf-8"))
        headers = {key.lower(): value for key, value in self.headers.items()}
        with self.lock:
            self.__class__.captured.append(
                {"path": self.path, "headers": headers, "payload": payload}
            )
            if self.__class__.responses:
                status, body = self.__class__.responses.pop(0)
            else:
                status, body = 202, '{"status":"ok"}'
        data = body.encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, format, *args):  # noqa: A002 - silence test output
        pass


class ClientTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), CaptureHandler)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.base_url = f"http://127.0.0.1:{cls.server.server_port}"

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()

    def setUp(self):
        CaptureHandler.captured = []
        CaptureHandler.responses = []

    def test_generated_ids_are_otel_hex(self):
        self.assertRegex(generate_trace_id(), re.compile(r"^[0-9a-f]{32}$"))
        self.assertRegex(generate_span_id(), re.compile(r"^[0-9a-f]{16}$"))

    def test_buffers_splits_batches_and_sends_headers(self):
        client = TracedClient(
            self.base_url,
            "trc_key",
            batch_size=2,
            flush_interval=None,
            gzip=True,
            max_pending=100,
        )
        for index in range(5):
            client.record_span(
                Span(
                    trace_id=generate_trace_id(),
                    span_id=generate_span_id(),
                    service="checkout",
                    operation=f"op-{index}",
                    start_time=1000 + index,
                    end_time=2000 + index,
                    tags={"index": str(index)},
                )
            )
        self.assertEqual(CaptureHandler.captured, [])
        self.assertEqual(client.flush(), 5)
        self.assertEqual([len(c["payload"]["spans"]) for c in CaptureHandler.captured], [2, 2, 1])
        first = CaptureHandler.captured[0]
        self.assertEqual(first["path"], "/spans")
        self.assertEqual(first["headers"]["x-api-key"], "trc_key")
        self.assertEqual(first["headers"]["content-encoding"], "gzip")
        self.assertEqual(first["headers"]["content-type"], "application/json")
        self.assertEqual(first["payload"]["spans"][0]["tags"], {"index": "0"})
        client.close()
        self.assertEqual(client.flush(), 0)

    def test_context_manager_links_spans_and_marks_errors(self):
        with TracedClient(self.base_url, flush_interval=None, service_name="orders") as client:
            with self.assertRaises(ValueError):
                with client.span_context("checkout", tags={"order_id": 42}) as root:
                    root.set_tag("retry", True)
                    with client.span_context("charge", service="payment"):
                        raise ValueError("declined")
        self.assertEqual(len(CaptureHandler.captured), 1)
        spans = {span["operation"]: span for span in CaptureHandler.captured[0]["payload"]["spans"]}
        self.assertEqual(set(spans), {"checkout", "charge"})
        root, child = spans["checkout"], spans["charge"]
        self.assertEqual(root["service"], "orders")
        self.assertEqual(root["status"], "error")
        self.assertEqual(child["service"], "payment")
        self.assertEqual(child["status"], "error")
        self.assertEqual(child["trace_id"], root["trace_id"])
        self.assertEqual(child["parent_span_id"], root["span_id"])
        self.assertEqual(root["tags"], {"order_id": "42", "retry": "true"})
        self.assertGreaterEqual(root["end_time"], root["start_time"])

    def test_failed_flush_requeues_and_next_flush_retries(self):
        CaptureHandler.responses = [(500, '{"error":"boom"}')]
        client = TracedClient(self.base_url, flush_interval=None, batch_size=10)
        try:
            client.record_span(
                Span(
                    trace_id=generate_trace_id(),
                    span_id=generate_span_id(),
                    service="svc",
                    operation="op",
                    start_time=1,
                    end_time=2,
                )
            )
            with self.assertRaises(TracedError) as ctx:
                client.flush()
            self.assertIn("HTTP 500", str(ctx.exception))
            self.assertEqual(len(CaptureHandler.captured), 1)
            self.assertEqual(client.flush(), 1)
            self.assertEqual(len(CaptureHandler.captured), 2)
            self.assertEqual(CaptureHandler.captured[1]["payload"]["spans"][0]["operation"], "op")
        finally:
            client.close()

    def test_background_flush_and_close(self):
        client = TracedClient(self.base_url, flush_interval=0.05, batch_size=10)
        client.record_span(
            Span(
                trace_id=generate_trace_id(),
                span_id=generate_span_id(),
                service="svc",
                operation="background",
                start_time=1,
                end_time=2,
            )
        )
        deadline = threading.Event()
        for _ in range(100):
            if CaptureHandler.captured:
                break
            deadline.wait(0.02)
        self.assertEqual(len(CaptureHandler.captured), 1)
        client.close()

    def test_limits_and_closed_state(self):
        with self.assertRaises(ValueError):
            TracedClient(self.base_url, batch_size=501)
        with self.assertRaises(ValueError):
            TracedClient("")
        span = Span(
            trace_id=generate_trace_id(),
            span_id=generate_span_id(),
            service="svc",
            operation="op",
            start_time=1,
            end_time=0,
        )
        self.assertEqual(span.to_dict()["end_time"], 1)
        with self.assertRaises(ValueError):
            span.set_status("failed")
        client = TracedClient(self.base_url, flush_interval=None)
        client.close()
        with self.assertRaises(TracedError):
            client.record_span(span)


if __name__ == "__main__":
    unittest.main()
