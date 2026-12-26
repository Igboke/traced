package app

import (
	"context"
	"log/slog"
	"time"

	"traced/internal/ports"
)

// RetentionWorker periodically deletes expired traces across all projects. With Postgres the
// sweeper uses a database advisory lock so any number of API replicas can run the worker
// safely. Cleanup is advisory: query paths also enforce retention cutoff.
type RetentionWorker struct {
	sweeper  ports.RetentionSweeper
	clock    ports.Clock
	interval time.Duration
	logger   *slog.Logger
}

// NewRetentionWorker creates a worker. A non-positive interval falls back to ten seconds.
func NewRetentionWorker(sweeper ports.RetentionSweeper, clock ports.Clock, interval time.Duration, logger *slog.Logger) *RetentionWorker {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &RetentionWorker{sweeper: sweeper, clock: clock, interval: interval, logger: logger}
}

// Run sweeps on every tick until ctx is cancelled.
func (w *RetentionWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			removed, err := w.sweeper.DeleteExpired(ctx, w.clock.Now().UnixNano())
			if err != nil {
				if ctx.Err() == nil {
					w.logger.Error("retention sweep failed", "err", err)
				}
				continue
			}
			if removed > 0 {
				w.logger.Info("retention sweep removed traces", "removed", removed)
			}
		}
	}
}
