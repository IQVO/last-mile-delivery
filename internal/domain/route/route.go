// Package route is the Route aggregate: one delivery service partner's van route
// within one wave, as ordered stops, and the delivery attempts recorded on it.
//
// States: PLANNED, OUT_FOR_DELIVERY, COMPLETED, CLOSED, RELEASED; transitions
// PLANNED -> OUT_FOR_DELIVERY (StartRoute), OUT_FOR_DELIVERY -> COMPLETED
// (CompleteRoute), OUT_FOR_DELIVERY -> CLOSED (CloseRoute, ADR 0021: the
// packages without an attempt are marked NOT_ATTEMPTED) and PLANNED -> RELEASED
// (ReleaseRoute, ADR 0022: the partner was deactivated before the van left). A
// route planned without a partner is UNASSIGNED (ADR 0025): it has no dspId,
// holds its packages and cannot start. Such a route is offered to ranked
// partners one at a time (route_offer.go); acceptance makes it PLANNED. With no
// partner left it is UNCOVERED (route_offer_expiry.go), terminal. RecordAttempt keeps OUT_FOR_DELIVERY. Invariants: stops <= the
// partner's van capacity (ErrRouteOverCapacity); an attempt is recorded only on an
// OUT_FOR_DELIVERY route (ErrRouteNotStarted); a package is delivered at most once
// (ErrAlreadyDelivered). Gap Register G34 adds: a route holds only packages
// inducted in its wave, only from INDUCTION_CLOSED. Outcomes are per package; a
// stop's outcome is derived (G17).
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

// The Route invariants of the model and of ADR 0002, by name.
var (
	// ErrRouteOverCapacity: stops must not exceed the partner's van capacity (409).
	ErrRouteOverCapacity = errors.New("route over capacity")
	// ErrRouteNotStarted: an attempt is recorded only on an OUT_FOR_DELIVERY route (409).
	ErrRouteNotStarted = errors.New("route not started")
	// ErrAlreadyDelivered: a package is delivered at most once (409).
	ErrAlreadyDelivered = shared.ErrAlreadyDelivered
	// ErrPackageNotOnRoute: the attempted package is not on the route (404).
	ErrPackageNotOnRoute = errors.New("package not on route")
	// ErrAttemptAlreadyRecorded: one attempt per package per route (409).
	ErrAttemptAlreadyRecorded = errors.New("attempt already recorded")
	// ErrPackageNotInducted: a route holds only packages inducted in its wave (409).
	ErrPackageNotInducted = errors.New("package not inducted in the wave")
	// ErrPackageAlreadyRouted: a package is on at most one route of a wave (409).
	ErrPackageAlreadyRouted = errors.New("package already on a route")
	// ErrStopKeyMismatch: the packages of one stop share one stopKey (409).
	ErrStopKeyMismatch = errors.New("stop key mismatch")
	// ErrPartnerInactive: a route is given only to an ACTIVE partner (409).
	ErrPartnerInactive = errors.New("partner inactive")
	// ErrPartnerStationMismatch: the partner works for the wave's station (409).
	ErrPartnerStationMismatch = errors.New("partner station mismatch")
	// ErrRouteIncomplete: a route completes only when every package has an attempt (409).
	ErrRouteIncomplete = errors.New("route incomplete")
)

// ID identifies a route (routeId).
type ID string

// State is the lifecycle state of a route.
type State string

// The three route states of the model, plus CLOSED (ADR 0021), RELEASED
// (ADR 0022) and UNASSIGNED (ADR 0025).
const (
	StatePlanned        State = "PLANNED"
	StateOutForDelivery State = "OUT_FOR_DELIVERY"
	StateCompleted      State = "COMPLETED"
	// StateClosed: terminal; the route was closed with packages the driver
	// never attempted (ADR 0021). It is not COMPLETED.
	StateClosed State = "CLOSED"
	// StateReleased: terminal; the route was released before the van left
	// (its partner was deactivated) and holds no package any more (ADR 0022).
	StateReleased State = "RELEASED"
	// StateUnassigned: planned without a partner; no dspId (ADR 0025).
	StateUnassigned State = "UNASSIGNED"
	// StateUncovered: terminal; nobody took the offered route. It has no dspId
	// and holds no package any more (ADR 0025).
	StateUncovered State = "UNCOVERED"
)

// Valid reports whether s is one of the seven states.
func (s State) Valid() bool {
	switch s {
	case StatePlanned, StateOutForDelivery, StateCompleted, StateClosed, StateReleased, StateUnassigned, StateUncovered:
		return true
	}
	return false
}

// Outcome is the result of a delivery attempt.
type Outcome string

// The three attempt outcomes.
const (
	OutcomeDelivered Outcome = "DELIVERED"
	OutcomeFailed    Outcome = "FAILED"
	// OutcomeCollected: something was collected from the stop (a return
	// package whose induction is PICKUP; ADR 0017).
	OutcomeCollected Outcome = "COLLECTED"
)

