package app

import (
	"context"
	"log/slog"
	"time"

	"traced/internal/domain"
)

// Evictor runs periodic background eviction for one project. It is used by the in-memory
// store (single default project) and by tests; Postgres deployments use RetentionWorker,
// which sweeps every project according to its own retention policy.
type Evictor struct {
	service  *Service
	project  domain.Project
	interval time.Duration
	logger   *slog.Logger
}

// NewEvictor creates a background evictor. A non-positive interval falls back to one second.
func NewEvictor(service *Service, project domain.Project, interval time.Duration, logger *slog.Logger) *Evictor {
	if interval <= 0 {
		interval = time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Evictor{service: service, project: project, interval: interval, logger: logger}
}

// Run evicts on every tick until ctx is cancelled. It is intended to run in one goroutine.
func (e *Evictor) Run(ctx context.Context) {
	ticker := time.NewTicker(e.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			removed, err := e.service.EvictExpired(ctx, e.project)
			if err != nil {
				if ctx.Err() == nil {
					e.logger.Error("background eviction failed", "err", err)
				}
				continue
			}
			if removed > 0 {
				e.logger.Debug("evicted expired traces", "removed", removed)
			}
		}
	}
}
