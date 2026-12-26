package memory

import (
	"sync"

	"traced/internal/domain"
)

// traceRecord is the in-memory state for one trace. All access happens under the owning
// shard's mutex.
type traceRecord struct {
	spans        map[string]domain.Span
	rootSpanID   string
	errorCount   int
	maxSpanStart int64

	// relevantStart is the eviction anchor: root start when rooted, otherwise maxSpanStart.
	relevantStart int64
	hasRelevant   bool
}

type shard struct {
	mu      sync.Mutex
	traces  map[string]*traceRecord
	expires expiryHeap
}

// applySpanLocked inserts or replaces one span and keeps derived metadata and the expiry
// heap consistent. Caller must hold shard.mu.
func applySpanLocked(sh *shard, span domain.Span) {
	rec := sh.traces[span.TraceID]
	if rec == nil {
		rec = &traceRecord{spans: make(map[string]domain.Span)}
		sh.traces[span.TraceID] = rec
	}

	prevAnchor, hadAnchor := rec.relevantStart, rec.hasRelevant
	rec.spans[span.SpanID] = span
	recomputeDerived(rec)

	if !hadAnchor || rec.relevantStart != prevAnchor {
		pushExpiry(sh, rec.relevantStart, span.TraceID)
	}
}

// recomputeDerived rebuilds root selection, error count, max start, and eviction anchor from
// the trace's spans. Traces normally hold 2-5 spans, so a single pass keeps the logic simple
// and makes replacements trivially correct.
func recomputeDerived(rec *traceRecord) {
	errorCount := 0
	maxStart := int64(0)
	first := true

	rootID := ""
	var rootStart int64
	foundRoot := false

	for id, span := range rec.spans {
		if first || span.StartTime > maxStart {
			maxStart = span.StartTime
		}
		first = false

		if span.Status == domain.StatusError {
			errorCount++
		}
		if span.IsRoot() {
			if !foundRoot || span.StartTime < rootStart || (span.StartTime == rootStart && id < rootID) {
				rootID = id
				rootStart = span.StartTime
				foundRoot = true
			}
		}
	}

	rec.rootSpanID = rootID
	rec.errorCount = errorCount
	rec.maxSpanStart = maxStart
	if foundRoot {
		rec.relevantStart = rootStart
	} else {
		rec.relevantStart = maxStart
	}
	rec.hasRelevant = true
}

func summaryFor(rec *traceRecord, traceID string) domain.TraceSummary {
	status := domain.StatusOK
	if rec.errorCount > 0 {
		status = domain.StatusError
	}
	if rec.rootSpanID == "" {
		return domain.TraceSummary{
			TraceID:    traceID,
			SpanCount:  len(rec.spans),
			DurationMs: 0,
			StartTime:  rec.relevantStart,
			Status:     status,
			Incomplete: true,
		}
	}
	root := rec.spans[rec.rootSpanID]
	return domain.TraceSummary{
		TraceID:       root.TraceID,
		RootService:   root.Service,
		RootOperation: root.Operation,
		SpanCount:     len(rec.spans),
		DurationMs:    (root.EndTime - root.StartTime) / 1_000_000,
		StartTime:     root.StartTime,
		Status:        status,
	}
}
