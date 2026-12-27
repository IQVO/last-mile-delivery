package usecases

import (
	"context"
	"errors"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// ExpiryBatch bounds how many routes one sweep looks at (ADR 0025): the rest
// waits for the next one.
const ExpiryBatch = 100

// saveOffered saves a route the offer cascade changed and publishes its events.
// A route that became UNCOVERED holds no package any more: in a DISPATCHED wave
// its packages are re-inducted or deferred, as a release does (ADR 0022), and
// the wave completes when no route of it is left. The caller holds the wave.
func (w writer) saveOffered(ctx context.Context, r *route.Route, wv *wave.DeliveryWave, events []shared.Event) error {
	if err := w.Routes.Save(ctx, r); err != nil {
		return err
	}
	uncovered := r.State() == route.StateUncovered
	if uncovered && wv.State() == wave.StateDispatched {
		more, err := w.reinductReleased(ctx, wv, r)
		if err != nil {
			return err
		}
		events = append(events, more...)
	}
	if err := w.publish(ctx, events); err != nil {
		return err
	}
	if !uncovered {
		return nil
	}
	_, err := w.completeWaveIfDone(ctx, wv.ID())
	return err
}

// expireRoute applies the sweep to one route in the current unit of work. It
// never waits for the route or its wave: a held row is left for the next pass.
// It returns the events it raised: none when the route did not change.
func (w writer) expireRoute(ctx context.Context, id route.ID) ([]shared.Event, error) {
	r, locked, err := w.tryLockRoute(ctx, id, route.StateUnassigned)
	if err != nil || !locked || r == nil {
		return nil, err
	}
	wv, err := w.Waves.Get(ctx, r.WaveID())
	if err != nil {
		return nil, err
	}
	var in route.Expiry
	if o, open := r.OpenOffer(); open {
		if in.Offeree, err = w.Partners.Get(ctx, o.DSPID); err != nil {
			return nil, err
		}
		if in.Rest, err = w.partnersOf(ctx, r.NextCandidates(o.ID)); err != nil {
			return nil, err
		}
		in.NextID = w.IDs.NewOfferID()
	}
	events := r.Expire(in, wv, w.now())
	if len(events) == 0 {
		return nil, nil
	}
	if err := w.saveOffered(ctx, r, wv, events); err != nil {
		return nil, err
	}
	return events, nil
}

// ExpireRouteOffers is the offer sweep of ADR 0025: it expires the offers past
// their deadline or made to a partner that is no longer ACTIVE, moves their
// cascades on and makes UNCOVERED the routes nobody will take. Each route is
// its own unit of work. The pass walks the due routes by id from a cursor it
// keeps, so a route that keeps failing can not starve the ones after it; a
// short page wraps the cursor to the start.
type ExpireRouteOffers struct {
	writer
	after route.ID
}

// NewExpireRouteOffers builds the sweep.
func NewExpireRouteOffers(d Deps) *ExpireRouteOffers {
	return &ExpireRouteOffers{writer: writer{d}}
}

// Execute runs one bounded pass over at most limit routes and returns how many
// it changed; the errors of single routes are joined.
func (uc *ExpireRouteOffers) Execute(ctx context.Context, limit int) (int, error) {
	ids, err := uc.Routes.ListDueOffers(ctx, uc.now(), uc.after, limit)
	if err != nil {
		return 0, err
	}
	uc.after = ""
	if len(ids) == limit && limit > 0 {
		uc.after = ids[len(ids)-1]
	}
	changed := 0
	var errs []error
	for _, id := range ids {
		events, err := transact(ctx, uc.UoW, func(ctx context.Context) ([]shared.Event, error) {
			return uc.expireRoute(ctx, id)
		})
		if err != nil {
			errs = append(errs, err)
		}
		if len(events) > 0 {
			changed++
			// The sweep never accepts, so no planning instant is needed.
			uc.recordOffers(ctx, time.Time{}, events)
		}
	}
	return changed, errors.Join(errs...)
}