// OutcomeNotAttempted is internal: CloseRoute writes it for a package the
// driver never attempted (ADR 0021). A driver can not report it and no
// DeliveryAttempted carries it.
const OutcomeNotAttempted Outcome = "NOT_ATTEMPTED"

// Valid reports whether o is DELIVERED, FAILED or COLLECTED: the outcomes a
// driver reports.
func (o Outcome) Valid() bool {
	return o == OutcomeDelivered || o == OutcomeFailed || o == OutcomeCollected
}

// Stored reports whether o may be stored on an attempt: a reportable outcome
// or NOT_ATTEMPTED.
func (o Outcome) Stored() bool { return o.Valid() || o == OutcomeNotAttempted }

// MaxFailureReason is the longest accepted failure reason in characters.
const MaxFailureReason = 200

// Stop is one stop of a route: a 1-based number and the packages delivered there.
type Stop struct {
	No              int
	TrackingNumbers []string
}

// Attempt is one recorded delivery attempt of one package.
type Attempt struct {
	TrackingNumber string
	Outcome        Outcome
	Detail         Detail
	FailureReason  string
	At             time.Time
}

// Route is the aggregate root.
type Route struct {
	id       ID
	waveID   wave.ID
	dspID    partner.ID
	station  string
	state    State
	stops    []Stop
	attempts []Attempt
	version  int64
	// The offer cascade of a route planned without a partner (ADR 0025).
	candidates []partner.ID
	offerTTL   time.Duration
	offers     []Offer
	// plannedAt is when a route without a partner was planned; zero otherwise
	// and on rows older than migration 0014.
	plannedAt time.Time
}

// Snapshot is the persisted form of a route. Restore validates it.
type Snapshot struct {
	ID            ID
	WaveID        wave.ID
	DSPID         partner.ID
	StationNodeID string
	State         State
	Stops         []Stop
	Attempts      []Attempt
	Version       int64
	Candidates    []partner.ID
	OfferTTL      time.Duration
	Offers        []Offer
	PlannedAt     time.Time
}

// Planning is what Plan reads of the other aggregates and of the station: the
// wave and the partner (read only) and the packages other routes of the wave
// already hold.
type Planning struct {
	Wave    *wave.DeliveryWave
	Partner *partner.DeliveryServicePartner
	Routed  map[string]bool
	// At is the instant of planning, kept on an UNASSIGNED route.
	At time.Time
}

// Plan creates a PLANNED route at version 1 and raises RoutePlanned.
func Plan(id ID, stops []Stop, pl Planning, now time.Time) (*Route, []shared.Event, error) {
	if !shared.ValidID(string(id)) || pl.Wave == nil || pl.Partner == nil {
		return nil, nil, shared.Invalid("routeId, the wave and the partner are required")
	}
	if err := checkStops(stops); err != nil {
		return nil, nil, shared.Invalid("%v", err)
	}
	if err := checkPlanning(stops, pl); err != nil {
		return nil, nil, err
	}
	r := &Route{
		id: id, waveID: pl.Wave.ID(), dspID: pl.Partner.ID(), station: pl.Wave.StationNodeID(),
		state: StatePlanned, stops: cloneStops(stops), version: 1,
	}
	ev := RoutePlanned{
		Header: shared.Header{Version: r.version, At: shared.UTC(now)}, RouteID: r.id, WaveID: r.waveID, DSPID: r.dspID, StopCount: len(r.stops),
	}
	return r, []shared.Event{ev}, nil
}

func cloneStops(in []Stop) []Stop {
	out := make([]Stop, len(in))
	for i, s := range in {
		out[i] = Stop{No: s.No, TrackingNumbers: slices.Clone(s.TrackingNumbers)}
	}
	return out
}

// RecordAttempt records one delivery attempt of one package and raises
// DeliveryAttempted. kind is the package's induction kind (ADR 0017):
// COLLECTED is legal only for a PICKUP package; FAILED is legal for both.
// at is the instant the driver reports, now the instant of the change.
func (r *Route) RecordAttempt(trackingNumber string, kind wave.Kind, outcome Outcome, detail Detail, failureReason string, at, now time.Time) ([]shared.Event, error) {
	if err := checkAttempt(trackingNumber, kind, outcome, detail, failureReason, at); err != nil {
		return nil, shared.Invalid("%v", err)
	}
	if r.state != StateOutForDelivery {
		return nil, fmt.Errorf("%w: route %s is %s", ErrRouteNotStarted, r.id, r.state)
	}
	if !r.HasPackage(trackingNumber) {
		return nil, fmt.Errorf("%w: %s on route %s", ErrPackageNotOnRoute, trackingNumber, r.id)
	}
	if prev, ok := r.AttemptOf(trackingNumber); ok {
		if prev.Outcome == OutcomeDelivered {
			return nil, fmt.Errorf("%w: %s", ErrAlreadyDelivered, trackingNumber)
		}
		return nil, fmt.Errorf("%w: %s on route %s", ErrAttemptAlreadyRecorded, trackingNumber, r.id)
	}
	a := Attempt{TrackingNumber: trackingNumber, Outcome: outcome, Detail: detail, FailureReason: failureReason, At: shared.UTC(at)}
	r.attempts = append(r.attempts, a)
	r.version++
	ev := DeliveryAttempted{
		Header: shared.Header{Version: r.version, At: shared.UTC(now)}, RouteID: r.id, TrackingNumber: trackingNumber,
		Outcome: outcome, Detail: detail, FailureReason: failureReason, At: a.At,
	}
	return []shared.Event{ev}, nil
}

