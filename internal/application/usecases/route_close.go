package usecases

import (
	"context"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// CloseRouteCommand is the input of CloseRoute.
type CloseRouteCommand struct {
	RouteID  route.ID
	ClosedAt time.Time
	Reason   string
}

// CloseRoute closes an OUT_FOR_DELIVERY route whose driver will not attempt
// the rest of its packages (ADR 0021).
type CloseRoute struct{ writer }

// NewCloseRoute builds the use case.
func NewCloseRoute(d Deps) *CloseRoute { return &CloseRoute{writer{d}} }

// Execute closes the route (one PackageNotAttempted per package without an
// attempt), re-inducts each of those packages onto the next eligible wave or
// defers it, exactly like a cancelled wave's package: no failed attempt is
// counted and no delivery point is struck. Then the wave completes when its
// last route is COMPLETED or CLOSED. All of it is one unit of work.
func (uc *CloseRoute) Execute(ctx context.Context, cmd CloseRouteCommand) (views.Route, error) {
	return transact(ctx, uc.UoW, func(ctx context.Context) (views.Route, error) {
		// Lock order (ADR 0022): the route's own wave, then the route (read
		// again after the lock), then the histories and the next waves.
		r, wv, err := uc.lockedRoute(ctx, cmd.RouteID)
		if err != nil {
			return views.Route{}, err
		}
		events, err := r.Close(cmd.Reason, cmd.ClosedAt, uc.now())
		if err != nil {
			return views.Route{}, err
		}
		if err := uc.Routes.Save(ctx, r); err != nil {
			return views.Route{}, err
		}
		// Next waves in one ordered lock, before the first placement.
		if err := uc.Waves.LockOpen(ctx, r.StationNodeID(), uc.now()); err != nil {
			return views.Route{}, err
		}
		for _, tn := range r.NotAttempted() {
			in, ok := wv.Induction(tn)
			if !ok {
				return views.Route{}, shared.Corrupt("package %s of route %s is not inducted in wave %s", tn, r.ID(), wv.ID())
			}
			more, err := uc.reinduct(ctx, r.StationNodeID(), tn, in.StopKey)
			if err != nil {
				return views.Route{}, err
			}
			events = append(events, more...)
		}
		if err := uc.publish(ctx, events); err != nil {
			return views.Route{}, err
		}
		if _, err := uc.completeWaveIfDone(ctx, r.WaveID()); err != nil {
			return views.Route{}, err
		}
		return views.RouteFrom(r), nil
	})
}
