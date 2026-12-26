package route

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// The offer rules of ADR 0025, by name.
var (
	// ErrOfferNotFound: the route has no offer with this id (404 not-found).
	ErrOfferNotFound = errors.New("offer not found")
	// ErrOfferNotOpen: the offer was already answered (409).
	ErrOfferNotOpen = errors.New("offer not open")
	// ErrOfferExpired: the offer's deadline has passed (409).
	ErrOfferExpired = errors.New("offer expired")
	// ErrOffersAlreadyOpen: one offer of a route is open at a time (409).
	ErrOffersAlreadyOpen = errors.New("offers already open")
)

// The bounds of an offer cascade.
const (
	MaxCandidates   = 20
	MinOfferTTL     = 60 * time.Second
	MaxOfferTTL     = 24 * time.Hour
	DefaultOfferTTL = 15 * time.Minute
)

// OfferID identifies one offer (offerId).
type OfferID string

// OfferState is the lifecycle state of an offer.
type OfferState string

// The offer states. EXPIRED is reserved for the expiry sweep (ADR 0025).
const (
	OfferOpen     OfferState = "OPEN"
	OfferAccepted OfferState = "ACCEPTED"
	OfferDeclined OfferState = "DECLINED"
	OfferExpired  OfferState = "EXPIRED"
)

// Valid reports whether s is one of the four offer states.
func (s OfferState) Valid() bool {
	return s == OfferOpen || s == OfferAccepted || s == OfferDeclined || s == OfferExpired
}

// Offer is one offer of a route to one partner. Rank is the 1-based position of
// the partner in the candidate list of its cascade.
type Offer struct {
	ID        OfferID
	DSPID     partner.ID
	Rank      int
	State     OfferState
	OfferedAt time.Time
	ExpiresAt time.Time
}

// CheckCascade validates the request of a cascade: 1 to MaxCandidates unique
// partners and a TTL within bounds.
func CheckCascade(ranked []partner.ID, ttl time.Duration) error {
	if len(ranked) < 1 || len(ranked) > MaxCandidates {
		return shared.Invalid("rankedDspIds needs 1 to %d partners, got %d", MaxCandidates, len(ranked))
	}
	seen := map[partner.ID]bool{}
	for _, id := range ranked {
		if seen[id] {
			return shared.Invalid("rankedDspIds lists %q twice", id)
		}
		seen[id] = true
	}
	if ttl < MinOfferTTL || ttl > MaxOfferTTL {
		return shared.Invalid("offerTtlSeconds must be %d to %d", int(MinOfferTTL/time.Second), int(MaxOfferTTL/time.Second))
	}
	return nil
}

// Cascade is the input of StartCascade: the candidates in rank order, the TTL of
// each offer and the id of the first offer.
type Cascade struct {
	Ranked  []*partner.DeliveryServicePartner
	TTL     time.Duration
	OfferID OfferID
}

// StartCascade offers an UNASSIGNED route to the first candidate and keeps the
// list for the ones after it. Every candidate must be able to run the route and
// wv, the route's wave, must still take offers. It raises RouteOffered.
func (r *Route) StartCascade(c Cascade, wv *wave.DeliveryWave, now time.Time) ([]shared.Event, error) {
	ids := make([]partner.ID, len(c.Ranked))
	for i, p := range c.Ranked {
		ids[i] = p.ID()
	}
	if err := CheckCascade(ids, c.TTL); err != nil {
		return nil, err
	}
	if _, open := r.openOffer(); open {
		return nil, fmt.Errorf("%w: route %s", ErrOffersAlreadyOpen, r.id)
	}
	if r.state != StateUnassigned {
		return nil, fmt.Errorf("%w: offering needs route %s UNASSIGNED but it is %s", shared.ErrIllegalTransition, r.id, r.state)
	}
	if !takesOffers(wv, now) {
		return nil, fmt.Errorf("%w: wave %s (%s) takes no offer any more", shared.ErrIllegalTransition, wv.ID(), wv.State())
	}
	for _, p := range c.Ranked {
		if err := r.checkCandidate(p); err != nil {
			return nil, err
		}
	}
	r.candidates, r.offerTTL = ids, c.TTL
	r.version++
	return []shared.Event{r.open(c.OfferID, 1, wv, now)}, nil
}

// AcceptOffer assigns the route to the partner of the open offer: UNASSIGNED to
// PLANNED. p is that partner as it is now. It raises RouteOfferAccepted and
// RoutePlanned.
func (r *Route) AcceptOffer(id OfferID, p *partner.DeliveryServicePartner, wv *wave.DeliveryWave, now time.Time) ([]shared.Event, error) {
	i, err := r.answerable(id, now)
	if err != nil {
		return nil, err
	}
	if p.ID() != r.offers[i].DSPID {
		return nil, shared.Invalid("offer %s is not made to partner %s", id, p.ID())
	}
	if !takesOffers(wv, now) {
		return nil, fmt.Errorf("%w: wave %s (%s) takes no acceptance any more", shared.ErrIllegalTransition, wv.ID(), wv.State())
	}
	if err := r.checkCandidate(p); err != nil {
		return nil, err
	}
	r.offers[i].State = OfferAccepted
	r.dspID, r.state = p.ID(), StatePlanned
	r.version++
	head := shared.Header{Version: r.version, At: shared.UTC(now)}
	return []shared.Event{
		RouteOfferAccepted{Header: head, RouteID: r.id, OfferID: id, DSPID: r.dspID},
		RoutePlanned{Header: head, RouteID: r.id, WaveID: r.waveID, DSPID: r.dspID, StopCount: len(r.stops)},
	}, nil
}

