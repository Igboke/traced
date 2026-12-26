package domain

const (
	StatusOK    = "ok"
	StatusError = "error"
)

// Span is a single unit of work inside a trace. Timestamps are Unix nanoseconds.
type Span struct {
	TraceID      string
	SpanID       string
	ParentSpanID string
	Service      string
	Operation    string
	StartTime    int64
	EndTime      int64
	Status       string
	Tags         map[string]string
}

// IsRoot reports whether the span has no parent.
func (s Span) IsRoot() bool {
	return s.ParentSpanID == ""
}

// TraceSummary is the condensed view returned by GET /traces.
type TraceSummary struct {
	TraceID       string
	RootService   string
	RootOperation string
	SpanCount     int
	DurationMs    int64
	StartTime     int64
	Status        string
	// Incomplete is true for traces with no root span yet. v1 hides these; the v2 API can
	// opt in via ListFilter.IncludeIncomplete.
	Incomplete bool
}

// TraceDetail is the full span list for one trace.
type TraceDetail struct {
	TraceID    string
	Spans      []Span
	Incomplete bool
}

// ListFilter holds validated query options for listing traces.
type ListFilter struct {
	Limit  int
	After  *int64
	Before *int64

	// v2 filters (optional; zero values mean no restriction).
	Service           string
	Status            string
	MinDurationMs     *int64
	IncludeIncomplete bool

	// Cursor pagination: results strictly after the item (CursorStart, CursorID) in the
	// (start_time DESC, trace_id ASC) ordering. Both fields must be set together.
	CursorStart *int64
	CursorID    string
}

// IngestResult reports how many spans were stored and how many were stale.
type IngestResult struct {
	Accepted int
	Dropped  int
}
