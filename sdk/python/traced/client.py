"""Buffered client and context-manager helpers for the Traced native API."""

from __future__ import annotations

import contextlib
import contextvars
import gzip
import json
import secrets
import threading
import time
import urllib.error
import urllib.request
from dataclasses import dataclass, field
from typing import Any, Callable, Dict, Iterable, Iterator, List, Optional

MAX_BATCH_SIZE = 500
MAX_TAGS = 50
MAX_TAG_VALUE_LEN = 1024
MAX_STRING_LEN = 256

_current_span: contextvars.ContextVar[Optional["Span"]] = contextvars.ContextVar(
    "traced_current_span", default=None
)


class TracedError(RuntimeError):
    """Raised when the Traced API rejects a batch or cannot be reached."""


def generate_trace_id() -> str:
    """Return a random OpenTelemetry-style 32-hex trace ID."""
    return secrets.token_hex(16)


def generate_span_id() -> str:
    """Return a random OpenTelemetry-style 16-hex span ID."""
    return secrets.token_hex(8)


@dataclass
class Span:
    """One span payload matching the Traced `/spans` wire schema."""

    trace_id: str
    span_id: str
    service: str
    operation: str
    start_time: int
    end_time: int
    status: str = "ok"
    parent_span_id: str = ""
    tags: Dict[str, str] = field(default_factory=dict)

    def set_tag(self, key: str, value: Any) -> None:
        """Set a string tag, enforcing the server's native schema limits locally."""
        if len(self.tags) >= MAX_TAGS and key not in self.tags:
            raise ValueError(f"a span may have at most {MAX_TAGS} tags")
        text = _stringify(value)
        if len(text) > MAX_TAG_VALUE_LEN:
            text = text[:MAX_TAG_VALUE_LEN]
        self.tags[str(key)[:128]] = text

    def set_status(self, status: str) -> None:
        if status not in ("ok", "error"):
            raise ValueError("status must be 'ok' or 'error'")
        self.status = status

    def to_dict(self) -> Dict[str, Any]:
        payload: Dict[str, Any] = {
            "trace_id": self.trace_id,
            "span_id": self.span_id,
            "service": self.service[:MAX_STRING_LEN],
            "operation": self.operation[:MAX_STRING_LEN],
            "start_time": int(self.start_time),
            "end_time": max(int(self.start_time), int(self.end_time)),
            "status": self.status,
        }
        if self.parent_span_id:
            payload["parent_span_id"] = self.parent_span_id
        if self.tags:
            payload["tags"] = dict(self.tags)
        return payload


def _stringify(value: Any) -> str:
    if isinstance(value, str):
        return value
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, (int, float)):
        return str(value)
    return json.dumps(value, separators=(",", ":"), sort_keys=True, default=str)


