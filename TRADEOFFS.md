# Trade-offs

I built Traced as one Go 1.26 process using only the standard library. The contract asks for
a rolling window of recent traces, not durable history, so I kept storage in memory and spent
my effort on correctness under concurrent, out-of-order ingestion. Numbers below are from a
4 vCPU Intel i3-1005G1, 7.7 GiB RAM WSL2 host.

## Storage: flat traces in a sharded in-memory store

Each trace is a `map[span_id]Span` keyed by `trace_id`; derived fields (canonical root, error
count, max span start, eviction anchor) are recomputed from its spans on every upsert. That
makes out-of-order arrival trivial: I never look up parents on write, and a trace becomes
visible once a parentless root exists. The cost is that a trace with thousands of spans gets
slower per write, since metadata is O(spans). Normal traces have 2–5 spans; replacing a
child in a three-span trace measured 3.6 µs and two allocations. For huge traces I would make
metadata incremental or cap spans per trace.

The store uses 64 shards keyed by FNV-1a of the normalized trace ID. Each shard has one mutex,
its trace map, and a min-heap of expiry entries. All spans of a trace share a shard, so a
trace update is atomic without a global lock; unrelated traces rarely contend. The cost is
that `GET /traces` is not a globally atomic snapshot: it visits shards one at a time and
returns `total` for the set it examined. A concurrent write can appear in an earlier shard
and not a later one. I accepted that for a polling dashboard; a strict snapshot would need
versioning or a global lock on the ingest path.

After GC, live heap is about 506 B per span / 1.5 KB per trace at 100k traces (144.7 MB).
I did not add pooling or compact encoding; that would trade clearer code for savings this
workload does not need yet.

## Eviction: event time, a heap, and lazy deletion

The window uses span `start_time`: `cutoff = now - WINDOW_MINUTES`. Ingest silently drops
spans older than the cutoff; list and detail also apply the cutoff at read time. A rooted
trace expires when its root start is before cutoff; an orphan expires when its latest span
start is before cutoff, so orphan buffers cannot live forever. The boundary is inclusive:
exactly at cutoff stays, one nanosecond older is out.

A background goroutine ticks every second and calls `Evict(cutoff)` per shard. Whenever a
trace's anchor changes, I push `{anchor, trace_id}` onto the shard heap; on pop I delete only
if the trace still exists and its current anchor equals the popped anchor. Old entries stay
in place and are ignored when stale. This avoids searching or mutating the heap on updates
and keeps a tick proportional to expired entries. The price is that stale entries briefly
occupy heap memory. A steady-state tick with nothing expired measured ~1 µs and zero
allocations.

Reads still check the cutoff themselves, so a late ticker never returns expired data; the
ticker only reclaims memory. A fake-clock test advances time and runs the evictor with no
HTTP requests, which is how I know eviction is not request-driven. Limits are a one-second
reclamation lag and bursts inside the window cannot be evicted early.

## The list optimisation I actually needed

My first `List` built a summary for every matching trace and sorted the whole slice. At 100k
traces with `limit=20` it took 176 ms and allocated 43 MB per call, almost all wasted work.
I replaced it with a bounded worst-first min-heap that keeps only `limit` summaries while
counting every match for `total`. At 100k traces, `limit=20` went from 176 ms / 43 MB to
12 ms / 3.9 KB; `limit=1000` went from 270 ms / 43 MB to 18 ms / 186 KB. A new test compares
the heap result against a brute-force sort across tie-heavy start times, limits, filters and
cutoffs, including hidden orphans and expired decoys. I did not add a time index because
scanning metadata is still fast enough here; it is the next thing to optimise.

## What breaks first at 10×

The default run uses 20 workers; 10× means 200 workers at the same per-worker rate. A
30-second burst produced 70,423 traces / 246,695 spans (~2,347 traces/s, ~8,223 spans/s), and
the verifier passed with `missing=0`, `span_mismatches=0`. API CPU peaked at 88.5% of one
core (the host has four), and `GET /traces?limit=20` stayed at or below 34 ms. CPU, locks and
list latency did not break in that run.

Memory is the ceiling. Process RSS reached 208.7 MiB for 70,423 traces (about 3.1 KB per
trace with Go runtime overhead). A sustained 10× rate over the full 30-minute window would
hold about 4.2 million traces: roughly 13 GB by process RSS, or about 6.4 GB by the benchmark's
1.5 KB/trace live-heap figure — above this machine's 7.66 GiB before runtime overhead. This
is extrapolation: I ran the 30-second burst, not a 30-minute 10× window. The first failure
at sustained 10× is therefore the in-memory window, with GC pressure before any lock becomes
the bottleneck; after that a restart loses everything.

## Other deliberate limits

The API has no authentication or rate limiting, and CORS is `*` because there are no cookies
or credentials; it should not be exposed publicly as-is. The 32 MiB body cap allows the worst
valid tag payload while bounding one request, but a client can still open many requests, so
aggregate admission control is the missing next layer. Timeouts and graceful shutdown are
set, and batches are validated completely before any write.

With more time I would expose metrics outside the process (heap, window size, eviction lag,
lock wait, request latency), then move `TraceRepository` behind a durable or time-series store
when persistence or multiple replicas are required. For the in-memory version I would add time
buckets and a harder per-trace span budget before raising load.
