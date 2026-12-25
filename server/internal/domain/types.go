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
}

// TraceDetail is the full span list for one trace.
type TraceDetail struct {
	TraceID string
	Spans   []Span
}

// ListFilter holds validated query options for listing traces.
type ListFilter struct {
	Limit  int
	After  *int64
	Before *int64
}

// IngestResult reports how many spans were stored and how many were stale.
type IngestResult struct {
	Accepted int
	Dropped  int
}
