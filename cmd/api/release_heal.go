package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
)

// The release heal pass (ADR 0022): every releaseHealInterval it releases at
// most usecases.ReleaseBatch PLANNED routes of INACTIVE partners that a
// deactivation skipped (row held by another writer) or left beyond its batch.
// Fixed on purpose, like the idempotency retention: housekeeping, not
// configuration.
const releaseHealInterval = time.Minute

// releaseHealer is one bounded pass; *usecases.ReleaseRoutesOfInactivePartners
// is the production one.
type releaseHealer interface {
	Execute(ctx context.Context, limit int) (int, error)
}

// releaseHealLoop runs a pass at once and then every interval until ctx ends.
// A failed pass is logged and retried at the next tick: the pass is idempotent.
func releaseHealLoop(ctx context.Context, logger *slog.Logger, heal releaseHealer, interval time.Duration, batch int) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		switch n, err := heal.Execute(ctx, batch); {
		case err != nil && ctx.Err() == nil:
			logger.Error("route release heal failed", "released", n, "error", sanitizeErr(err))
		case n > 0:
			logger.Info("route release heal done", "released", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// startReleaseHeal starts the always-on heal loop.
func startReleaseHeal(d usecases.Deps, logger *slog.Logger) (*worker, func()) {
	ctx, stop := context.WithCancel(context.Background())
	w := &worker{name: "route-release-heal", done: make(chan struct{})}
	heal := usecases.NewReleaseRoutesOfInactivePartners(d)
	go func() {
		defer close(w.done)
		logger.Info("route release heal running", "interval", releaseHealInterval, "batch", usecases.ReleaseBatch)
		releaseHealLoop(ctx, logger, heal, releaseHealInterval, usecases.ReleaseBatch)
	}()
	return w, stop
}
