package route

import (
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// checkStops validates the shape of the stops: at least one, numbered 1..n in
// order, each with at least one valid tracking number, no tracking number twice.
func checkStops(stops []Stop) error {
	if len(stops) == 0 {
		return errors.New("a route needs at least one stop")
	}
	seen := map[string]bool{}
	for i, s := range stops {
		position := i + 1
		if s.No != position {
			return fmt.Errorf("stop numbers must be 1..n in order: position %d has stopNo %d", position, s.No)
		}
		if len(s.TrackingNumbers) == 0 {
			return fmt.Errorf("stop %d has no tracking number", s.No)
		}
		for _, tn := range s.TrackingNumbers {
			if !shared.ValidID(tn) {
				return fmt.Errorf("trackingNumber %q is not a valid id", tn)
			}
			if seen[tn] {
				return fmt.Errorf("trackingNumber %q is on the route twice", tn)
			}
			seen[tn] = true
		}
	}
	return nil
}

// PlanUnassigned creates an UNASSIGNED route at version 1: no partner yet
// (ADR 0025). The wave and stop rules are those of Plan; the partner rules are
// checked when a partner is offered the route. pl.Partner is ignored. It raises
// no event: RoutePlanned needs a partner.
func PlanUnassigned(id ID, stops []Stop, pl Planning) (*Route, error) {
	if !shared.ValidID(string(id)) || pl.Wave == nil {
		return nil, shared.Invalid("routeId and the wave are required")
	}
	if err := checkStops(stops); err != nil {
		return nil, shared.Invalid("%v", err)
	}
	if err := checkWaveOpenForPlanning(pl); err != nil {
		return nil, err
	}
	if err := checkAllStopPackages(stops, pl); err != nil {
		return nil, err
	}
	return &Route{
		id: id, waveID: pl.Wave.ID(), station: pl.Wave.StationNodeID(),
		state: StateUnassigned, stops: cloneStops(stops), version: 1,
		plannedAt: shared.UTC(pl.At).Truncate(time.Microsecond),
	}, nil
}

func checkWaveOpenForPlanning(pl Planning) error {
	if pl.Wave.State() != wave.StateInductionClosed {
		return fmt.Errorf("%w: PlanRoute needs wave %s INDUCTION_CLOSED but it is %s", shared.ErrIllegalTransition, pl.Wave.ID(), pl.Wave.State())
	}
	return nil
}

func checkAllStopPackages(stops []Stop, pl Planning) error {
	for _, s := range stops {
		if err := checkStopPackages(s, pl); err != nil {
			return err
		}
	}
	return nil
}

func checkPlanning(stops []Stop, pl Planning) error {
	if err := checkWaveOpenForPlanning(pl); err != nil {
		return err
	}
	if !pl.Partner.Active() {
		return fmt.Errorf("%w: %s", ErrPartnerInactive, pl.Partner.ID())
	}
	if pl.Partner.StationNodeID() != pl.Wave.StationNodeID() {
		return fmt.Errorf("%w: partner %s works for %s, the wave for %s", ErrPartnerStationMismatch, pl.Partner.ID(), pl.Partner.StationNodeID(), pl.Wave.StationNodeID())
	}
	if len(stops) > pl.Partner.VanCapacity() {
		return fmt.Errorf("%w: %d stops, van capacity %d", ErrRouteOverCapacity, len(stops), pl.Partner.VanCapacity())
	}
	return checkAllStopPackages(stops, pl)
}

func checkStopPackages(s Stop, pl Planning) error {
	key := ""
	for i, tn := range s.TrackingNumbers {
		in, ok := pl.Wave.Induction(tn)
		if !ok {
			return fmt.Errorf("%w: %s in wave %s", ErrPackageNotInducted, tn, pl.Wave.ID())
		}
		if pl.Routed[tn] {
			return fmt.Errorf("%w: %s", ErrPackageAlreadyRouted, tn)
		}
		if i > 0 && in.StopKey != key {
			return fmt.Errorf("%w: stop %d mixes stop keys", ErrStopKeyMismatch, s.No)
		}
		key = in.StopKey
	}
	return nil
}