class TracedClient:
    """Buffered, thread-safe exporter for the Traced native ingestion API.

    Args:
        base_url: Traced API origin, for example ``http://localhost:8080``. When Traced is
            served through its bundled nginx proxy, ``http://localhost:8081`` also works.
        api_key: Project API key with the ``ingest`` scope. Required when the server runs with
            ``AUTH_ENABLED=true``; optional in compatibility mode.
        service_name: Default service name used by :meth:`span_context` and ``start_span``.
        batch_size: Maximum spans per HTTP request (1–500).
        flush_interval: Seconds between background flushes. ``None`` disables the background
            thread; batches still flush when full and on :meth:`close`.
        timeout: Per-request HTTP timeout in seconds.
        gzip: Compress request bodies with gzip when True.
        on_error: Optional callback receiving exceptions from background flushes. When unset,
            background errors are raised by :meth:`close`.
        max_pending: Maximum buffered spans before :meth:`record_span` calls a synchronous
            flush. Defaults to twice ``batch_size``.
    """

    def __init__(
        self,
        base_url: str,
        api_key: Optional[str] = None,
        *,
        service_name: str = "app",
        batch_size: int = 200,
        flush_interval: Optional[float] = 2.0,
        timeout: float = 5.0,
        gzip: bool = False,
        on_error: Optional[Callable[[Exception], None]] = None,
        max_pending: Optional[int] = None,
    ) -> None:
        if not base_url.strip():
            raise ValueError("base_url is required")
        if not 1 <= batch_size <= MAX_BATCH_SIZE:
            raise ValueError(f"batch_size must be between 1 and {MAX_BATCH_SIZE}")
        self.base_url = base_url.rstrip("/")
        self.api_key = api_key
        self.service_name = service_name
        self.batch_size = batch_size
        self.timeout = timeout
        self.gzip = gzip
        self.on_error = on_error
        self.max_pending = max_pending or batch_size * 2

        self._mu = threading.Lock()
        self._flush_mu = threading.Lock()
        self._buffer: List[Dict[str, Any]] = []
        self._closed = False
        self._background_error: Optional[Exception] = None
        self._stop = threading.Event()
        self._thread: Optional[threading.Thread] = None

        if flush_interval is not None and flush_interval > 0:
            self._thread = threading.Thread(
                target=self._run_flush_loop,
                args=(flush_interval,),
                name="traced-flusher",
                daemon=True,
            )
            self._thread.start()

    def record_span(self, span: Span) -> None:
        """Queue a finished span for the next flush."""
        payload = span.to_dict()
        should_flush = False
        with self._mu:
            if self._closed:
                raise TracedError("client is closed")
            self._buffer.append(payload)
            should_flush = len(self._buffer) >= self.max_pending
        if should_flush:
            self.flush()

    def start_span(
        self,
        operation: str,
        *,
        service: Optional[str] = None,
        trace_id: Optional[str] = None,
        parent_span_id: Optional[str] = None,
        span_id: Optional[str] = None,
        tags: Optional[Dict[str, Any]] = None,
        start_time: Optional[int] = None,
    ) -> Span:
        """Create a span linked to the active context-parent when one exists."""
        current = _current_span.get()
        if trace_id is None:
            trace_id = current.trace_id if current else generate_trace_id()
        if parent_span_id is None and current is not None and current.trace_id == trace_id:
            parent_span_id = current.span_id
        span = Span(
            trace_id=trace_id,
            span_id=span_id or generate_span_id(),
            parent_span_id=parent_span_id or "",
            service=(service or self.service_name)[:MAX_STRING_LEN],
            operation=operation[:MAX_STRING_LEN],
            start_time=start_time if start_time is not None else time.time_ns(),
            end_time=start_time if start_time is not None else time.time_ns(),
        )
        if tags:
            for key, value in tags.items():
                span.set_tag(key, value)
        return span

    @contextlib.contextmanager
    def span_context(
        self,
        operation: str,
        *,
        service: Optional[str] = None,
        trace_id: Optional[str] = None,
        parent_span_id: Optional[str] = None,
        tags: Optional[Dict[str, Any]] = None,
    ) -> Iterator[Span]:
        """Record a span around a block, capturing duration and exception status.

        Nested contexts automatically share the trace ID and parent span ID. The context
        manager only marks ``status='error'`` and records the span; it does not swallow the
        exception.
        """
        span = self.start_span(
            operation,
            service=service,
            trace_id=trace_id,
            parent_span_id=parent_span_id,
            tags=tags,
        )
        token = _current_span.set(span)
        try:
            yield span
        except BaseException:
            span.set_status("error")
            raise
        finally:
            span.end_time = time.time_ns()
            _current_span.reset(token)
            self.record_span(span)

    def _run_flush_loop(self, interval: float) -> None:
        while not self._stop.wait(interval):
            try:
                self.flush()
            except Exception as exc:  # pragma: no cover - exercised via injected network failure
                if self.on_error is not None:
                    try:
                        self.on_error(exc)
                    except Exception:
                        pass
                else:
                    with self._mu:
                        if self._background_error is None:
                            self._background_error = exc

    def flush(self) -> int:
        """Synchronously send all buffered spans in batches. Returns spans sent."""
        with self._flush_mu:
            sent = 0
            while True:
                with self._mu:
                    if not self._buffer:
                        return sent
                    batch = self._buffer[: self.batch_size]
                    del self._buffer[: len(batch)]
                try:
                    self._send(batch)
                except Exception:
                    # Re-queue unsent spans at the front so the next flush retries them.
                    with self._mu:
                        self._buffer[0:0] = batch
                    raise
                sent += len(batch)

    def _send(self, batch: Iterable[Dict[str, Any]]) -> None:
        body = json.dumps({"spans": list(batch)}, separators=(",", ":")).encode("utf-8")
        headers = {"Content-Type": "application/json", "User-Agent": "traced-sdk-python/2.0"}
        if self.api_key:
            headers["X-API-Key"] = self.api_key
        if self.gzip:
            body = gzip.compress(body)
            headers["Content-Encoding"] = "gzip"
        request = urllib.request.Request(
            f"{self.base_url}/spans",
            data=body,
            headers=headers,
            method="POST",
        )
        try:
            with urllib.request.urlopen(request, timeout=self.timeout) as response:
                status = response.status
                response.read()
        except urllib.error.HTTPError as exc:
            detail = ""
            try:
                detail = exc.read().decode("utf-8", errors="replace")[:512]
            except Exception:
                pass
            raise TracedError(f"Traced API returned HTTP {exc.code}: {detail}") from exc
        except urllib.error.URLError as exc:
            raise TracedError(f"could not reach Traced API: {exc.reason}") from exc
        if status not in (200, 202):
            raise TracedError(f"unexpected Traced API status {status}")

    def close(self) -> None:
        """Flush, stop the background thread, and mark the client closed."""
        self._stop.set()
        if self._thread is not None:
            self._thread.join(timeout=self.timeout + 1)
        with self._mu:
            if self._closed:
                return
            self._closed = True
            background_error = self._background_error
        try:
            self.flush()
        finally:
            if background_error is not None:
                raise TracedError(f"background flush failed: {background_error}") from background_error

    def __enter__(self) -> "TracedClient":
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        self.close()
