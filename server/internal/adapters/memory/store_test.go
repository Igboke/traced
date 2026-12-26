package memory

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"traced/internal/domain"
)

func ms(value int64) int64 {
	return value * int64(time.Millisecond)
}

func testTraceID(n int) string {
	return fmt.Sprintf("11111111-1111-1111-1111-%012x", n)
}

func testSpanID(n int) string {
	return fmt.Sprintf("22222222-2222-2222-2222-%012x", n)
}

func testSpan(traceID, spanID, parentID, service, operation string, startMs, endMs int64, status string) domain.Span {
	return domain.Span{
		TraceID:      traceID,
		SpanID:       spanID,
		ParentSpanID: parentID,
		Service:      service,
		Operation:    operation,
		StartTime:    ms(startMs),
		EndTime:      ms(endMs),
		Status:       status,
	}
}

func mustUpsert(t *testing.T, store *Store, spans ...domain.Span) {
	t.Helper()
	if err := store.Upsert(context.Background(), domain.DefaultProjectID, spans); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
}

func mustList(t *testing.T, store *Store, cutoff int64, filter domain.ListFilter) ([]domain.TraceSummary, int) {
	t.Helper()
	traces, total, err := store.List(context.Background(), domain.DefaultProjectID, cutoff, filter)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return traces, total
}

func TestOutOfOrderAssembly(t *testing.T) {
	store := NewStore(4)
	traceID := testTraceID(1)
	rootID, child1ID, child2ID := testSpanID(1), testSpanID(2), testSpanID(3)

	root := testSpan(traceID, rootID, "", "checkout", "place_order", 100, 250, domain.StatusOK)
	child1 := testSpan(traceID, child1ID, rootID, "inventory", "reserve_stock", 110, 170, domain.StatusOK)
	child2 := testSpan(traceID, child2ID, rootID, "payment", "authorise", 180, 230, domain.StatusError)

	// Children arrive first: trace must exist in storage but remain invisible.
	mustUpsert(t, store, child1, child2)
	traces, total := mustList(t, store, 0, domain.ListFilter{Limit: 20})
	if total != 0 || len(traces) != 0 {
		t.Fatalf("rootless trace must be hidden: total=%d traces=%+v", total, traces)
	}
	if _, found, err := store.Get(context.Background(), domain.DefaultProjectID, traceID, 0, false); err != nil || found {
		t.Fatalf("rootless detail: found=%v err=%v; want false,nil", found, err)
	}

	// Root arrives: the trace becomes visible with all spans attached.
	mustUpsert(t, store, root)

	traces, total = mustList(t, store, 0, domain.ListFilter{Limit: 20})
	if total != 1 || len(traces) != 1 {
		t.Fatalf("after root: total=%d traces=%+v", total, traces)
	}
	got := traces[0]
	want := domain.TraceSummary{
		TraceID:       traceID,
		RootService:   "checkout",
		RootOperation: "place_order",
		SpanCount:     3,
		DurationMs:    150,
		StartTime:     ms(100),
		Status:        domain.StatusError,
	}
	if got != want {
		t.Fatalf("summary mismatch:\n got %+v\nwant %+v", got, want)
	}

	detail, found, err := store.Get(context.Background(), domain.DefaultProjectID, traceID, 0, false)
	if err != nil || !found {
		t.Fatalf("Get: found=%v err=%v", found, err)
	}
	if detail.TraceID != traceID || len(detail.Spans) != 3 {
		t.Fatalf("detail = %+v", detail)
	}
	for i, wantStart := range []int64{ms(100), ms(110), ms(180)} {
		if detail.Spans[i].StartTime != wantStart {
			t.Fatalf("spans not sorted ascending at %d: %+v", i, detail.Spans)
		}
	}
	if detail.Spans[0].SpanID != rootID || detail.Spans[1].ParentSpanID != rootID {
		t.Fatalf("span identities/parents wrong: %+v", detail.Spans)
	}
}

