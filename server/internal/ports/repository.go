package ports

import (
	"context"

	"traced/internal/domain"
)

// TraceRepository is the storage port used by the application layer.
//
// Contract:
//   - Upsert stores validated, in-window spans. Re-inserting the same
//     (trace_id, span_id) replaces the previous span. Implementations must be safe for
//     concurrent callers.
//   - List returns summaries for rooted traces whose root start_time >= cutoff and that
//     satisfy filter, ordered by start_time descending (ties by trace_id ascending), limited
//     to filter.Limit. total is the number of matches before the limit.
//   - Get returns a rooted trace whose root start_time >= cutoff with spans ordered by
//     start_time ascending (ties by span_id ascending). found is false when missing,
//     rootless, or outside the window.
//   - Evict removes data whose eviction anchor is older than cutoff and returns the number
//     of traces removed. Eviction is a memory-reclamation operation; it must never change
//     query correctness because callers also pass cutoff to List and Get.
type TraceRepository interface {
	Upsert(ctx context.Context, spans []domain.Span) error
	List(ctx context.Context, cutoff int64, filter domain.ListFilter) (traces []domain.TraceSummary, total int, err error)
	Get(ctx context.Context, traceID string, cutoff int64) (detail domain.TraceDetail, found bool, err error)
	Evict(ctx context.Context, cutoff int64) (removed int, err error)
}
