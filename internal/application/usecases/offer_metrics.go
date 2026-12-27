package usecases

import (
	"context"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// The outcomes of a closed offer.
const (
	offerAccepted = "accepted"
	offerDeclined = "declined"
	offerExpired  = "expired"
)

// recordOffers counts what the committed events of one route say about its
// offers. plannedAt is zero when the route does not know when it was planned.
func (d Deps) recordOffers(ctx context.Context, plannedAt time.Time, events []shared.Event) {
	m := d.offerMetrics()
	for _, event := range events {
		switch e := event.(type) {
		case route.RouteOfferAccepted:
			m.OfferClosed(ctx, offerAccepted)
			if !plannedAt.IsZero() {
				m.PlanToAccept(ctx, e.At.Sub(plannedAt))
			}
		case route.RouteOfferDeclined:
			m.OfferClosed(ctx, offerDeclined)
		case route.RouteOfferExpired:
			m.OfferClosed(ctx, offerExpired)
		case route.RouteUncovered:
			m.RouteUncovered(ctx, string(e.Reason))
		}
	}
}

// offerMetrics returns the configured OfferMetrics or a no-op.
func (d Deps) offerMetrics() ports.OfferMetrics {
	if d.OfferMetrics != nil {
		return d.OfferMetrics
	}
	return noOfferMetrics{}
}

// noOfferMetrics is the OfferMetrics of a Deps without one.
type noOfferMetrics struct{}

func (noOfferMetrics) OfferClosed(context.Context, string)         {}
func (noOfferMetrics) RouteUncovered(context.Context, string)      {}
func (noOfferMetrics) PlanToAccept(context.Context, time.Duration) {}
