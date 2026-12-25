package app_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"traced/internal/adapters/memory"
	"traced/internal/app"
	"traced/internal/domain"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Set(now time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

func traceID(n int) string {
	return fmt.Sprintf("aaaaaaaa-aaaa-aaaa-aaaa-%012x", n)
}

func spanID(n int) string {
	return fmt.Sprintf("bbbbbbbb-bbbb-bbbb-bbbb-%012x", n)
}

func rootSpan(traceN, spanN int, start time.Time, status string) domain.Span {
	return domain.Span{
		TraceID:   traceID(traceN),
		SpanID:    spanID(spanN),
		Service:   "checkout",
		Operation: "place_order",
		StartTime: start.UnixNano(),
		EndTime:   start.Add(100 * time.Millisecond).UnixNano(),
		Status:    status,
	}
}

func TestIngestDropsStaleAndKeepsBoundary(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	window := time.Minute
	clock := &fakeClock{now: base.Add(time.Hour)}
	store := memory.NewStore(4)
	service := app.NewService(store, clock, window)
	ctx := context.Background()

	cutoff := clock.Now().Add(-window)
	stale := rootSpan(1, 1, cutoff.Add(-time.Nanosecond), domain.StatusOK)
	atBoundary := rootSpan(2, 2, cutoff, domain.StatusOK)
	fresh := rootSpan(3, 3, cutoff.Add(time.Second), domain.StatusOK)
	// Add a child error on the fresh trace to prove the whole pipeline still works.
	child := domain.Span{
		TraceID:      fresh.TraceID,
		SpanID:       spanID(33),
		ParentSpanID: fresh.SpanID,
		Service:      "payment",
		Operation:    "authorise",
		StartTime:    cutoff.Add(1200 * time.Millisecond).UnixNano(),
		EndTime:      cutoff.Add(1300 * time.Millisecond).UnixNano(),
		Status:       domain.StatusError,
	}

	result, err := service.Ingest(ctx, []domain.Span{stale, atBoundary, fresh, child})
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if result.Accepted != 3 || result.Dropped != 1 {
		t.Fatalf("Ingest result = %+v; want accepted=3 dropped=1", result)
	}

	traces, total, err := service.ListTraces(ctx, domain.ListFilter{Limit: 20})
	if err != nil {
		t.Fatalf("ListTraces: %v", err)
	}
	if total != 2 || len(traces) != 2 {
		t.Fatalf("total=%d len=%d; want 2", total, len(traces))
	}
	if _, err := service.GetTrace(ctx, stale.TraceID); !errors.Is(err, domain.ErrTraceNotFound) {
		t.Fatalf("stale trace lookup error = %v; want ErrTraceNotFound", err)
	}

	found, err := service.GetTrace(ctx, fresh.TraceID)
	if err != nil {
		t.Fatalf("fresh trace lookup: %v", err)
	}
	if len(found.Spans) != 2 {
		t.Fatalf("fresh trace spans = %d; want 2", len(found.Spans))
	}
	boundary, err := service.GetTrace(ctx, atBoundary.TraceID)
	if err != nil {
		t.Fatalf("boundary trace lookup: %v", err)
	}
	if len(boundary.Spans) != 1 {
		t.Fatalf("boundary trace spans = %d; want 1", len(boundary.Spans))
	}
}

func TestReadsApplyCutoffBeforeBackgroundEviction(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	window := time.Minute
	clock := &fakeClock{now: base}
	store := memory.NewStore(4)
	service := app.NewService(store, clock, window)
	ctx := context.Background()

	span := rootSpan(1, 1, base, domain.StatusOK)
	if _, err := service.Ingest(ctx, []domain.Span{span}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	// At exactly root start + window, the root is still at the inclusive boundary.
	clock.Set(base.Add(window))
	if _, total, err := service.ListTraces(ctx, domain.ListFilter{Limit: 20}); err != nil || total != 1 {
		t.Fatalf("at boundary: total=%d err=%v; want 1,nil", total, err)
	}
	if _, err := service.GetTrace(ctx, span.TraceID); err != nil {
		t.Fatalf("at boundary detail: %v", err)
	}

	// One nanosecond past the boundary, reads hide the trace even before Evict runs.
	clock.Set(base.Add(window + time.Nanosecond))
	if _, total, err := service.ListTraces(ctx, domain.ListFilter{Limit: 20}); err != nil || total != 0 {
		t.Fatalf("past boundary list: total=%d err=%v; want 0,nil", total, err)
	}
	if _, err := service.GetTrace(ctx, span.TraceID); !errors.Is(err, domain.ErrTraceNotFound) {
		t.Fatalf("past boundary detail error = %v; want ErrTraceNotFound", err)
	}

	// The store still holds it until eviction runs, then removes it.
	raw, rawTotal, err := store.List(ctx, 0, domain.ListFilter{Limit: 20})
	if err != nil || rawTotal != 1 || len(raw) != 1 {
		t.Fatalf("raw store before eviction: total=%d len=%d err=%v; want 1,1,nil", rawTotal, len(raw), err)
	}
	removed, err := service.EvictExpired(ctx)
	if err != nil || removed != 1 {
		t.Fatalf("EvictExpired: removed=%d err=%v; want 1,nil", removed, err)
	}
	_, rawTotal, _ = store.List(ctx, 0, domain.ListFilter{Limit: 20})
	if rawTotal != 0 {
		t.Fatalf("raw store after eviction total=%d; want 0", rawTotal)
	}
}

func TestGetTraceNormalizesCaseAndValidatesUUID(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	clock := &fakeClock{now: base}
	store := memory.NewStore(2)
	service := app.NewService(store, clock, time.Minute)
	ctx := context.Background()

	span := rootSpan(1, 1, base, domain.StatusOK)
	if _, err := service.Ingest(ctx, []domain.Span{span}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	detail, err := service.GetTrace(ctx, strings.ToUpper(span.TraceID))
	if err != nil || detail.TraceID != span.TraceID {
		t.Fatalf("uppercase lookup: detail.TraceID=%q err=%v", detail.TraceID, err)
	}
	if _, err := service.GetTrace(ctx, "not-a-uuid"); !errors.Is(err, domain.ErrInvalidTraceID) {
		t.Fatalf("invalid id error = %v; want ErrInvalidTraceID", err)
	}
	if _, err := service.GetTrace(ctx, traceID(999)); !errors.Is(err, domain.ErrTraceNotFound) {
		t.Fatalf("missing id error = %v; want ErrTraceNotFound", err)
	}
}

func TestListTracesValidatesFilterAndEmptyResultIsNonNil(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	service := app.NewService(memory.NewStore(2), clock, time.Minute)
	ctx := context.Background()

	traces, total, err := service.ListTraces(ctx, domain.ListFilter{Limit: 20})
	if err != nil || total != 0 || traces == nil || len(traces) != 0 {
		t.Fatalf("empty list: traces=%#v total=%d err=%v", traces, total, err)
	}
	if _, _, err := service.ListTraces(ctx, domain.ListFilter{Limit: 0}); err == nil {
		t.Fatal("invalid filter should fail")
	}
	result, err := service.Ingest(ctx, nil)
	if err != nil || result.Accepted != 0 || result.Dropped != 0 {
		t.Fatalf("empty ingest = %+v, %v", result, err)
	}
}

func TestEvictorRemovesExpiredDataWithoutRequests(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	window := 100 * time.Millisecond
	clock := &fakeClock{now: base}
	store := memory.NewStore(4)
	service := app.NewService(store, clock, window)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	span := rootSpan(1, 1, base, domain.StatusOK)
	if _, err := service.Ingest(ctx, []domain.Span{span}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	// Move past the window. No HTTP/ingest request happens from here on.
	clock.Set(base.Add(window + time.Nanosecond))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	evictor := app.NewEvictor(service, 2*time.Millisecond, logger)
	done := make(chan struct{})
	go func() {
		evictor.Run(ctx)
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		_, total, err := store.List(context.Background(), 0, domain.ListFilter{Limit: 20})
		if err != nil {
			t.Fatalf("store.List: %v", err)
		}
		if total == 0 {
			break // physically removed by the background evictor
		}
		if time.Now().After(deadline) {
			t.Fatal("evictor did not remove expired trace within deadline")
		}
		time.Sleep(2 * time.Millisecond)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("evictor did not stop after context cancellation")
	}
}