// Refusal is the input of DeclineOffer: the offer refused, the candidates ranked
// after it (NextCandidates) as they are now and the id of the next offer.
type Refusal struct {
	OfferID OfferID
	Rest    []*partner.DeliveryServicePartner
	NextID  OfferID
}

// DeclineOffer declines the open offer and offers the route to the first of the
// remaining candidates that can still run it. With none left, or the wave past
// taking offers, the route stays UNASSIGNED with no open offer. It raises
// RouteOfferDeclined and, with a next candidate, RouteOffered.
func (r *Route) DeclineOffer(in Refusal, wv *wave.DeliveryWave, now time.Time) ([]shared.Event, error) {
	i, err := r.answerable(in.OfferID, now)
	if err != nil {
		return nil, err
	}
	r.offers[i].State = OfferDeclined
	r.version++
	events := []shared.Event{RouteOfferDeclined{
		Header: shared.Header{Version: r.version, At: shared.UTC(now)}, RouteID: r.id, OfferID: in.OfferID, DSPID: r.offers[i].DSPID,
	}}
	if !takesOffers(wv, now) {
		return events, nil
	}
	for _, p := range in.Rest {
		rank := slices.Index(r.candidates, p.ID()) + 1
		if rank > r.offers[i].Rank && r.checkCandidate(p) == nil {
			return append(events, r.open(in.NextID, rank, wv, now)), nil
		}
	}
	return events, nil
}

// NextCandidates returns the candidates ranked after the offer, in rank order.
func (r *Route) NextCandidates(id OfferID) []partner.ID {
	for _, o := range r.offers {
		if o.ID == id && o.Rank <= len(r.candidates) {
			return slices.Clone(r.candidates[o.Rank:])
		}
	}
	return nil
}

// OfferByID returns the offer of the route with this id.
func (r *Route) OfferByID(id OfferID) (Offer, bool) {
	for _, o := range r.offers {
		if o.ID == id {
			return o, true
		}
	}
	return Offer{}, false
}

// Offers returns a copy of the offers, oldest first.
func (r *Route) Offers() []Offer { return slices.Clone(r.offers) }

func (r *Route) openOffer() (int, bool) {
	i := slices.IndexFunc(r.offers, func(o Offer) bool { return o.State == OfferOpen })
	return i, i >= 0
}

// answerable returns the index of an offer that can still be answered at now.
func (r *Route) answerable(id OfferID, now time.Time) (int, error) {
	i := slices.IndexFunc(r.offers, func(o Offer) bool { return o.ID == id })
	switch {
	case i < 0:
		return 0, fmt.Errorf("%w: %s on route %s", ErrOfferNotFound, id, r.id)
	case r.offers[i].State != OfferOpen:
		return 0, fmt.Errorf("%w: offer %s is %s", ErrOfferNotOpen, id, r.offers[i].State)
	case !now.Before(r.offers[i].ExpiresAt):
		return 0, fmt.Errorf("%w: offer %s", ErrOfferExpired, id)
	}
	return i, nil
}

func (r *Route) checkCandidate(p *partner.DeliveryServicePartner) error {
	if !p.Active() {
		return fmt.Errorf("%w: %s", ErrPartnerInactive, p.ID())
	}
	if p.StationNodeID() != r.station {
		return fmt.Errorf("%w: partner %s works for %s, the route for %s", ErrPartnerStationMismatch, p.ID(), p.StationNodeID(), r.station)
	}
	if len(r.stops) > p.VanCapacity() {
		return fmt.Errorf("%w: %d stops, van capacity %d", ErrRouteOverCapacity, len(r.stops), p.VanCapacity())
	}
	return nil
}

// open appends an OPEN offer to the candidate of this rank. The deadline is the
// TTL, capped by the wave's delivery window end. Instants are cut to the
// microsecond the store keeps.
func (r *Route) open(id OfferID, rank int, wv *wave.DeliveryWave, now time.Time) RouteOffered {
	at := shared.UTC(now).Truncate(time.Microsecond)
	expires := at.Add(r.offerTTL)
	if end := shared.UTC(wv.WindowEnd()); end.Before(expires) {
		expires = end
	}
	o := Offer{ID: id, DSPID: r.candidates[rank-1], Rank: rank, State: OfferOpen, OfferedAt: at, ExpiresAt: expires}
	r.offers = append(r.offers, o)
	return RouteOffered{
		Header: shared.Header{Version: r.version, At: shared.UTC(now)}, RouteID: r.id, WaveID: r.waveID, OfferID: id, DSPID: o.DSPID,
		StationNodeID: r.station, Rank: rank, StopCount: len(r.stops), ExpiresAt: expires,
	}
}

// takesOffers reports whether a route of the wave can still be offered or
// accepted: induction closed or dispatched, before the delivery window ends.
func takesOffers(wv *wave.DeliveryWave, now time.Time) bool {
	s := wv.State()
	return (s == wave.StateInductionClosed || s == wave.StateDispatched) && now.Before(wv.WindowEnd())
}
