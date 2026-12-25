package httpapi

import (
	"fmt"

	"traced/internal/domain"
)

// ingestRequestDTO is the wire shape for POST /spans. Pointer fields distinguish a missing
// required value from a legitimate zero value.
type ingestRequestDTO struct {
	Spans *[]spanDTO `json:"spans"`
}

type spanDTO struct {
	TraceID      *string           `json:"trace_id"`
	SpanID       *string           `json:"span_id"`
	ParentSpanID *string           `json:"parent_span_id"`
	Service      *string           `json:"service"`
	Operation    *string           `json:"operation"`
	StartTime    *int64            `json:"start_time"`
	EndTime      *int64            `json:"end_time"`
	Status       *string           `json:"status"`
	Tags         map[string]string `json:"tags"`
}

type spanResponse struct {
	TraceID      string            `json:"trace_id"`
	SpanID       string            `json:"span_id"`
	ParentSpanID string            `json:"parent_span_id,omitempty"`
	Service      string            `json:"service"`
	Operation    string            `json:"operation"`
	StartTime    int64             `json:"start_time"`
	EndTime      int64             `json:"end_time"`
	Status       string            `json:"status"`
	Tags         map[string]string `json:"tags,omitempty"`
}

type traceSummaryResponse struct {
	TraceID       string `json:"trace_id"`
	RootService   string `json:"root_service"`
	RootOperation string `json:"root_operation"`
	SpanCount     int    `json:"span_count"`
	DurationMs    int64  `json:"duration_ms"`
	StartTime     int64  `json:"start_time"`
	Status        string `json:"status"`
}

type traceListResponse struct {
	Traces []traceSummaryResponse `json:"traces"`
	Total  int                    `json:"total"`
}

type traceDetailResponse struct {
	TraceID string         `json:"trace_id"`
	Spans   []spanResponse `json:"spans"`
}

type statusResponse struct {
	Status string `json:"status"`
}

type errorResponse struct {
	Error string `json:"error"`
}

func (r ingestRequestDTO) toDomain() ([]domain.Span, error) {
	if r.Spans == nil {
		return nil, domain.NewValidationError("spans: required field is missing")
	}
	items := *r.Spans
	if len(items) == 0 {
		return nil, domain.NewValidationError("spans: at least one span is required")
	}
	if len(items) > domain.MaxBatchSize {
		return nil, domain.NewValidationError(fmt.Sprintf("spans: at most %d spans are allowed", domain.MaxBatchSize))
	}

	raw := make([]domain.Span, len(items))
	for i, item := range items {
		missing := func(field string) error {
			return domain.NewValidationError(fmt.Sprintf("spans[%d].%s: required field is missing", i, field))
		}
		if item.TraceID == nil {
			return nil, missing("trace_id")
		}
		if item.SpanID == nil {
			return nil, missing("span_id")
		}
		if item.Service == nil {
			return nil, missing("service")
		}
		if item.Operation == nil {
			return nil, missing("operation")
		}
		if item.StartTime == nil {
			return nil, missing("start_time")
		}
		if item.EndTime == nil {
			return nil, missing("end_time")
		}
		if item.Status == nil {
			return nil, missing("status")
		}

		parent := ""
		if item.ParentSpanID != nil {
			parent = *item.ParentSpanID
		}
		raw[i] = domain.Span{
			TraceID:      *item.TraceID,
			SpanID:       *item.SpanID,
			ParentSpanID: parent,
			Service:      *item.Service,
			Operation:    *item.Operation,
			StartTime:    *item.StartTime,
			EndTime:      *item.EndTime,
			Status:       *item.Status,
			Tags:         item.Tags,
		}
	}

	spans, err := domain.NormalizeAndValidateBatch(raw)
	if err != nil {
		return nil, err
	}
	return spans, nil
}

func toSpanResponse(span domain.Span) spanResponse {
	return spanResponse{
		TraceID:      span.TraceID,
		SpanID:       span.SpanID,
		ParentSpanID: span.ParentSpanID,
		Service:      span.Service,
		Operation:    span.Operation,
		StartTime:    span.StartTime,
		EndTime:      span.EndTime,
		Status:       span.Status,
		Tags:         span.Tags,
	}
}

func toTraceListResponse(traces []domain.TraceSummary, total int) traceListResponse {
	resp := traceListResponse{
		Traces: make([]traceSummaryResponse, len(traces)),
		Total:  total,
	}
	for i, trace := range traces {
		resp.Traces[i] = traceSummaryResponse{
			TraceID:       trace.TraceID,
			RootService:   trace.RootService,
			RootOperation: trace.RootOperation,
			SpanCount:     trace.SpanCount,
			DurationMs:    trace.DurationMs,
			StartTime:     trace.StartTime,
			Status:        trace.Status,
		}
	}
	return resp
}

func toTraceDetailResponse(detail domain.TraceDetail) traceDetailResponse {
	resp := traceDetailResponse{
		TraceID: detail.TraceID,
		Spans:   make([]spanResponse, len(detail.Spans)),
	}
	for i, span := range detail.Spans {
		resp.Spans[i] = toSpanResponse(span)
	}
	return resp
}
