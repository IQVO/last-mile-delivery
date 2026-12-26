package usecases

import (
	"context"
	"errors"

	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// ReleaseBatch bounds how many PLANNED routes one deactivation releases and
// how many one heal pass looks at (ADR 0022): the rest waits for the next pass.
const ReleaseBatch = 100

// ReleaseOutcome tells what a deactivation did to the partner's routes:
// Released (PLANNED, now RELEASED), Skipped (PLANNED but another writer held
// the row; the heal pass takes it) and Untouched (OUT_FOR_DELIVERY: the van is
// on the road, so the route runs on). Each list is ascending and bounded by
// ReleaseBatch.
type ReleaseOutcome struct {
	Released  []route.ID
	Skipped   []route.ID
	Untouched []route.ID
}

// releaseRoute releases one PLANNED route in the current unit of work. Lock
// order (ADR 0022): the route row, then the route's wave row, both without
// waiting; a row another writer holds makes the route skipped (locked=false),
// never waited for, and the heal pass retries it. Holding the wave means no
// DispatchWave, CancelWave or wave completion of that wave is in flight, so
// the wave state read next is the one the release acts on. The release raises
// RouteReleased and, when the wave is already DISPATCHED (no route can be
// planned in it any more), re-inducts every package onto the next wave or
// defers it, as DispatchWave does with its unplanned packages. While the wave
// is INDUCTION_CLOSED the packages simply return to its planning pool. A route
// that is no longer PLANNED reports released=false, locked=true.
func (w writer) releaseRoute(ctx context.Context, id route.ID) (locked, released bool, err error) {
	r, locked, err := w.tryLockRoute(ctx, id, route.StatePlanned)
	if err != nil || !locked || r == nil {
		return locked, false, err
	}
	events, err := r.Release(route.ReleasePartnerDeactivated, w.now())
	if err != nil {
		return true, false, err
	}
	if err := w.Routes.Save(ctx, r); err != nil {
		return true, false, err
	}
	wv, err := w.Waves.Get(ctx, r.WaveID())
	if err != nil {
		return true, false, err
	}
	if wv.State() == wave.StateDispatched {
		more, err := w.reinductReleased(ctx, wv, r)
		if err != nil {
			return true, false, err
		}
		events = append(events, more...)
	}
	if err := w.publish(ctx, events); err != nil {
		return true, false, err
	}
	_, err = w.completeWaveIfDone(ctx, r.WaveID())
	return true, err == nil, err
}

// tryLockRoute takes the route row and then its wave row without waiting.
// It returns locked=false when either is held by another writer, and a nil
// route (locked=true) when the route is no longer in the wanted state.
func (w writer) tryLockRoute(ctx context.Context, id route.ID, want route.State) (*route.Route, bool, error) {
	locked, err := w.Routes.TryLock(ctx, id)
	if err != nil || !locked {
		return nil, locked, err
	}
	r, err := w.Routes.Get(ctx, id)
	if err != nil {
		return nil, true, err
	}
	if r.State() != want {
		return nil, true, nil
	}
	locked, err = w.Waves.TryLock(ctx, r.WaveID())
	if err != nil || !locked {
		return nil, locked, err
	}
	return r, true, nil
}

func (w writer) reinductReleased(ctx context.Context, wv *wave.DeliveryWave, r *route.Route) ([]shared.Event, error) {
	// Next waves in one ordered lock, before the first placement (ADR 0022).
	if err := w.Waves.LockOpen(ctx, r.StationNodeID(), w.now()); err != nil {
		return nil, err
	}
	var events []shared.Event
	for _, tn := range r.Packages() {
		in, ok := wv.Induction(tn)
		if !ok {
			return nil, shared.Corrupt("package %s of route %s is not inducted in wave %s", tn, r.ID(), wv.ID())
		}
		more, err := w.reinduct(ctx, r.StationNodeID(), tn, in.StopKey)
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
	}
	return events, nil
}

// releaseOfPartner releases the partner's PLANNED routes (at most
// ReleaseBatch) and lists its OUT_FOR_DELIVERY ones, in the current unit of
// work.
func (w writer) releaseOfPartner(ctx context.Context, dsp partner.ID) (ReleaseOutcome, error) {
	var out ReleaseOutcome
	planned, err := w.Routes.ListOfPartner(ctx, dsp, route.StatePlanned, ReleaseBatch)
	if err != nil {
		return out, err
	}
	for _, id := range planned {
		locked, released, err := w.releaseRoute(ctx, id)
		switch {
		case err != nil:
			return ReleaseOutcome{}, err
		case !locked:
			out.Skipped = append(out.Skipped, id)
		case released:
			out.Released = append(out.Released, id)
		}
	}
	out.Untouched, err = w.Routes.ListOfPartner(ctx, dsp, route.StateOutForDelivery, ReleaseBatch)
	return out, err
}

// Deactivate moves the partner ACTIVE to INACTIVE and, in the same unit of
// work, releases its PLANNED routes (ADR 0022). Routes OUT_FOR_DELIVERY are
// untouched and listed; a PLANNED route another writer holds is skipped and
// listed, for the heal pass.
func (uc *DeactivatePartner) Deactivate(ctx context.Context, id partner.ID) (views.Partner, ReleaseOutcome, error) {
	var out ReleaseOutcome
	v, err := transact(ctx, uc.UoW, func(ctx context.Context) (views.Partner, error) {
		p, err := uc.Partners.Get(ctx, id)
		if err != nil {
			return views.Partner{}, err
		}
		if err := p.Deactivate(); err != nil {
			return views.Partner{}, err
		}
		if err := uc.Partners.Save(ctx, p); err != nil {
			return views.Partner{}, err
		}
		if out, err = uc.releaseOfPartner(ctx, id); err != nil {
			return views.Partner{}, err
		}
		return views.PartnerFrom(p), nil
	})
	if err != nil {
		return views.Partner{}, ReleaseOutcome{}, err
	}
	return v, out, nil
}

// ReleaseRoutesOfInactivePartners is the heal pass of ADR 0022: it releases
// the PLANNED routes of INACTIVE partners a deactivation skipped (row held by
// another writer) or left beyond ReleaseBatch. Each route is its own unit of
// work; a held row is skipped again. The pass walks the routes by id from a
// cursor it keeps, so a route that keeps failing can not starve the ones after
// it; a short page wraps the cursor to the start.
type ReleaseRoutesOfInactivePartners struct {
	writer
	after route.ID
}

// NewReleaseRoutesOfInactivePartners builds the heal pass.
func NewReleaseRoutesOfInactivePartners(d Deps) *ReleaseRoutesOfInactivePartners {
	return &ReleaseRoutesOfInactivePartners{writer: writer{d}}
}

// Execute runs one bounded pass over at most limit routes and returns how
// many it released; the errors of single routes are joined.
func (uc *ReleaseRoutesOfInactivePartners) Execute(ctx context.Context, limit int) (int, error) {
	ids, err := uc.Routes.ListPlannedOfInactivePartners(ctx, uc.after, limit)
	if err != nil {
		return 0, err
	}
	uc.after = ""
	if len(ids) == limit && limit > 0 {
		uc.after = ids[len(ids)-1]
	}
	released := 0
	var errs []error
	for _, id := range ids {
		ok, err := transact(ctx, uc.UoW, func(ctx context.Context) (bool, error) {
			_, released, err := uc.releaseRoute(ctx, id)
			return released, err
		})
		if err != nil {
			errs = append(errs, err)
		}
		if ok {
			released++
		}
	}
	return released, errors.Join(errs...)
}
