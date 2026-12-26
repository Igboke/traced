package memory

import (
	"context"
	"fmt"
	"runtime"
	"testing"

	"traced/internal/domain"
)

// benchSink keeps stores reachable after a benchmark iteration so GC measurements include them.
var benchSink *Store

// benchPopulate inserts traces*3 spans (one root plus two children each) in batches.
func benchPopulate(b *testing.B, store *Store, traces int) {
	b.Helper()
	const batchSize = 500
	batch := make([]domain.Span, 0, batchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := store.Upsert(context.Background(), domain.DefaultProjectID, batch); err != nil {
			b.Fatalf("Upsert: %v", err)
		}
		batch = batch[:0]
	}
	for i := 0; i < traces; i++ {
		traceID := testTraceID(i + 1)
		rootID := testSpanID(i*10 + 1)
		root := testSpan(traceID, rootID, "", "checkout", "place_order", 1_000, 1_200, domain.StatusOK)
		child1 := testSpan(traceID, testSpanID(i*10+2), rootID, "inventory", "reserve_stock", 1_100, 1_150, domain.StatusOK)
		child2 := testSpan(traceID, testSpanID(i*10+3), rootID, "payment", "authorise", 1_150, 1_200, domain.StatusOK)
		batch = append(batch, root, child1, child2)
		if len(batch) >= batchSize {
			flush()
		}
	}
	flush()
}

func benchStore(b *testing.B, traces int) *Store {
	b.Helper()
	store := NewStore(DefaultShards)
	benchPopulate(b, store, traces)
	b.ResetTimer()
	return store
}

// BenchmarkUpsertExistingTraceChild measures replacing a child span inside an existing trace:
// shard lock, trace lookup, span map write, metadata recomputation, and expiry-anchor check.
func BenchmarkUpsertExistingTraceChild(b *testing.B) {
	const traces = 1000
	store := benchStore(b, traces)
	ctx := context.Background()
	replacements := make([]domain.Span, traces)
	for i := 0; i < traces; i++ {
		traceID := testTraceID(i + 1)
		rootID := testSpanID(i*10 + 1)
		replacements[i] = testSpan(traceID, testSpanID(i*10+2), rootID, "inventory", "reserve_stock", 1_100, 1_160, domain.StatusOK)
	}
	benchSink = store
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := store.Upsert(ctx, domain.DefaultProjectID, replacements[i%len(replacements):i%len(replacements)+1]); err != nil {
			b.Fatalf("Upsert: %v", err)
		}
	}
}

// BenchmarkList measures GET /traces' storage work: scanning every trace across all shards,
// applying filters/cutoff, building summaries, sorting, and truncating to limit.
func BenchmarkList(b *testing.B) {
	for _, traces := range []int{1_000, 10_000, 100_000} {
		for _, limit := range []int{20, 1000} {
			b.Run(fmt.Sprintf("traces=%d/limit=%d", traces, limit), func(b *testing.B) {
				store := benchStore(b, traces)
				ctx := context.Background()
				filter := domain.ListFilter{Limit: limit}
				benchSink = store
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if _, _, err := store.List(ctx, domain.DefaultProjectID, 0, filter); err != nil {
						b.Fatalf("List: %v", err)
					}
				}
			})
		}
	}
}

// BenchmarkGet measures one trace detail lookup and sort.
func BenchmarkGet(b *testing.B) {
	for _, traces := range []int{1_000, 10_000, 100_000} {
		b.Run(fmt.Sprintf("traces=%d", traces), func(b *testing.B) {
			store := benchStore(b, traces)
			ctx := context.Background()
			traceID := testTraceID(traces / 2)
			benchSink = store
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, found, err := store.Get(ctx, domain.DefaultProjectID, traceID, 0, false); err != nil || !found {
					b.Fatalf("Get: found=%v err=%v", found, err)
				}
			}
		})
	}
}

// BenchmarkEvictNoExpired measures the steady-state cost of one background eviction tick when
// nothing is expired: lock each shard and inspect its heap top.
func BenchmarkEvictNoExpired(b *testing.B) {
	for _, traces := range []int{1_000, 10_000, 100_000} {
		b.Run(fmt.Sprintf("traces=%d", traces), func(b *testing.B) {
			store := benchStore(b, traces)
			ctx := context.Background()
			benchSink = store
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if removed, err := store.Evict(ctx, domain.DefaultProjectID, 0); err != nil || removed != 0 {
					b.Fatalf("Evict: removed=%d err=%v", removed, err)
				}
			}
		})
	}
}

// BenchmarkFootprint reports live heap bytes per stored span after GC. Run with -benchtime=1x.
func BenchmarkFootprint(b *testing.B) {
	for _, traces := range []int{1_000, 10_000, 100_000} {
		b.Run(fmt.Sprintf("traces=%d", traces), func(b *testing.B) {
			benchSink = nil
			runtime.GC()
			var before runtime.MemStats
			runtime.ReadMemStats(&before)

			store := NewStore(DefaultShards)
			benchPopulate(b, store, traces)
			benchSink = store

			runtime.GC()
			var after runtime.MemStats
			runtime.ReadMemStats(&after)

			spans := traces * 3
			bytesPerTrace := float64(after.HeapAlloc-before.HeapAlloc) / float64(traces)
			bytesPerSpan := float64(after.HeapAlloc-before.HeapAlloc) / float64(spans)
			b.ReportMetric(bytesPerTrace, "B/trace")
			b.ReportMetric(bytesPerSpan, "B/span")
			b.ReportMetric(float64(after.HeapAlloc-before.HeapAlloc)/(1<<20), "MB-live")
		})
	}
}
