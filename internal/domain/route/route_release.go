package route

import (
	"fmt"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// ReleaseReason says why a PLANNED route was released (ADR 0022).
type ReleaseReason string

// ReleasePartnerDeactivated: the partner the route was planned for was
// deactivated before the van left the station.
const ReleasePartnerDeactivated ReleaseReason = "PARTNER_DEACTIVATED"

// Valid reports whether r is a known release reason.
func (r ReleaseReason) Valid() bool { return r == ReleasePartnerDeactivated }

// Release moves PLANNED to the terminal RELEASED (ADR 0022) and raises one
// RouteReleased naming every package of the route. A released route holds no
// package any more: its packages go back to the wave's planning pool, or, once
// the wave is DISPATCHED and no route can be planned in it, to the next wave.
// Only a PLANNED route (no van on the road) can be released; any other state
// is ErrIllegalTransition. now is the instant of the change.
func (r *Route) Release(reason ReleaseReason, now time.Time) ([]shared.Event, error) {
	if !reason.Valid() {
		return nil, shared.Invalid("release reason %q is not PARTNER_DEACTIVATED", reason)
	}
	if r.state != StatePlanned {
		return nil, fmt.Errorf("%w: ReleaseRoute needs route %s PLANNED but it is %s", shared.ErrIllegalTransition, r.id, r.state)
	}
	r.state = StateReleased
	r.version++
	return []shared.Event{RouteReleased{
		Header: shared.Header{Version: r.version, At: shared.UTC(now)}, RouteID: r.id, WaveID: r.waveID, DSPID: r.dspID,
		StationNodeID: r.station, TrackingNumbers: r.Packages(), Reason: reason,
	}}, nil
}