func TestStatusAggregatesAcrossAllSpans(t *testing.T) {
	store := NewStore(2)
	traceID := testTraceID(1)
	rootID, childID := testSpanID(1), testSpanID(2)
	root := testSpan(traceID, rootID, "", "checkout", "place_order", 100, 200, domain.StatusOK)
	child := testSpan(traceID, childID, rootID, "payment", "authorise", 120, 150, domain.StatusError)

	mustUpsert(t, store, root)
	traces, _ := mustList(t, store, 0, domain.ListFilter{Limit: 20})
	if traces[0].Status != domain.StatusOK {
		t.Fatalf("status before error child = %q; want ok", traces[0].Status)
	}

	mustUpsert(t, store, child)
	traces, _ = mustList(t, store, 0, domain.ListFilter{Limit: 20})
	if traces[0].Status != domain.StatusError {
		t.Fatalf("status after error child = %q; want error", traces[0].Status)
	}

	// Replacing the error child with an ok version clears the error aggregate.
	childOk := child
	childOk.Status = domain.StatusOK
	mustUpsert(t, store, childOk)
	traces, _ = mustList(t, store, 0, domain.ListFilter{Limit: 20})
	if traces[0].Status != domain.StatusOK {
		t.Fatalf("status after replacing child = %q; want ok", traces[0].Status)
	}
}

func TestDuplicateSpanReplacement(t *testing.T) {
	store := NewStore(2)
	traceID := testTraceID(1)
	rootID, childID := testSpanID(1), testSpanID(2)
	root := testSpan(traceID, rootID, "", "checkout", "place_order", 100, 200, domain.StatusOK)
	child := testSpan(traceID, childID, rootID, "payment", "authorise", 120, 150, domain.StatusOK)

	// Duplicate of the only span must not inflate span_count.
	mustUpsert(t, store, root, root)
	traces, _ := mustList(t, store, 0, domain.ListFilter{Limit: 20})
	if traces[0].SpanCount != 1 {
		t.Fatalf("span_count = %d; want 1", traces[0].SpanCount)
	}

	// Replacing the root updates summary fields and duration.
	rootUpdated := testSpan(traceID, rootID, "", "checkout", "place_order_v2", 90, 290, domain.StatusError)
	mustUpsert(t, store, rootUpdated, child)
	traces, _ = mustList(t, store, 0, domain.ListFilter{Limit: 20})
	got := traces[0]
	if got.SpanCount != 2 || got.RootOperation != "place_order_v2" || got.StartTime != ms(90) || got.DurationMs != 200 || got.Status != domain.StatusError {
		t.Fatalf("summary after replacement = %+v", got)
	}

	// Replacing the child with ok leaves only the error root, so status stays error.
	mustUpsert(t, store, child)
	traces, _ = mustList(t, store, 0, domain.ListFilter{Limit: 20})
	if traces[0].Status != domain.StatusError {
		t.Fatalf("status = %q; want error from root", traces[0].Status)
	}
	rootOk := rootUpdated
	rootOk.Status = domain.StatusOK
	mustUpsert(t, store, rootOk)
	traces, _ = mustList(t, store, 0, domain.ListFilter{Limit: 20})
	if traces[0].Status != domain.StatusOK || traces[0].SpanCount != 2 {
		t.Fatalf("summary = %+v; want ok with 2 spans", traces[0])
	}
}

func TestCanonicalRootAndDeterministicDetailTieBreak(t *testing.T) {
	store := NewStore(2)
	traceID := testTraceID(1)
	rootA, rootB := testSpanID(1), testSpanID(0) // rootB has smaller id for tie-break
	sameStartA := testSpan(traceID, rootA, "", "svc-a", "op-a", 100, 200, domain.StatusOK)
	sameStartB := testSpan(traceID, rootB, "", "svc-b", "op-b", 100, 300, domain.StatusOK)

	// Insert the lexicographically larger span id first; canonical tie-break must pick rootB.
	mustUpsert(t, store, sameStartA)
	mustUpsert(t, store, sameStartB)
	traces, _ := mustList(t, store, 0, domain.ListFilter{Limit: 20})
	got := traces[0]
	if got.RootService != "svc-b" || got.RootOperation != "op-b" || got.DurationMs != 200 || got.SpanCount != 2 {
		t.Fatalf("tie-break summary = %+v", got)
	}

	// An earlier root overrides both.
	earlier := testSpan(traceID, testSpanID(5), "", "svc-early", "op-early", 50, 70, domain.StatusOK)
	mustUpsert(t, store, earlier)
	traces, _ = mustList(t, store, 0, domain.ListFilter{Limit: 20})
	got = traces[0]
	if got.RootService != "svc-early" || got.StartTime != ms(50) || got.DurationMs != 20 || got.SpanCount != 3 {
		t.Fatalf("earlier root summary = %+v", got)
	}

	// Detail ordering: start ascending, then span id ascending.
	detail, found, err := store.Get(context.Background(), domain.DefaultProjectID, traceID, 0, false)
	if err != nil || !found {
		t.Fatalf("Get: found=%v err=%v", found, err)
	}
	if len(detail.Spans) != 3 {
		t.Fatalf("detail spans = %d; want 3", len(detail.Spans))
	}
	if detail.Spans[0].SpanID != testSpanID(5) || detail.Spans[1].SpanID != rootB || detail.Spans[2].SpanID != rootA {
		t.Fatalf("unexpected detail order: %+v", detail.Spans)
	}
}

