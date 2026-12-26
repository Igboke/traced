"""Thin buffered exporter SDK for Traced.

The SDK never owns storage, sampling policy, or trace assembly. It buffers finished spans
and sends them to the Traced API in batches; the server validates, assembles, and retains
them.
"""

from .client import Span, TracedClient, TracedError, generate_span_id, generate_trace_id

__all__ = [
    "Span",
    "TracedClient",
    "TracedError",
    "generate_span_id",
    "generate_trace_id",
]
__version__ = "2.0.0"
