package app

import (
	"context"
	"fmt"
	"time"

	"traced/internal/domain"
	"traced/internal/ports"
)

// Service owns retention filtering and coordinates trace use cases. Retention is a project
// policy: projects with RetentionSeconds == nil keep traces forever.
type Service struct {
	repo  ports.TraceRepository
	clock ports.Clock
}

// NewService wires the application service through its ports.
func NewService(repo ports.TraceRepository, clock ports.Clock) *Service {
	return &Service{repo: repo, clock: clock}
}

// Cutoff returns the oldest event time still retained for project.
func (s *Service) Cutoff(project domain.Project) int64 {
	return domain.Cutoff(s.clock.Now().UnixNano(), project.RetentionSeconds)
}

// Ingest drops stale spans and stores fresh ones. Spans are expected to be validated.
func (s *Service) Ingest(ctx context.Context, project domain.Project, spans []domain.Span) (domain.IngestResult, error) {
	cutoff := s.Cutoff(project)
	fresh := make([]domain.Span, 0, len(spans))
	for _, span := range spans {
		if cutoff == domain.NoCutoff || span.StartTime >= cutoff {
			fresh = append(fresh, span)
		}
	}
	result := domain.IngestResult{Accepted: len(fresh), Dropped: len(spans) - len(fresh)}
	if len(fresh) == 0 {
		return result, nil
	}
	if err := s.repo.Upsert(ctx, project.ID, fresh); err != nil {
		return domain.IngestResult{}, fmt.Errorf("store spans: %w", err)
	}
	return result, nil
}

// ListTraces returns retained trace summaries matching the validated filter.
func (s *Service) ListTraces(ctx context.Context, project domain.Project, filter domain.ListFilter) ([]domain.TraceSummary, int, error) {
	if err := domain.ValidateListFilter(filter); err != nil {
		return nil, 0, err
	}
	traces, total, err := s.repo.List(ctx, project.ID, s.Cutoff(project), filter)
	if err != nil {
		return nil, 0, fmt.Errorf("list traces: %w", err)
	}
	if traces == nil {
		traces = []domain.TraceSummary{}
	}
	return traces, total, nil
}

// GetTrace returns the span detail for one retained trace. includeIncomplete allows
// rootless traces to be returned (v2 API); v1 callers pass false.
func (s *Service) GetTrace(ctx context.Context, project domain.Project, traceID string, includeIncomplete bool) (domain.TraceDetail, error) {
	normalized, err := domain.NormalizeTraceID(traceID)
	if err != nil {
		return domain.TraceDetail{}, err
	}
	detail, found, err := s.repo.Get(ctx, project.ID, normalized, s.Cutoff(project), includeIncomplete)
	if err != nil {
		return domain.TraceDetail{}, fmt.Errorf("get trace: %w", err)
	}
	if !found {
		return domain.TraceDetail{}, domain.ErrTraceNotFound
	}
	return detail, nil
}

// EvictExpired removes traces of one project whose anchor has fallen before its cutoff.
func (s *Service) EvictExpired(ctx context.Context, project domain.Project) (int, error) {
	removed, err := s.repo.Evict(ctx, project.ID, s.Cutoff(project))
	if err != nil {
		return 0, fmt.Errorf("evict expired traces: %w", err)
	}
	return removed, nil
}

// Now returns the current time from the injected clock (used by workers).
func (s *Service) Now() time.Time {
	return s.clock.Now()
}