func TestListFilteringOrderingLimitAndTotal(t *testing.T) {
	store := NewStore(4)
	// Rooted traces at 100, 200, 300, 300 ms; testTraceID(4) sorts after testTraceID(3).
	for i, start := range []int64{100, 200, 300, 300} {
		traceID := testTraceID(i + 1)
		root := testSpan(traceID, testSpanID(i+1), "", "svc", "op", start, start+10, domain.StatusOK)
		mustUpsert(t, store, root)
	}
	// A true rootless orphan (has a parent) that must never be listed.
	orphanTrace := testTraceID(98)
	mustUpsert(t, store, testSpan(orphanTrace, testSpanID(98), testSpanID(80), "orphan", "child", 400, 410, domain.StatusOK))

	traces, total := mustList(t, store, ms(100), domain.ListFilter{Limit: 20})
	if total != 4 || len(traces) != 4 {
		t.Fatalf("total=%d len=%d; want 4", total, len(traces))
	}
	wantOrder := []string{testTraceID(3), testTraceID(4), testTraceID(2), testTraceID(1)}
	for i, want := range wantOrder {
		if traces[i].TraceID != want {
			t.Fatalf("order[%d] = %s; want %s (all=%v)", i, traces[i].TraceID, want, traces)
		}
	}

	// Limit applies after total is computed.
	limited, total := mustList(t, store, ms(100), domain.ListFilter{Limit: 2})
	if total != 4 || len(limited) != 2 || limited[0].TraceID != testTraceID(3) || limited[1].TraceID != testTraceID(4) {
		t.Fatalf("limit: total=%d traces=%+v", total, limited)
	}

	// Cutoff is inclusive; anchors strictly older than cutoff are out.
	traces, total = mustList(t, store, ms(300), domain.ListFilter{Limit: 20})
	if total != 2 || len(traces) != 2 || traces[0].TraceID != testTraceID(3) || traces[1].TraceID != testTraceID(4) {
		t.Fatalf("cutoff boundary: total=%d traces=%+v", total, traces)
	}
	traces, total = mustList(t, store, ms(300)+1, domain.ListFilter{Limit: 20})
	if total != 0 || len(traces) != 0 {
		t.Fatalf("after 300ms: total=%d traces=%+v", total, traces)
	}

	// after is inclusive, before is exclusive.
	after, before := ms(200), ms(300)
	traces, total = mustList(t, store, ms(100), domain.ListFilter{Limit: 20, After: &after, Before: &before})
	if total != 1 || len(traces) != 1 || traces[0].TraceID != testTraceID(2) {
		t.Fatalf("after/before range: total=%d traces=%+v", total, traces)
	}
	after200 := ms(200)
	traces, total = mustList(t, store, ms(100), domain.ListFilter{Limit: 20, After: &after200})
	if total != 3 || len(traces) != 3 || traces[2].TraceID != testTraceID(2) {
		t.Fatalf("after inclusive: total=%d traces=%+v", total, traces)
	}
	before300 := ms(300)
	traces, total = mustList(t, store, ms(100), domain.ListFilter{Limit: 20, Before: &before300})
	if total != 2 || len(traces) != 2 || traces[0].TraceID != testTraceID(2) || traces[1].TraceID != testTraceID(1) {
		t.Fatalf("before exclusive: total=%d traces=%+v", total, traces)
	}

	// Detail cutoff boundary.
	if _, found, _ := store.Get(context.Background(), domain.DefaultProjectID, testTraceID(1), ms(100), false); !found {
		t.Fatal("detail at exact cutoff should be found")
	}
	if _, found, _ := store.Get(context.Background(), domain.DefaultProjectID, testTraceID(1), ms(100)+1, false); found {
		t.Fatal("detail after cutoff should not be found")
	}

	// Store also enforces filter validation.
	if _, _, err := store.List(context.Background(), domain.DefaultProjectID, 0, domain.ListFilter{Limit: 0}); err == nil {
		t.Fatal("invalid limit should be rejected")
	}
	afterLater := ms(300)
	if _, _, err := store.List(context.Background(), domain.DefaultProjectID, 0, domain.ListFilter{Limit: 20, After: &afterLater, Before: &after}); err == nil {
		t.Fatal("after >= before should be rejected")
	}
}

