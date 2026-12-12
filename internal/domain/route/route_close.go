package route

import (
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// MaxCloseReason is the longest accepted close reason in characters.
const MaxCloseReason = 200

// Close moves OUT_FOR_DELIVERY to the terminal CLOSED (ADR 0021): every package
// without an attempt gets a NOT_ATTEMPTED attempt at closedAt and raises one
// PackageNotAttempted, in stop order. The attempts already recorded are kept.
// A route whose every package has an attempt completes instead, so Close
// refuses it with ErrIllegalTransition. reason is free text of 1 to
// MaxCloseReason characters, trimmed; now is the instant of the change.
func (r *Route) Close(reason string, closedAt, now time.Time) ([]shared.Event, error) {
	if err := checkClose(reason, closedAt); err != nil {
		return nil, shared.Invalid("%v", err)
	}
	if r.state != StateOutForDelivery {
		return nil, fmt.Errorf("%w: CloseRoute needs route %s OUT_FOR_DELIVERY but it is %s", shared.ErrIllegalTransition, r.id, r.state)
	}
	if r.AllAttempted() {
		return nil, fmt.Errorf("%w: every package of route %s has an attempt, so it completes", shared.ErrIllegalTransition, r.id)
	}
	at := shared.UTC(closedAt)
	var skipped []string
	for _, tn := range r.Packages() {
		if _, ok := r.AttemptOf(tn); !ok {
			skipped = append(skipped, tn)
		}
	}
	r.state = StateClosed
	r.version++
	h := shared.Header{Version: r.version, At: shared.UTC(now)}
	events := make([]shared.Event, 0, len(skipped))
	for _, tn := range skipped {
		r.attempts = append(r.attempts, Attempt{TrackingNumber: tn, Outcome: OutcomeNotAttempted, At: at})
		events = append(events, PackageNotAttempted{
			Header: h, RouteID: r.id, WaveID: r.waveID, TrackingNumber: tn, StationNodeID: r.station, ClosedAt: at, Reason: reason,
		})
	}
	return events, nil
}

func checkClose(reason string, closedAt time.Time) error {
	if !shared.ValidTextN(reason, MaxCloseReason) {
		return fmt.Errorf("a close needs a reason of 1 to %d characters, trimmed", MaxCloseReason)
	}
	if closedAt.IsZero() {
		return errors.New("the closing instant is required")
	}
	return nil
}
