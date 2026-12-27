package usecases

import (
	"context"
	"errors"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/repository"
	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/history"
	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// SweepLimit bounds how many waiting packages one ScheduleWave inducts (ADR 0002, A19).
const SweepLimit = 1000

// stopInfo returns the stop key and assignment id of a package from the
// PackageStopView; a package with no label data is its own stop (A4).
func (w writer) stopInfo(ctx context.Context, trackingNumber string) (stopKey, assignmentID string, err error) {
	ps, err := w.PackageStops.Get(ctx, trackingNumber)
	ok, err := found(err)
	if err != nil {
		return "", "", err
	}
	if !ok {
		return "pkg:" + trackingNumber, "", nil
	}
	return ps.StopKey, ps.AssignmentID, nil
}

// carrierAreaRefused reports whether the package's destination prefix is
// assigned to a CARRIER_HANDOFF area (ADR 0015): a carrier carries that final
// leg from a handoff node, so the package never enters this context. A package
// without label data, or whose prefix has no stored assignment, is not
// refused: refusal needs a known CARRIER_HANDOFF declaration.
func (w writer) carrierAreaRefused(ctx context.Context, trackingNumber string) (bool, error) {
	ps, err := w.PackageStops.Get(ctx, trackingNumber)
	ok, err := found(err)
	if err != nil || !ok || ps.DestinationPostalPrefix == "" {
		return false, err
	}
	area, err := w.ServiceAreas.Get(ctx, ps.DestinationPostalPrefix)
	ok, err = found(err)
	if err != nil || !ok {
		return false, err
	}
	return area.DeliveryMode == views.CarrierHandoff, nil
}

// place tries the eligible waves of the station in order (A6): the OPEN waves
// whose cutoff is after at, earliest first. The first wave that accepts the
// package is saved and its id returned with the raised events; no wave is the
// empty id. The station's own placement is always a DELIVERY induction: a
// PICKUP kind is written only by an explicit caller of the aggregate's seam,
// none exists yet (ADR 0017, activation-gated).
func (w writer) place(ctx context.Context, station, trackingNumber, stopKey string, at time.Time) (wave.ID, []shared.Event, error) {
	waves, err := w.Waves.List(ctx, repository.WaveFilter{StationNodeID: station, State: wave.StateOpen, InductCutoffAfter: at})
	if err != nil {
		return "", nil, err
	}
	notBefore, err := w.notBefore(ctx, trackingNumber)
	if err != nil {
		return "", nil, err
	}
	now := w.now()
	for _, wv := range waves {
		if wv.ServiceDate() < notBefore {
			continue // held: this wave runs too early (ADR 0026)
		}
		events, err := wv.Induct(trackingNumber, stopKey, wave.KindDelivery, at, now)
		if errors.Is(err, wave.ErrWaveFull) || errors.Is(err, wave.ErrInductionClosed) {
			continue
		}
		if errors.Is(err, wave.ErrAlreadyInducted) {
			return wv.ID(), nil, nil
		}
		if err != nil {
			return "", nil, err
		}
		if err := w.Waves.Save(ctx, wv); err != nil {
			return "", nil, err
		}
		return wv.ID(), events, nil
	}
	return "", nil, nil
}

// notBefore is the date before which no wave may take the package ("" when it
// is not held).
func (w writer) notBefore(ctx context.Context, trackingNumber string) (string, error) {
	_, assignmentID, err := w.stopInfo(ctx, trackingNumber)
	if err != nil {
		return "", err
	}
	return w.Holds.NotBefore(ctx, trackingNumber, assignmentID)
}

// held reports whether the station has not yet reached the package's hold
// date. A held package that waits raises nothing (ADR 0026).
func (w writer) held(ctx context.Context, station, trackingNumber string) (bool, error) {
	notBefore, err := w.notBefore(ctx, trackingNumber)
	if err != nil || notBefore == "" {
		return false, err
	}
	zone, err := w.stationZone(ctx, station)
	if err != nil {
		return false, err
	}
	return hold.LocalDate(w.now(), zone) < notBefore, nil
}

// stationZone is the station's time zone, "" when the station is not known.
func (w writer) stationZone(ctx context.Context, station string) (string, error) {
	st, err := w.Stations.Get(ctx, station)
	ok, err := found(err)
	if err != nil || !ok {
		return "", err
	}
	return st.Timezone, nil
}

// waitSilently drops the deferral events of a package that is only held.
func (w writer) waitSilently(ctx context.Context, station, trackingNumber string, events []shared.Event) ([]shared.Event, error) {
	held, err := w.held(ctx, station, trackingNumber)
	if err != nil || held {
		return nil, err
	}
	return events, nil
}

// arrive handles a package that reached the station (policy InductOnArrival): a
// new package is inducted or deferred; a waiting one is retried; a package
// already inducted, delivered or returned is ignored (A18).
func (w writer) arrive(ctx context.Context, station, trackingNumber string, at time.Time) ([]shared.Event, error) {
	h, err := w.Histories.Get(ctx, trackingNumber)
	hit, err := found(err)
	if err != nil {
		return nil, err
	}
	if !hit {
		return w.arriveNew(ctx, station, trackingNumber, at)
	}
	if h.Status() != history.StatusAtStation {
		return nil, nil
	}
	return w.retryWaiting(ctx, h, at)
}

func (w writer) arriveNew(ctx context.Context, station, trackingNumber string, at time.Time) ([]shared.Event, error) {
	refused, err := w.carrierAreaRefused(ctx, trackingNumber)
	if err != nil {
		return nil, err
	}
	if refused {
		w.areaMetrics().CarrierAreaSkipped(ctx)
		return nil, nil
	}
	stopKey, assignmentID, err := w.stopInfo(ctx, trackingNumber)
	if err != nil {
		return nil, err
	}
	id, events, err := w.place(ctx, station, trackingNumber, stopKey, at)
	if err != nil {
		return nil, err
	}
	h, hev, err := history.Arrive(trackingNumber, station, assignmentID, id != "", at, w.now())
	if err != nil {
		return nil, err
	}
	if err := w.Histories.Save(ctx, h); err != nil {
		return nil, err
	}
	if hev, err = w.waitSilently(ctx, station, trackingNumber, hev); err != nil {
		return nil, err
	}
	return append(events, hev...), nil
}

// retryWaiting inducts a waiting package when a wave takes it now; nothing is
// raised when none does (the package was already announced as deferred). A
// package whose area flipped to CARRIER_HANDOFF while it waited is refused
// like a new arrival and stays AT_STATION (ADR 0015).
func (w writer) retryWaiting(ctx context.Context, h *history.History, at time.Time) ([]shared.Event, error) {
	refused, err := w.carrierAreaRefused(ctx, h.TrackingNumber())
	if err != nil {
		return nil, err
	}
	if refused {
		w.areaMetrics().CarrierAreaSkipped(ctx)
		return nil, nil
	}
	stopKey, _, err := w.stopInfo(ctx, h.TrackingNumber())
	if err != nil {
		return nil, err
	}
	id, events, err := w.place(ctx, h.StationNodeID(), h.TrackingNumber(), stopKey, at)
	if err != nil || id == "" {
		return nil, err
	}
	if err := h.Place(); err != nil {
		return nil, err
	}
	if err := w.Histories.Save(ctx, h); err != nil {
		return nil, err
	}
	return events, nil
}

// applyLateHold applies a hold that only the label could match (ADR 0026): the
// package arrived before its LabelIssued, so a wave dated before the hold date
// may have taken it. While that wave is OPEN the package is withdrawn and
// placed again; after induction closes it stays. The caller holds the request
// lock, so no arrival is in flight.
func (w writer) applyLateHold(ctx context.Context, trackingNumber string) error {
	h, err := w.Histories.Get(ctx, trackingNumber)
	hit, err := found(err)
	// A waiting package needs nothing: every placement reads the hold.
	if err != nil || !hit || h.Status() != history.StatusInducted {
		return err
	}
	notBefore, err := w.notBefore(ctx, trackingNumber)
	if err != nil || notBefore == "" {
		return err
	}
	// Every OPEN wave of the station, in the one order of ADR 0022, before
	// reading which of them has the package.
	if err := w.Waves.LockOpen(ctx, h.StationNodeID(), time.Time{}); err != nil {
		return err
	}
	waves, err := w.Waves.List(ctx, repository.WaveFilter{StationNodeID: h.StationNodeID(), State: wave.StateOpen})
	if err != nil {
		return err
	}
	for _, wv := range waves {
		if wv.ServiceDate() < notBefore && wv.Has(trackingNumber) {
			return w.moveOut(ctx, wv, trackingNumber)
		}
	}
	return nil
}

// moveOut withdraws a package from the wave and places it again, under the
// stop key its label gives.
func (w writer) moveOut(ctx context.Context, wv *wave.DeliveryWave, trackingNumber string) error {
	events, err := wv.Withdraw(trackingNumber, w.now())
	if err != nil {
		return err
	}
	if err := w.Waves.Save(ctx, wv); err != nil {
		return err
	}
	stopKey, _, err := w.stopInfo(ctx, trackingNumber)
	if err != nil {
		return err
	}
	more, err := w.reinduct(ctx, wv.StationNodeID(), trackingNumber, stopKey)
	if err != nil {
		return err
	}
	return w.publish(ctx, append(events, more...))
}

// sweepWaiting inducts the packages that wait at the station (policy
// InductDeferredOnSchedule), oldest first, at most SweepLimit.
func (w writer) sweepWaiting(ctx context.Context, station string) ([]shared.Event, error) {
	// The station's OPEN waves (the new one included) in one ordered lock,
	// before the first placement (ADR 0022).
	if err := w.Waves.LockOpen(ctx, station, w.now()); err != nil {
		return nil, err
	}
	latest, err := w.latestServiceDate(ctx, station)
	if err != nil {
		return nil, err
	}
	waiting, err := w.Histories.ListWaiting(ctx, station, latest, SweepLimit)
	if err != nil {
		return nil, err
	}
	var events []shared.Event
	for _, h := range waiting {
		ev, err := w.retryWaiting(ctx, h, w.now())
		if err != nil {
			return nil, err
		}
		events = append(events, ev...)
	}
	return events, nil
}

// latestServiceDate is the last service date of the station's waves that can
// take a package now ("" when none can).
func (w writer) latestServiceDate(ctx context.Context, station string) (string, error) {
	waves, err := w.Waves.List(ctx, repository.WaveFilter{StationNodeID: station, State: wave.StateOpen, InductCutoffAfter: w.now()})
	if err != nil {
		return "", err
	}
	latest := ""
	for _, wv := range waves {
		latest = max(latest, wv.ServiceDate())
	}
	return latest, nil
}

// reinduct moves an inducted package whose wave can not run it (cancelled, or a
// dispatch leftover) onto the next eligible wave; with none it is unplaced and
// PackageInductionDeferred is raised (A10, A11, A19).
func (w writer) reinduct(ctx context.Context, station, trackingNumber, stopKey string) ([]shared.Event, error) {
	h, err := w.Histories.Get(ctx, trackingNumber)
	if err != nil {
		return nil, err
	}
	id, events, err := w.place(ctx, station, trackingNumber, stopKey, w.now())
	if err != nil || id != "" {
		return events, err
	}
	hev, err := h.Unplace(w.now())
	if err != nil {
		return nil, err
	}
	if err := w.Histories.Save(ctx, h); err != nil {
		return nil, err
	}
	return w.waitSilently(ctx, station, trackingNumber, hev)
}
