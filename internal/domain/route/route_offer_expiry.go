package route

import (
	"slices"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// UncoveredReason says why nobody will take a route (ADR 0025).
type UncoveredReason string

// The reasons of an UNCOVERED route.
const (
	// UncoveredExhausted: no candidate after the last offer can run the route.
	UncoveredExhausted UncoveredReason = "EXHAUSTED"
	// UncoveredWindowClosed: the wave takes no offer any more, its delivery
	// window has ended.
	UncoveredWindowClosed UncoveredReason = "WINDOW_CLOSED"
)

// Expiry is the input of Expire: the partner of the open offer as it is now
// (nil when there is none), the candidates ranked after it and the id of the
// next offer.
type Expiry struct {
	Offeree *partner.DeliveryServicePartner
	Rest    []*partner.DeliveryServicePartner
	NextID  OfferID
}

// Expire is what the sweep does to a route (ADR 0025). An open offer that is
// past its deadline, past the wave's delivery window or made to a partner that
// is no longer ACTIVE becomes EXPIRED (RouteOfferExpired) and the cascade moves
// on: RouteOffered, or RouteUncovered. An UNASSIGNED route with no open offer
// whose delivery window has ended becomes UNCOVERED. Anything else is left
// alone and raises nothing.
func (r *Route) Expire(in Expiry, wv *wave.DeliveryWave, now time.Time) []shared.Event {
	if r.state != StateUnassigned {
		return nil
	}
	ended := !now.Before(wv.WindowEnd())
	i, open := r.openOffer()
	if !open {
		if !ended {
			return nil
		}
		r.version++
		return []shared.Event{r.uncover(UncoveredWindowClosed, now)}
	}
	o := r.offers[i]
	gone := in.Offeree != nil && !in.Offeree.Active()
	if !ended && !gone && now.Before(o.ExpiresAt) {
		return nil
	}
	r.offers[i].State = OfferExpired
	r.version++
	expired := RouteOfferExpired{
		Header: shared.Header{Version: r.version, At: shared.UTC(now)}, RouteID: r.id, OfferID: o.ID, DSPID: o.DSPID,
	}
	return []shared.Event{expired, r.advance(o.Rank, in.Rest, in.NextID, wv, now)}
}

// OpenOffer returns the OPEN offer of the route, if any.
func (r *Route) OpenOffer() (Offer, bool) {
	i, ok := r.openOffer()
	if !ok {
		return Offer{}, false
	}
	return r.offers[i], true
}

// advance follows the closing of the offer of this rank: it offers the route to
// the first of the remaining candidates that can still run it, and makes it
// UNCOVERED when there is none or the wave takes no offer any more.
func (r *Route) advance(rank int, rest []*partner.DeliveryServicePartner, next OfferID, wv *wave.DeliveryWave, now time.Time) shared.Event {
	if !takesOffers(wv, now) {
		return r.uncover(UncoveredWindowClosed, now)
	}
	for _, p := range rest {
		if n := slices.Index(r.candidates, p.ID()) + 1; n > rank && r.checkCandidate(p) == nil {
			return r.open(next, n, wv, now)
		}
	}
	return r.uncover(UncoveredExhausted, now)
}

// uncover moves the route to the terminal UNCOVERED: it holds no package any
// more.
func (r *Route) uncover(reason UncoveredReason, now time.Time) RouteUncovered {
	r.state = StateUncovered
	return RouteUncovered{
		Header: shared.Header{Version: r.version, At: shared.UTC(now)}, RouteID: r.id, WaveID: r.waveID,
		StationNodeID: r.station, TrackingNumbers: r.Packages(), Reason: reason,
	}
}
