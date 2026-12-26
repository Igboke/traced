package domain

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	DefaultLimit    = 20
	MaxLimit        = 1000
	MaxBatchSize    = 500
	MaxStringLength = 256
	MaxTags         = 50
	MaxTagValueLen  = 1024
)

var (
	uuidPattern       = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	otelTraceIDRegexp = regexp.MustCompile(`^[0-9a-f]{32}$`)
	otelSpanIDRegexp  = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

func isValidTraceID(id string) bool {
	return uuidPattern.MatchString(id) || otelTraceIDRegexp.MatchString(id)
}

func isValidSpanID(id string) bool {
	return uuidPattern.MatchString(id) || otelSpanIDRegexp.MatchString(id)
}

// NormalizeTraceID lowercases and validates a trace id. Both the v1 UUID format and the
// OpenTelemetry 32-character lowercase hex format are accepted.
func NormalizeTraceID(id string) (string, error) {
	id = strings.ToLower(id)
	if !isValidTraceID(id) {
		return "", ErrInvalidTraceID
	}
	return id, nil
}

// NormalizeAndValidateBatch validates the whole batch and returns normalized spans.
// Any error rejects the entire batch; stale-window filtering happens later in the app layer.
func NormalizeAndValidateBatch(spans []Span) ([]Span, error) {
	if len(spans) == 0 {
		return nil, NewValidationError("spans: at least one span is required")
	}
	if len(spans) > MaxBatchSize {
		return nil, NewValidationError(fmt.Sprintf("spans: at most %d spans are allowed", MaxBatchSize))
	}

	out := make([]Span, len(spans))
	for i, span := range spans {
		normalized, err := NormalizeAndValidateSpan(span)
		if err != nil {
			return nil, NewValidationError(fmt.Sprintf("spans[%d]: %s", i, err.Error()))
		}
		out[i] = normalized
	}
	return out, nil
}

// NormalizeAndValidateSpan lowercases ids and enforces the Span schema invariants.
func NormalizeAndValidateSpan(span Span) (Span, error) {
	span.TraceID = strings.ToLower(span.TraceID)
	span.SpanID = strings.ToLower(span.SpanID)
	span.ParentSpanID = strings.ToLower(span.ParentSpanID)

	if !isValidTraceID(span.TraceID) {
		return Span{}, fmt.Errorf("trace_id must be a valid UUID or 32-character hex string")
	}
	if !isValidSpanID(span.SpanID) {
		return Span{}, fmt.Errorf("span_id must be a valid UUID or 16-character hex string")
	}
	if span.ParentSpanID != "" && !isValidSpanID(span.ParentSpanID) {
		return Span{}, fmt.Errorf("parent_span_id must be a valid UUID or 16-character hex string")
	}
	if utf8.RuneCountInString(span.Service) > MaxStringLength {
		return Span{}, fmt.Errorf("service must be at most %d characters", MaxStringLength)
	}
	if utf8.RuneCountInString(span.Operation) > MaxStringLength {
		return Span{}, fmt.Errorf("operation must be at most %d characters", MaxStringLength)
	}
	if span.EndTime < span.StartTime {
		return Span{}, fmt.Errorf("end_time must be greater than or equal to start_time")
	}
	if span.Status != StatusOK && span.Status != StatusError {
		return Span{}, fmt.Errorf("status must be %q or %q", StatusOK, StatusError)
	}
	if len(span.Tags) > MaxTags {
		return Span{}, fmt.Errorf("tags must have at most %d entries", MaxTags)
	}
	for key, value := range span.Tags {
		if utf8.RuneCountInString(value) > MaxTagValueLen {
			return Span{}, fmt.Errorf("tags[%q] must be at most %d characters", key, MaxTagValueLen)
		}
	}

	if len(span.Tags) == 0 {
		span.Tags = nil
	} else {
		// The caller's map may be reused; the store treats stored tags as immutable.
		tags := make(map[string]string, len(span.Tags))
		for key, value := range span.Tags {
			tags[key] = value
		}
		span.Tags = tags
	}
	return span, nil
}

// ValidateListFilter enforces the query parameter contract.
func ValidateListFilter(filter ListFilter) error {
	if filter.Limit < 1 || filter.Limit > MaxLimit {
		return NewValidationError(fmt.Sprintf("limit must be between 1 and %d", MaxLimit))
	}
	if filter.After != nil && *filter.After < 0 {
		return NewValidationError("after must be greater than or equal to 0")
	}
	if filter.Before != nil && *filter.Before < 0 {
		return NewValidationError("before must be greater than or equal to 0")
	}
	if filter.After != nil && filter.Before != nil && *filter.After >= *filter.Before {
		return NewValidationError("after must be less than before")
	}
	if utf8.RuneCountInString(filter.Service) > MaxStringLength {
		return NewValidationError(fmt.Sprintf("service must be at most %d characters", MaxStringLength))
	}
	if filter.Status != "" && filter.Status != StatusOK && filter.Status != StatusError {
		return NewValidationError(fmt.Sprintf("status must be %q or %q", StatusOK, StatusError))
	}
	if filter.MinDurationMs != nil && *filter.MinDurationMs < 0 {
		return NewValidationError("min_duration_ms must be greater than or equal to 0")
	}
	if (filter.CursorStart == nil) != (filter.CursorID == "") {
		return NewValidationError("cursor is malformed")
	}
	if filter.CursorStart != nil {
		if _, err := NormalizeTraceID(filter.CursorID); err != nil {
			return NewValidationError("cursor is malformed")
		}
	}
	return nil
}
