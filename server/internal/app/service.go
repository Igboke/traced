package app

import (
	"context"
	"fmt"
	"time"

	"traced/internal/domain"
	"traced/internal/ports"
)

// Service owns the rolling-window policy and coordinates use cases.
type Service struct {
	repo   ports.TraceRepository
	clock  ports.Clock
	window time.Duration
}

// NewService wires the application service through its ports.
func NewService(repo ports.TraceRepository, clock ports.Clock, window time.Duration) *Service {
	return &Service{repo: repo, clock: clock, window: window}
}

// Cutoff returns the oldest event time still inside the rolling window.
func (s *Service) Cutoff() int64 {
	return s.clock.Now().UnixNano() - int64(s.window)
}

// Ingest drops stale spans and stores fresh ones. Spans are expected to be validated.
func (s *Service) Ingest(ctx context.Context, spans []domain.Span) (domain.IngestResult, error) {
	cutoff := s.Cutoff()
	fresh := make([]domain.Span, 0, len(spans))
	for _, span := range spans {
		if span.StartTime >= cutoff {
			fresh = append(fresh, span)
		}
	}
	result := domain.IngestResult{Accepted: len(fresh), Dropped: len(spans) - len(fresh)}
	if len(fresh) == 0 {
		return result, nil
	}
	if err := s.repo.Upsert(ctx, fresh); err != nil {
		return domain.IngestResult{}, fmt.Errorf("store spans: %w", err)
	}
	return result, nil
}

// ListTraces returns in-window trace summaries matching the validated filter.
func (s *Service) ListTraces(ctx context.Context, filter domain.ListFilter) ([]domain.TraceSummary, int, error) {
	if err := domain.ValidateListFilter(filter); err != nil {
		return nil, 0, err
	}
	traces, total, err := s.repo.List(ctx, s.Cutoff(), filter)
	if err != nil {
		return nil, 0, fmt.Errorf("list traces: %w", err)
	}
	if traces == nil {
		traces = []domain.TraceSummary{}
	}
	return traces, total, nil
}

// GetTrace returns the full detail for one in-window, rooted trace.
func (s *Service) GetTrace(ctx context.Context, traceID string) (domain.TraceDetail, error) {
	normalized, err := domain.NormalizeTraceID(traceID)
	if err != nil {
		return domain.TraceDetail{}, err
	}
	detail, found, err := s.repo.Get(ctx, normalized, s.Cutoff())
	if err != nil {
		return domain.TraceDetail{}, fmt.Errorf("get trace: %w", err)
	}
	if !found {
		return domain.TraceDetail{}, domain.ErrTraceNotFound
	}
	return detail, nil
}

// EvictExpired removes traces whose anchor has fallen before the current cutoff.
func (s *Service) EvictExpired(ctx context.Context) (int, error) {
	removed, err := s.repo.Evict(ctx, s.Cutoff())
	if err != nil {
		return 0, fmt.Errorf("evict expired traces: %w", err)
	}
	return removed, nil
}
