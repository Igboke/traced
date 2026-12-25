package memory

import (
	"container/heap"
	"context"
	"sort"

	"traced/internal/domain"
)

// DefaultShards is the number of partitions used by the production store.
const DefaultShards = 64

// Store is a sharded, in-memory implementation of ports.TraceRepository.
type Store struct {
	shards []shard
}

// NewStore creates a store with shardCount partitions. shardCount must be positive.
func NewStore(shardCount int) *Store {
	if shardCount < 1 {
		panic("memory: shard count must be positive")
	}
	shards := make([]shard, shardCount)
	for i := range shards {
		shards[i].traces = make(map[string]*traceRecord)
	}
	return &Store{shards: shards}
}

func (s *Store) shardIndex(traceID string) int {
	// FNV-1a, inlined to avoid per-call allocations.
	const (
		offset64 = uint64(14695981039346656037)
		prime64  = uint64(1099511628211)
	)
	h := offset64
	for i := 0; i < len(traceID); i++ {
		h ^= uint64(traceID[i])
		h *= prime64
	}
	return int(h % uint64(len(s.shards)))
}

// Upsert inserts or replaces spans. Spans are grouped by shard so each involved shard is
// locked once; all spans of one trace share a shard and are applied together.
func (s *Store) Upsert(ctx context.Context, spans []domain.Span) error {
	if len(spans) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	groups := make([][]domain.Span, len(s.shards))
	for _, span := range spans {
		idx := s.shardIndex(span.TraceID)
		groups[idx] = append(groups[idx], span)
	}

	for idx, group := range groups {
		if len(group) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		sh := &s.shards[idx]
		sh.mu.Lock()
		for _, span := range group {
			applySpanLocked(sh, span)
		}
		sh.mu.Unlock()
	}
	return nil
}

// List returns matching in-window trace summaries plus the total match count before limit.
//
// Every shard is scanned to compute total, but only at most limit summaries are retained.
// A bounded heap keyed by "worst first" (lower start_time, then higher trace_id) replaces
// the previous collect-all-and-sort approach. This keeps GET /traces memory proportional to
// limit instead of the number of traces in the window, at the cost of one O(log limit)
// heap operation for each candidate that enters the top limit.
func (s *Store) List(ctx context.Context, cutoff int64, filter domain.ListFilter) ([]domain.TraceSummary, int, error) {
	if err := domain.ValidateListFilter(filter); err != nil {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}

	selected := make(summaryHeap, 0, filter.Limit)
	total := 0
	for i := range s.shards {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		sh := &s.shards[i]
		sh.mu.Lock()
		for traceID, rec := range sh.traces {
			if rec.rootSpanID == "" {
				continue // rootless orphans are never listed
			}
			// For rooted traces relevantStart is root.start_time, kept current by
			// recomputeDerived; reading it avoids a second map lookup per trace.
			rootStart := rec.relevantStart
			if rootStart < cutoff {
				continue
			}
			if filter.After != nil && rootStart < *filter.After {
				continue
			}
			if filter.Before != nil && rootStart >= *filter.Before {
				continue
			}
			total++
			if len(selected) < filter.Limit {
				heap.Push(&selected, summaryFor(rec))
				continue
			}
			worst := &selected[0]
			// Skip building a summary when the candidate is no better than the worst kept:
			// earlier start_time is worse, and on equal start_time a higher trace_id is worse.
			if rootStart < worst.StartTime ||
				(rootStart == worst.StartTime && traceID > worst.TraceID) {
				continue
			}
			selected[0] = summaryFor(rec)
			heap.Fix(&selected, 0)
		}
		sh.mu.Unlock()
	}

	sort.Slice(selected, func(i, j int) bool {
		if selected[i].StartTime != selected[j].StartTime {
			return selected[i].StartTime > selected[j].StartTime
		}
		return selected[i].TraceID < selected[j].TraceID
	})
	return selected, total, nil
}

// summaryHeap is a min-heap under the "worst summary first" relation: lower StartTime is
// worse, and for equal StartTime a lexicographically larger TraceID is worse. The root is
// therefore the element to drop when a better candidate arrives; final output sorts the
// retained elements in the opposite direction (newest first, trace id ascending).
type summaryHeap []domain.TraceSummary

func (h summaryHeap) Len() int { return len(h) }

func (h summaryHeap) Less(i, j int) bool {
	if h[i].StartTime != h[j].StartTime {
		return h[i].StartTime < h[j].StartTime
	}
	return h[i].TraceID > h[j].TraceID
}

func (h summaryHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *summaryHeap) Push(x any) { *h = append(*h, x.(domain.TraceSummary)) }

func (h *summaryHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// Get returns a rooted, in-window trace with spans sorted by start_time ascending.
func (s *Store) Get(ctx context.Context, traceID string, cutoff int64) (domain.TraceDetail, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.TraceDetail{}, false, err
	}

	sh := &s.shards[s.shardIndex(traceID)]
	sh.mu.Lock()
	rec := sh.traces[traceID]
	if rec == nil || rec.rootSpanID == "" {
		sh.mu.Unlock()
		return domain.TraceDetail{}, false, nil
	}
	root, ok := rec.spans[rec.rootSpanID]
	if !ok || root.StartTime < cutoff {
		sh.mu.Unlock()
		return domain.TraceDetail{}, false, nil
	}
	spans := make([]domain.Span, 0, len(rec.spans))
	for _, span := range rec.spans {
		spans = append(spans, span)
	}
	sh.mu.Unlock()

	sort.Slice(spans, func(i, j int) bool {
		if spans[i].StartTime != spans[j].StartTime {
			return spans[i].StartTime < spans[j].StartTime
		}
		return spans[i].SpanID < spans[j].SpanID
	})
	return domain.TraceDetail{TraceID: traceID, Spans: spans}, true, nil
}

// Evict removes traces whose current eviction anchor is strictly older than cutoff.
// Heap entries whose anchor no longer matches the trace are stale and are ignored.
func (s *Store) Evict(ctx context.Context, cutoff int64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	removedTotal := 0
	for i := range s.shards {
		if err := ctx.Err(); err != nil {
			return removedTotal, err
		}
		sh := &s.shards[i]
		sh.mu.Lock()
		for sh.expires.Len() > 0 && sh.expires[0].at < cutoff {
			entry := heap.Pop(&sh.expires).(expiryEntry)
			rec := sh.traces[entry.traceID]
			if rec == nil || !rec.hasRelevant || rec.relevantStart != entry.at {
				continue // stale entry or already removed
			}
			delete(sh.traces, entry.traceID)
			removedTotal++
		}
		sh.mu.Unlock()
	}
	return removedTotal, nil
}

// pushExpiry appends a lazily validated deadline for one trace. Caller must hold shard.mu.
func pushExpiry(sh *shard, at int64, traceID string) {
	heap.Push(&sh.expires, expiryEntry{at: at, traceID: traceID})
}