func TestOrphanRetentionAndExpiry(t *testing.T) {
	store := NewStore(2)

	// A child exactly at the cutoff keeps the orphan alive, so a subsequent root sees it.
	traceA := testTraceID(1)
	orphanA := testSpan(traceA, testSpanID(2), testSpanID(1), "inventory", "reserve_stock", 100, 110, domain.StatusOK)
	mustUpsert(t, store, orphanA)
	removed, err := store.Evict(context.Background(), domain.DefaultProjectID, ms(100))
	if err != nil || removed != 0 {
		t.Fatalf("Evict at orphan boundary: removed=%d err=%v; want 0,nil", removed, err)
	}
	rootA := testSpan(traceA, testSpanID(1), "", "checkout", "place_order", 100, 120, domain.StatusOK)
	mustUpsert(t, store, rootA)
	detail, found, err := store.Get(context.Background(), domain.DefaultProjectID, traceA, ms(100), false)
	if err != nil || !found || len(detail.Spans) != 2 {
		t.Fatalf("late root should attach to retained orphan: found=%v err=%v detail=%+v", found, err, detail)
	}

	// An orphan strictly older than the cutoff is evicted and can no longer attach to a later root.
	traceB := testTraceID(2)
	orphanB := testSpan(traceB, testSpanID(12), testSpanID(11), "inventory", "reserve_stock", 100, 110, domain.StatusOK)
	mustUpsert(t, store, orphanB)
	removed, err = store.Evict(context.Background(), domain.DefaultProjectID, ms(100)+1)
	if err != nil || removed != 2 {
		// Both traceA's root (100ms) and orphanB (latest child 100ms) are now strictly expired.
		t.Fatalf("Evict expired data: removed=%d err=%v; want 2,nil", removed, err)
	}
	rootB := testSpan(traceB, testSpanID(11), "", "checkout", "place_order", 200, 220, domain.StatusOK)
	mustUpsert(t, store, rootB)
	detail, found, err = store.Get(context.Background(), domain.DefaultProjectID, traceB, 0, false)
	if err != nil || !found || len(detail.Spans) != 1 {
		t.Fatalf("root after orphan eviction: found=%v err=%v spans=%+v", found, err, detail.Spans)
	}
}

func TestRootedExpiryBoundaryAndStaleHeapEntries(t *testing.T) {
	store := NewStore(2)
	traceID := testTraceID(1)
	rootID := testSpanID(1)
	child := testSpan(traceID, testSpanID(2), rootID, "payment", "authorise", 100, 120, domain.StatusOK)
	root := testSpan(traceID, rootID, "", "checkout", "place_order", 200, 300, domain.StatusOK)

	// Orphan creates a heap entry at 100ms; root arrival pushes a new anchor at 200ms.
	mustUpsert(t, store, child)
	mustUpsert(t, store, root)

	// Pop the stale 100ms entry: the trace's current anchor is 200ms, so it must survive.
	removed, err := store.Evict(context.Background(), domain.DefaultProjectID, ms(150))
	if err != nil || removed != 0 {
		t.Fatalf("Evict(150ms): removed=%d err=%v; want 0,nil", removed, err)
	}
	detail, found, _ := store.Get(context.Background(), domain.DefaultProjectID, traceID, ms(150), false)
	if !found || len(detail.Spans) != 2 {
		t.Fatalf("live trace was deleted by stale heap entry: found=%v detail=%+v", found, detail)
	}

	// Exactly at root start (the anchor) the trace is still in the window and not evicted.
	removed, err = store.Evict(context.Background(), domain.DefaultProjectID, ms(200))
	if err != nil || removed != 0 {
		t.Fatalf("Evict(200ms): removed=%d err=%v; want 0,nil", removed, err)
	}
	// One nanosecond past the anchor removes it.
	removed, err = store.Evict(context.Background(), domain.DefaultProjectID, ms(200)+1)
	if err != nil || removed != 1 {
		t.Fatalf("Evict(200ms+1ns): removed=%d err=%v; want 1,nil", removed, err)
	}
	traces, total := mustList(t, store, 0, domain.ListFilter{Limit: 20})
	if total != 0 || len(traces) != 0 {
		t.Fatalf("trace still listed after eviction: %+v", traces)
	}
	if _, found, _ := store.Get(context.Background(), domain.DefaultProjectID, traceID, 0, false); found {
		t.Fatal("trace still found after eviction")
	}
}

