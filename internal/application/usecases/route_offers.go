package usecases

import (
	"context"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// changeRoute runs one command on a route under the wave-then-route lock order
// of ADR 0022, then saves it with the events the command raised.
func (w writer) changeRoute(ctx context.Context, id route.ID, apply func(context.Context, *route.Route, *wave.DeliveryWave) ([]shared.Event, error)) (views.Route, error) {
	var raised []shared.Event
	var plannedAt time.Time
	v, err := transact(ctx, w.UoW, func(ctx context.Context) (views.Route, error) {
		r, wv, err := w.lockedRoute(ctx, id)
		if err != nil {
			return views.Route{}, err
		}
		events, err := apply(ctx, r, wv)
		if err != nil {
			return views.Route{}, err
		}
		if err := w.saveOffered(ctx, r, wv, events); err != nil {
			return views.Route{}, err
		}
		raised, plannedAt = events, r.PlannedAt()
		return views.RouteFrom(r), nil
	})
	if err == nil {
		w.recordOffers(ctx, plannedAt, raised)
	}
	return v, err
}

func (w writer) partnersOf(ctx context.Context, ids []partner.ID) ([]*partner.DeliveryServicePartner, error) {
	out := make([]*partner.DeliveryServicePartner, 0, len(ids))
	for _, id := range ids {
		p, err := w.Partners.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// OfferRouteCommand is the input of OfferRoute.
type OfferRouteCommand struct {
	RouteID route.ID
	Ranked  []partner.ID
	TTL     time.Duration
}

// OfferRoute starts the offer cascade of an UNASSIGNED route (ADR 0025).
type OfferRoute struct{ writer }

// NewOfferRoute builds the use case.
func NewOfferRoute(d Deps) *OfferRoute { return &OfferRoute{writer{d}} }

// Execute offers the route to the first candidate (RouteOffered). The request is
// checked before anything is read.
func (uc *OfferRoute) Execute(ctx context.Context, cmd OfferRouteCommand) (views.Route, error) {
	if err := route.CheckCascade(cmd.Ranked, cmd.TTL); err != nil {
		return views.Route{}, err
	}
	return uc.changeRoute(ctx, cmd.RouteID, func(ctx context.Context, r *route.Route, wv *wave.DeliveryWave) ([]shared.Event, error) {
		ranked, err := uc.partnersOf(ctx, cmd.Ranked)
		if err != nil {
			return nil, err
		}
		return r.StartCascade(route.Cascade{Ranked: ranked, TTL: cmd.TTL, OfferID: uc.IDs.NewOfferID()}, wv, uc.now())
	})
}

// AcceptOffer accepts the open offer of a route.
type AcceptOffer struct{ writer }

// NewAcceptOffer builds the use case.
func NewAcceptOffer(d Deps) *AcceptOffer { return &AcceptOffer{writer{d}} }

// Execute assigns the route to the offered partner (RouteOfferAccepted and
// RoutePlanned).
func (uc *AcceptOffer) Execute(ctx context.Context, id route.ID, offer route.OfferID) (views.Route, error) {
	return uc.changeRoute(ctx, id, func(ctx context.Context, r *route.Route, wv *wave.DeliveryWave) ([]shared.Event, error) {
		o, ok := r.OfferByID(offer)
		if !ok {
			return nil, route.ErrOfferNotFound
		}
		p, err := uc.Partners.Get(ctx, o.DSPID)
		if err != nil {
			return nil, err
		}
		return r.AcceptOffer(offer, p, wv, uc.now())
	})
}

// DeclineOffer declines the open offer of a route.
type DeclineOffer struct{ writer }

// NewDeclineOffer builds the use case.
func NewDeclineOffer(d Deps) *DeclineOffer { return &DeclineOffer{writer{d}} }

// Execute declines the offer (RouteOfferDeclined) and offers the route to the
// next candidate that can still run it (RouteOffered); with none left the route
// becomes UNCOVERED (RouteUncovered).
func (uc *DeclineOffer) Execute(ctx context.Context, id route.ID, offer route.OfferID) (views.Route, error) {
	return uc.changeRoute(ctx, id, func(ctx context.Context, r *route.Route, wv *wave.DeliveryWave) ([]shared.Event, error) {
		rest, err := uc.partnersOf(ctx, r.NextCandidates(offer))
		if err != nil {
			return nil, err
		}
		return r.DeclineOffer(route.Refusal{OfferID: offer, Rest: rest, NextID: uc.IDs.NewOfferID()}, wv, uc.now())
	})
}
