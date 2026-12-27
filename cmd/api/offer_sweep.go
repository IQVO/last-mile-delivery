package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
)

// The offer sweep (ADR 0025): every offerSweepInterval it looks at most at
// usecases.ExpiryBatch routes with an expired offer, an offer to an inactive
// partner or an ended delivery window. Fixed on purpose, like the release heal:
// housekeeping, not configuration.
const offerSweepInterval = 30 * time.Second

// offerSweepLoop runs a pass at once and then every interval until ctx ends. A
// failed pass is logged and retried at the next tick: the pass is idempotent.
// *usecases.ExpireRouteOffers has the bounded-pass shape of releaseHealer.
func offerSweepLoop(ctx context.Context, logger *slog.Logger, sweep releaseHealer, interval time.Duration, batch int) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		switch n, err := sweep.Execute(ctx, batch); {
		case err != nil && ctx.Err() == nil:
			logger.Error("route offer sweep failed", "changed", n, "error", sanitizeErr(err))
		case n > 0:
			logger.Info("route offer sweep done", "changed", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// startOfferSweep starts the always-on sweep loop.
func startOfferSweep(d usecases.Deps, logger *slog.Logger) (*worker, func()) {
	ctx, stop := context.WithCancel(context.Background())
	w := &worker{name: "route-offer-sweep", done: make(chan struct{})}
	sweep := usecases.NewExpireRouteOffers(d)
	go func() {
		defer close(w.done)
		logger.Info("route offer sweep running", "interval", offerSweepInterval, "batch", usecases.ExpiryBatch)
		offerSweepLoop(ctx, logger, sweep, offerSweepInterval, usecases.ExpiryBatch)
	}()
	return w, stop
}