func TestContextCancellation(t *testing.T) {
	store := NewStore(2)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	span := testSpan(testTraceID(1), testSpanID(1), "", "svc", "op", 100, 200, domain.StatusOK)
	if err := store.Upsert(ctx, domain.DefaultProjectID, []domain.Span{span}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Upsert error = %v; want context.Canceled", err)
	}
	if _, _, err := store.List(ctx, domain.DefaultProjectID, 0, domain.ListFilter{Limit: 20}); !errors.Is(err, context.Canceled) {
		t.Fatalf("List error = %v; want context.Canceled", err)
	}
	if _, _, err := store.Get(ctx, domain.DefaultProjectID, span.TraceID, 0, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("Get error = %v; want context.Canceled", err)
	}
	if _, err := store.Evict(ctx, domain.DefaultProjectID, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("Evict error = %v; want context.Canceled", err)
	}
}

func TestConcurrentWritesReadsAndEviction(t *testing.T) {
	const (
		traceCount        = 64
		workers           = 8
		childrenPerWorker = 40
	)
	store := NewStore(8)
	ctx := context.Background()

	roots := make([]domain.Span, traceCount)
	rootIDs := make([]string, traceCount)
	for i := 0; i < traceCount; i++ {
		rootIDs[i] = testSpanID(100_000 + i)
		roots[i] = testSpan(testTraceID(i+1), rootIDs[i], "", "checkout", "place_order", 1000, 2000, domain.StatusOK)
	}
	if err := store.Upsert(ctx, domain.DefaultProjectID, roots); err != nil {
		t.Fatalf("seed roots: %v", err)
	}

	children := make([]domain.Span, workers*childrenPerWorker)
	expectedCount := make(map[string]int, traceCount)
	expectedError := make(map[string]bool, traceCount)
	for i := 0; i < traceCount; i++ {
		expectedCount[testTraceID(i+1)] = 1
	}
	for seq := 0; seq < len(children); seq++ {
		traceIdx := seq % traceCount
		traceID := testTraceID(traceIdx + 1)
		status := domain.StatusOK
		if seq%7 == 0 {
			status = domain.StatusError
			expectedError[traceID] = true
		}
		children[seq] = testSpan(traceID, testSpanID(200_000+seq), rootIDs[traceIdx], "payment", "charge", 1001+int64(seq%10), 1050, status)
		expectedCount[traceID]++
	}

	stop := make(chan struct{})
	errCh := make(chan error, workers+4)

	var readers sync.WaitGroup
	for r := 0; r < 4; r++ {
		readers.Add(1)
		go func(reader int) {
			defer readers.Done()
			iterations := 0
			for {
				select {
				case <-stop:
					return
				default:
				}
				iterations++

				summaries, total, err := store.List(ctx, domain.DefaultProjectID, 0, domain.ListFilter{Limit: 1000})
				if err != nil {
					errCh <- fmt.Errorf("list: %w", err)
					return
				}
				if total != traceCount || len(summaries) != traceCount {
					errCh <- fmt.Errorf("list totals: total=%d len=%d want=%d", total, len(summaries), traceCount)
					return
				}
				for i := 1; i < len(summaries); i++ {
					prev, cur := summaries[i-1], summaries[i]
					if prev.StartTime < cur.StartTime || (prev.StartTime == cur.StartTime && prev.TraceID > cur.TraceID) {
						errCh <- fmt.Errorf("summaries out of order at %d", i)
						return
					}
				}
				for _, summary := range summaries {
					if summary.SpanCount < 1 || summary.SpanCount > 6 {
						errCh <- fmt.Errorf("span_count out of range during writes: %d", summary.SpanCount)
						return
					}
				}

				traceID := testTraceID(1 + (reader+iterations)%traceCount)
				detail, found, err := store.Get(ctx, domain.DefaultProjectID, traceID, 0, false)
				if err != nil {
					errCh <- fmt.Errorf("get: %w", err)
					return
				}
				if !found || len(detail.Spans) < 1 || len(detail.Spans) > 6 {
					errCh <- fmt.Errorf("detail for %s: found=%v spans=%d", traceID, found, len(detail.Spans))
					return
				}
				for i := 1; i < len(detail.Spans); i++ {
					prev, cur := detail.Spans[i-1], detail.Spans[i]
					if prev.StartTime > cur.StartTime || (prev.StartTime == cur.StartTime && prev.SpanID > cur.SpanID) {
						errCh <- fmt.Errorf("detail out of order at %d", i)
						return
					}
				}
				runtime.Gosched()
			}
		}(r)
	}

	// Concurrent eviction with a cutoff before every span: exercises heap pops and shard locks
	// without deleting live data.
	var evictors sync.WaitGroup
	evictors.Add(1)
	go func() {
		defer evictors.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if removed, err := store.Evict(ctx, domain.DefaultProjectID, 0); err != nil {
				errCh <- fmt.Errorf("evict: %w", err)
				return
			} else if removed != 0 {
				errCh <- fmt.Errorf("unexpected eviction before cutoff: %d", removed)
				return
			}
			runtime.Gosched()
		}
	}()

	var writers sync.WaitGroup
	for w := 0; w < workers; w++ {
		writers.Add(1)
		go func(worker int) {
			defer writers.Done()
			for i := 0; i < childrenPerWorker; i++ {
				seq := worker*childrenPerWorker + i
				if err := store.Upsert(ctx, domain.DefaultProjectID, []domain.Span{children[seq]}); err != nil {
					errCh <- fmt.Errorf("upsert child: %w", err)
					return
				}
				runtime.Gosched()
			}
			// Idempotent duplicate upserts must not change counts or anchors.
			for k := 0; k < 10; k++ {
				seq := worker*childrenPerWorker + k
				if err := store.Upsert(ctx, domain.DefaultProjectID, []domain.Span{roots[worker], children[seq]}); err != nil {
					errCh <- fmt.Errorf("duplicate upsert: %w", err)
					return
				}
			}
		}(w)
	}

	writers.Wait()
	close(stop)
	readers.Wait()
	evictors.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	summaries, total, err := store.List(ctx, domain.DefaultProjectID, 0, domain.ListFilter{Limit: 1000})
	if err != nil || total != traceCount || len(summaries) != traceCount {
		t.Fatalf("final list: total=%d len=%d err=%v", total, len(summaries), err)
	}
	totalSpans := 0
	for _, summary := range summaries {
		totalSpans += summary.SpanCount
		if summary.SpanCount != expectedCount[summary.TraceID] {
			t.Fatalf("trace %s span_count=%d; want %d", summary.TraceID, summary.SpanCount, expectedCount[summary.TraceID])
		}
		wantStatus := domain.StatusOK
		if expectedError[summary.TraceID] {
			wantStatus = domain.StatusError
		}
		if summary.Status != wantStatus {
			t.Fatalf("trace %s status=%q; want %q", summary.TraceID, summary.Status, wantStatus)
		}
		detail, found, err := store.Get(ctx, domain.DefaultProjectID, summary.TraceID, 0, false)
		if err != nil || !found || len(detail.Spans) != expectedCount[summary.TraceID] {
			t.Fatalf("detail %s: found=%v spans=%d err=%v; want %d", summary.TraceID, found, len(detail.Spans), err, expectedCount[summary.TraceID])
		}
	}
	if want := traceCount + workers*childrenPerWorker; totalSpans != want {
		t.Fatalf("total spans=%d; want %d", totalSpans, want)
	}

	// All traces expire together once the cutoff moves past their root start.
	removed, err := store.Evict(ctx, domain.DefaultProjectID, ms(1000))
	if err != nil || removed != 0 {
		t.Fatalf("evict at boundary: removed=%d err=%v; want 0,nil", removed, err)
	}
	removed, err = store.Evict(ctx, domain.DefaultProjectID, ms(1000)+1)
	if err != nil || removed != traceCount {
		t.Fatalf("evict after boundary: removed=%d err=%v; want %d,nil", removed, err, traceCount)
	}
	_, total, _ = store.List(ctx, domain.DefaultProjectID, 0, domain.ListFilter{Limit: 20})
	if total != 0 {
		t.Fatalf("total after final eviction = %d; want 0", total)
	}
}
