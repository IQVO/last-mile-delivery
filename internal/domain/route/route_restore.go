package route

import (
	"errors"
	"fmt"
	"slices"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// Restore rebuilds a persisted route, validating every invariant.
func Restore(s Snapshot) (*Route, error) {
	if err := checkSnapshot(s); err != nil {
		return nil, shared.Corrupt("route %q: %v", s.ID, err)
	}
	return &Route{
		id: s.ID, waveID: s.WaveID, dspID: s.DSPID, station: s.StationNodeID, state: s.State, stops: cloneStops(s.Stops),
		attempts: normaliseAttempts(s.Attempts), version: s.Version,
		candidates: slices.Clone(s.Candidates), offerTTL: s.OfferTTL, offers: normaliseOffers(s.Offers),
		plannedAt: shared.UTC(s.PlannedAt),
	}, nil
}

func normaliseAttempts(in []Attempt) []Attempt {
	if len(in) == 0 {
		return nil
	}
	out := make([]Attempt, len(in))
	for i, a := range in {
		out[i] = Attempt{TrackingNumber: a.TrackingNumber, Outcome: a.Outcome, Detail: a.Detail, FailureReason: a.FailureReason, At: shared.UTC(a.At)}
	}
	return out
}

func checkSnapshot(s Snapshot) error {
	if !shared.ValidID(string(s.ID)) || !shared.ValidID(string(s.WaveID)) || !shared.ValidID(s.StationNodeID) {
		return errors.New("routeId, waveId and stationNodeId must be valid ids")
	}
	if s.Version < 1 || !s.State.Valid() {
		return errors.New("a version of at least 1 and a route state are required")
	}
	if err := checkSnapshotPartner(s); err != nil {
		return err
	}
	if err := checkSnapshotOffers(s); err != nil {
		return err
	}
	if err := checkStops(s.Stops); err != nil {
		return err
	}
	if err := checkSnapshotAttempts(s); err != nil {
		return err
	}
	return nil
}

// checkSnapshotPartner: an UNASSIGNED or UNCOVERED route has no dspId, every
// other one has a valid dspId (ADR 0025).
func checkSnapshotPartner(s Snapshot) error {
	if s.State == StateUnassigned || s.State == StateUncovered {
		if s.DSPID != "" {
			return errors.New("an UNASSIGNED or UNCOVERED route has no dspId")
		}
		return nil
	}
	if !shared.ValidID(string(s.DSPID)) {
		return errors.New("dspId must be a valid id")
	}
	return nil
}

// mayHoldAttempts reports whether a route in state s may have attempts: an
// UNASSIGNED, UNCOVERED, PLANNED or RELEASED route never left the station.
func (s State) mayHoldAttempts() bool {
	return s != StatePlanned && s != StateReleased && s != StateUnassigned && s != StateUncovered
}

func checkSnapshotAttempts(s Snapshot) error {
	if !s.State.mayHoldAttempts() && len(s.Attempts) > 0 {
		return errors.New("an UNASSIGNED, UNCOVERED, PLANNED or RELEASED route has no attempts")
	}
	on := map[string]bool{}
	for _, st := range s.Stops {
		for _, tn := range st.TrackingNumbers {
			on[tn] = true
		}
	}
	seen := map[string]bool{}
	skipped := 0
	for _, a := range s.Attempts {
		if a.Outcome == OutcomeNotAttempted {
			skipped++
		}
		if !on[a.TrackingNumber] || seen[a.TrackingNumber] {
			return fmt.Errorf("attempt of %q is not a first attempt of a package on the route", a.TrackingNumber)
		}
		seen[a.TrackingNumber] = true
		if err := checkPersistedAttempt(a.TrackingNumber, a.Outcome, a.Detail, a.FailureReason, a.At); err != nil {
			return err
		}
	}
	if s.State == StateCompleted && len(s.Attempts) != len(on) {
		return errors.New("a COMPLETED route has an attempt for every package")
	}
	if (s.State == StateClosed) != (skipped > 0) {
		return errors.New("NOT_ATTEMPTED attempts exist exactly on a CLOSED route")
	}
	if s.State == StateClosed && len(s.Attempts) != len(on) {
		return errors.New("a CLOSED route has an attempt for every package")
	}
	return nil
}
