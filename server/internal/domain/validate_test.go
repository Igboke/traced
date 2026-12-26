package domain

import (
	"strings"
	"testing"
)

const (
	validTraceID = "550e8400-e29b-41d4-a716-446655440000"
	validSpanID  = "6ba7b810-9dad-11d1-80b4-00c04fd430c8"
	validParent  = "6ba7b811-9dad-11d1-80b4-00c04fd430c8"
)

func validSpan() Span {
	return Span{
		TraceID:   validTraceID,
		SpanID:    validSpanID,
		Service:   "checkout",
		Operation: "place_order",
		StartTime: 100,
		EndTime:   200,
		Status:    StatusOK,
	}
}

func TestNormalizeAndValidateSpan(t *testing.T) {
	t.Run("uppercase ids and tags are normalized", func(t *testing.T) {
		input := validSpan()
		input.TraceID = strings.ToUpper(validTraceID)
		input.SpanID = strings.ToUpper(validSpanID)
		input.ParentSpanID = strings.ToUpper(validParent)
		input.Tags = map[string]string{"order_id": "ord_123"}

		got, err := NormalizeAndValidateSpan(input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.TraceID != validTraceID || got.SpanID != validSpanID || got.ParentSpanID != validParent {
			t.Fatalf("ids not lowercased: %+v", got)
		}
		// Tags must be cloned: mutating the input map after validation must not change output.
		input.Tags["order_id"] = "mutated"
		if got.Tags["order_id"] != "ord_123" {
			t.Fatalf("tags were not cloned: %+v", got.Tags)
		}
	})

	t.Run("empty tags become nil", func(t *testing.T) {
		input := validSpan()
		input.Tags = map[string]string{}
		got, err := NormalizeAndValidateSpan(input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Tags != nil {
			t.Fatalf("wanted nil tags, got %#v", got.Tags)
		}
	})

	t.Run("nil UUID is accepted as a shape", func(t *testing.T) {
		input := validSpan()
		input.SpanID = "00000000-0000-0000-0000-000000000000"
		if _, err := NormalizeAndValidateSpan(input); err != nil {
			t.Fatalf("nil UUID should be accepted: %v", err)
		}
	})

	t.Run("length limits count characters, not bytes", func(t *testing.T) {
		input := validSpan()
		input.Service = strings.Repeat("é", MaxStringLength)
		input.Operation = strings.Repeat("é", MaxStringLength)
		input.Tags = map[string]string{"k": strings.Repeat("é", MaxTagValueLen)}
		if _, err := NormalizeAndValidateSpan(input); err != nil {
			t.Fatalf("multi-byte characters at the limit should pass: %v", err)
		}
	})

	tests := []struct {
		name   string
		mutate func(*Span)
	}{
		{"invalid trace id", func(s *Span) { s.TraceID = "not-a-uuid" }},
		{"empty trace id", func(s *Span) { s.TraceID = "" }},
		{"invalid span id", func(s *Span) { s.SpanID = "1234" }},
		{"invalid parent id", func(s *Span) { s.ParentSpanID = "nope" }},
		{"service too long", func(s *Span) { s.Service = strings.Repeat("a", MaxStringLength+1) }},
		{"operation too long", func(s *Span) { s.Operation = strings.Repeat("a", MaxStringLength+1) }},
		{"end before start", func(s *Span) { s.EndTime = s.StartTime - 1 }},
		{"invalid status", func(s *Span) { s.Status = "ERROR" }},
		{"empty status", func(s *Span) { s.Status = "" }},
		{"too many tags", func(s *Span) {
			s.Tags = make(map[string]string, MaxTags+1)
			for i := 0; i < MaxTags+1; i++ {
				s.Tags[strings.Repeat("k", i+1)] = "v"
			}
		}},
		{"tag value too long", func(s *Span) {
			s.Tags = map[string]string{"k": strings.Repeat("a", MaxTagValueLen+1)}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := validSpan()
			tt.mutate(&input)
			if _, err := NormalizeAndValidateSpan(input); err == nil {
				t.Fatalf("expected validation error")
			}
		})
	}
}

func TestNormalizeTraceID(t *testing.T) {
	got, err := NormalizeTraceID(strings.ToUpper(validTraceID))
	if err != nil || got != validTraceID {
		t.Fatalf("got %q, %v; want %q, nil", got, err, validTraceID)
	}
	for _, bad := range []string{"", "abc", "550e8400e29b41d4a71644665544000", "550e8400-e29b-41d4-a716-44665544000z"} {
		if _, err := NormalizeTraceID(bad); err != ErrInvalidTraceID {
			t.Errorf("NormalizeTraceID(%q) error = %v; want ErrInvalidTraceID", bad, err)
		}
	}
	otel := "4BF92F3577B34DA6A3CE929D0E0E4736"
	got, err = NormalizeTraceID(otel)
	if err != nil || got != strings.ToLower(otel) {
		t.Fatalf("OTel trace id: got %q, %v", got, err)
	}
}

func TestNormalizeOTelIDs(t *testing.T) {
	input := validSpan()
	input.TraceID = "4BF92F3577B34DA6A3CE929D0E0E4736"
	input.SpanID = "00F067AA0BA902B7"
	input.ParentSpanID = "A1B2C3D4E5F60718"
	got, err := NormalizeAndValidateSpan(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || got.SpanID != "00f067aa0ba902b7" || got.ParentSpanID != "a1b2c3d4e5f60718" {
		t.Fatalf("OTel ids not normalized: %+v", got)
	}
}

func TestNormalizeAndValidateBatch(t *testing.T) {
	if _, err := NormalizeAndValidateBatch(nil); err == nil {
		t.Fatal("empty batch should fail")
	}
	if _, err := NormalizeAndValidateBatch([]Span{validSpan(), validSpan()}); err != nil {
		t.Fatalf("valid batch: %v", err)
	}

	tooMany := make([]Span, MaxBatchSize+1)
	for i := range tooMany {
		tooMany[i] = validSpan()
	}
	if _, err := NormalizeAndValidateBatch(tooMany); err == nil {
		t.Fatal("oversized batch should fail")
	}

	bad := []Span{validSpan(), validSpan()}
	bad[1].Status = "bad"
	_, err := NormalizeAndValidateBatch(bad)
	if err == nil || !strings.Contains(err.Error(), "spans[1]") {
		t.Fatalf("error should identify the failing index, got %v", err)
	}
}

func TestValidateListFilter(t *testing.T) {
	zero := int64(0)
	one := int64(1)
	negative := int64(-1)

	valid := []ListFilter{
		{Limit: 20},
		{Limit: 1},
		{Limit: 1000},
		{Limit: 20, After: &zero},
		{Limit: 20, After: &zero, Before: &one},
	}
	for _, f := range valid {
		if err := ValidateListFilter(f); err != nil {
			t.Errorf("ValidateListFilter(%+v) = %v; want nil", f, err)
		}
	}

	invalid := []ListFilter{
		{Limit: 0},
		{Limit: -1},
		{Limit: 1001},
		{Limit: 20, After: &negative},
		{Limit: 20, Before: &negative},
		{Limit: 20, After: &one, Before: &one},
		{Limit: 20, After: &zero, Before: &negative},
	}
	for _, f := range invalid {
		if err := ValidateListFilter(f); err == nil {
			t.Errorf("ValidateListFilter(%+v) = nil; want error", f)
		}
	}
}
