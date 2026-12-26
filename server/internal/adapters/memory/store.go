package memory

import (
	"container/heap"
	"context"
	"sort"
	"sync"

	"traced/internal/domain"
)

// DefaultShards is the number of partitions used by each project's in-memory store.
const DefaultShards = 64

// Store is a project-scoped, in-memory implementation of ports.TraceRepository.
// It is intended for local development, tests, and the v1-compatible single-node mode.
type Store struct {
	shardCount int
	mu         sync.Mutex
	projects   map[string]*projectStore
}

type projectStore struct {
	shards []shard
}

// NewStore creates a store whose projects each use shardCount partitions.
func NewStore(shardCount int) *Store {
	if shardCount < 1 {
		panic("memory: shard count must be positive")
	}
	return &Store{
		shardCount: shardCount,
		projects:   make(map[string]*projectStore),
	}
}

func (s *Store) project(projectID string, create bool) *projectStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	ps := s.projects[projectID]
	if ps == nil && create {
		ps = &projectStore{shards: make([]shard, s.shardCount)}
		for i := range ps.shards {
			ps.shards[i].traces = make(map[string]*traceRecord)
		}
		s.projects[projectID] = ps
	}
	return ps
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
	return int(h % uint64(s.shardCount))
}

// Upsert inserts or replaces spans for one project. Spans are grouped by shard so each
// involved shard is locked once; all spans of one trace share a shard and are applied
// together.
func (s *Store) Upsert(ctx context.Context, projectID string, spans []domain.Span) error {
	if len(spans) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	ps := s.project(projectID, true)
	groups := make([][]domain.Span, len(ps.shards))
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
		sh := &ps.shards[idx]
		sh.mu.Lock()
		for _, span := range group {
			applySpanLocked(sh, span)
		}
		sh.mu.Unlock()
	}
	return nil
}

func matchesSummary(summary domain.TraceSummary, filter domain.ListFilter) bool {
	if filter.Service != "" && summary.RootService != filter.Service {
		return false
	}
	if filter.Status != "" && summary.Status != filter.Status {
		return false
	}
	if filter.MinDurationMs != nil && summary.DurationMs < *filter.MinDurationMs {
		return false
	}
	return true
}

func afterCursor(summary domain.TraceSummary, filter domain.ListFilter) bool {
	if filter.CursorStart == nil {
		return true
	}
	if summary.StartTime < *filter.CursorStart {
		return true
	}
	return summary.StartTime == *filter.CursorStart && summary.TraceID > filter.CursorID
}

// List returns matching trace summaries plus the total match count before limit.
//
// Every shard is scanned to compute total, but only at most limit summaries are retained.
// A bounded heap keyed by "worst first" (lower start_time, then higher trace_id) keeps GET
// /traces memory proportional to limit instead of the number of traces in the window.
func (s *Store) List(ctx context.Context, projectID string, cutoff int64, filter domain.ListFilter) ([]domain.TraceSummary, int, error) {
	if err := domain.ValidateListFilter(filter); err != nil {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	ps := s.project(projectID, false)
	if ps == nil {
		return []domain.TraceSummary{}, 0, nil
	}

	selected := make(summaryHeap, 0, filter.Limit)
	total := 0
	for i := range ps.shards {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		sh := &ps.shards[i]
		sh.mu.Lock()
		for traceID, rec := range sh.traces {
			if rec.rootSpanID == "" && !filter.IncludeIncomplete {
				continue // rootless orphans are hidden unless explicitly requested
			}
			start := rec.relevantStart
			if cutoff != domain.NoCutoff && start < cutoff {
				continue
			}
			if filter.After != nil && start < *filter.After {
				continue
			}
			if filter.Before != nil && start >= *filter.Before {
				continue
			}
			summary := summaryFor(rec, traceID)
			if !matchesSummary(summary, filter) {
				continue
			}
			total++
			if !afterCursor(summary, filter) {
				continue
			}
			if len(selected) < filter.Limit {
				heap.Push(&selected, summary)
				continue
			}
			worst := &selected[0]
			// Skip building a summary when the candidate is no better than the worst kept:
			// earlier start_time is worse, and on equal start_time a higher trace_id is worse.
			if summary.StartTime < worst.StartTime ||
				(summary.StartTime == worst.StartTime && summary.TraceID > worst.TraceID) {
				continue
			}
			selected[0] = summary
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

// Get returns a trace with spans sorted by start_time ascending, then span_id ascending.
func (s *Store) Get(ctx context.Context, projectID, traceID string, cutoff int64, includeIncomplete bool) (domain.TraceDetail, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.TraceDetail{}, false, err
	}
	ps := s.project(projectID, false)
	if ps == nil {
		return domain.TraceDetail{}, false, nil
	}

	sh := &ps.shards[s.shardIndex(traceID)]
	sh.mu.Lock()
	rec := sh.traces[traceID]
	if rec == nil || (rec.rootSpanID == "" && !includeIncomplete) {
		sh.mu.Unlock()
		return domain.TraceDetail{}, false, nil
	}
	if cutoff != domain.NoCutoff && rec.relevantStart < cutoff {
		sh.mu.Unlock()
		return domain.TraceDetail{}, false, nil
	}
	spans := make([]domain.Span, 0, len(rec.spans))
	for _, span := range rec.spans {
		spans = append(spans, span)
	}
	incomplete := rec.rootSpanID == ""
	sh.mu.Unlock()

	sort.Slice(spans, func(i, j int) bool {
		if spans[i].StartTime != spans[j].StartTime {
			return spans[i].StartTime < spans[j].StartTime
		}
		return spans[i].SpanID < spans[j].SpanID
	})
	return domain.TraceDetail{TraceID: traceID, Spans: spans, Incomplete: incomplete}, true, nil
}

// Evict removes traces of one project whose current eviction anchor is strictly older than
// cutoff. Heap entries whose anchor no longer matches the trace are stale and ignored.
func (s *Store) Evict(ctx context.Context, projectID string, cutoff int64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	ps := s.project(projectID, false)
	if ps == nil {
		return 0, nil
	}

	removedTotal := 0
	for i := range ps.shards {
		if err := ctx.Err(); err != nil {
			return removedTotal, err
		}
		sh := &ps.shards[i]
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