func checkAttempt(trackingNumber string, kind wave.Kind, outcome Outcome, detail Detail, reason string, at time.Time) error {
	if !shared.ValidID(trackingNumber) {
		return fmt.Errorf("trackingNumber %q is not a valid id", trackingNumber)
	}
	if !outcome.Valid() {
		return fmt.Errorf("outcome %q is not DELIVERED, FAILED or COLLECTED", outcome)
	}
	if at.IsZero() {
		return errors.New("the attempt instant is required")
	}
	if outcome == OutcomeCollected && kind != wave.KindPickup {
		return fmt.Errorf("outcome COLLECTED needs a PICKUP induction of %s", trackingNumber)
	}
	if !detail.Valid(outcome) {
		return fmt.Errorf("outcomeDetail %q is not allowed for a %s attempt", detail, outcome)
	}
	if outcome != OutcomeFailed && reason != "" {
		return fmt.Errorf("failureReason is only for a FAILED attempt")
	}
	if outcome == OutcomeFailed && !shared.ValidTextN(reason, MaxFailureReason) {
		return fmt.Errorf("a FAILED attempt needs a failureReason of 1 to %d characters, trimmed", MaxFailureReason)
	}
	return nil
}

// checkPersistedAttempt re-validates a stored attempt: every rule of
// checkAttempt except the induction-kind rule, which only the wave knows at
// write time — a stored COLLECTED was kind-checked when it was recorded
// (ADR 0017). A NOT_ATTEMPTED attempt carries neither detail nor reason
// (ADR 0021).
func checkPersistedAttempt(trackingNumber string, outcome Outcome, detail Detail, reason string, at time.Time) error {
	if outcome != OutcomeNotAttempted {
		return checkAttempt(trackingNumber, wave.KindPickup, outcome, detail, reason, at)
	}
	if !shared.ValidID(trackingNumber) || at.IsZero() || detail != "" || reason != "" {
		return fmt.Errorf("NOT_ATTEMPTED attempt of %q needs a valid id and an instant, and carries no detail or reason", trackingNumber)
	}
	return nil
}

// Complete moves OUT_FOR_DELIVERY to COMPLETED once every package has an
// attempt (ErrRouteIncomplete otherwise). It raises no event.
func (r *Route) Complete() error {
	if r.state != StateOutForDelivery {
		return fmt.Errorf("%w: CompleteRoute needs route %s OUT_FOR_DELIVERY but it is %s", shared.ErrIllegalTransition, r.id, r.state)
	}
	if !r.AllAttempted() {
		return fmt.Errorf("%w: route %s has %d of %d packages attempted", ErrRouteIncomplete, r.id, len(r.attempts), len(r.Packages()))
	}
	r.state = StateCompleted
	r.version++
	return nil
}

// ID returns the route id.
func (r *Route) ID() ID { return r.id }

// WaveID returns the wave the route runs in.
func (r *Route) WaveID() wave.ID { return r.waveID }

// DSPID returns the partner running the route; empty while UNASSIGNED or
// UNCOVERED.
func (r *Route) DSPID() partner.ID { return r.dspID }

// StationNodeID returns the station, copied from the wave.
func (r *Route) StationNodeID() string { return r.station }

// State returns the lifecycle state.
func (r *Route) State() State { return r.state }

// PlannedAt returns when the route was planned without a partner, or zero.
func (r *Route) PlannedAt() time.Time { return r.plannedAt }

// Version returns the aggregate version.
func (r *Route) Version() int64 { return r.version }

// Stops returns a copy of the stops.
func (r *Route) Stops() []Stop { return cloneStops(r.stops) }

// Attempts returns a copy of the attempts in recording order.
func (r *Route) Attempts() []Attempt { return slices.Clone(r.attempts) }

// Snapshot returns the persisted form.
func (r *Route) Snapshot() Snapshot {
	return Snapshot{
		ID: r.id, WaveID: r.waveID, DSPID: r.dspID, StationNodeID: r.station, State: r.state, Stops: r.Stops(),
		Attempts: r.Attempts(), Version: r.version,
		Candidates: slices.Clone(r.candidates), OfferTTL: r.offerTTL, Offers: r.Offers(), PlannedAt: r.plannedAt,
	}
}
