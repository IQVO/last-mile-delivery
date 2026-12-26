package usecases

import (
	"context"
	"fmt"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// ScheduleWaveCommand is the input of ScheduleWave.
type ScheduleWaveCommand struct {
	StationNodeID  string
	ServiceDate    string
	InductCutoffAt time.Time
	WindowStart    time.Time
	WindowEnd      time.Time
	StopCapacity   int
}

// ScheduleWave schedules an OPEN wave and inducts the packages that wait at the
// station into the waves that now take them.
type ScheduleWave struct{ writer }

// NewScheduleWave builds the use case.
func NewScheduleWave(d Deps) *ScheduleWave { return &ScheduleWave{writer{d}} }

// Execute checks the station (ErrUnknownStation), schedules the wave, saves it
// with DeliveryWaveScheduled and runs the InductDeferredOnSchedule policy.
func (uc *ScheduleWave) Execute(ctx context.Context, cmd ScheduleWaveCommand) (views.Wave, error) {
	return transact(ctx, uc.UoW, func(ctx context.Context) (views.Wave, error) {
		if err := uc.requireStation(ctx, cmd.StationNodeID); err != nil {
			return views.Wave{}, err
		}
		w, events, err := wave.Schedule(wave.NewWave{
			ID: uc.IDs.NewWaveID(), StationNodeID: cmd.StationNodeID, ServiceDate: cmd.ServiceDate,
			InductCutoffAt: cmd.InductCutoffAt, WindowStart: cmd.WindowStart, WindowEnd: cmd.WindowEnd, StopCapacity: cmd.StopCapacity,
		}, uc.now())
		if err != nil {
			return views.Wave{}, err
		}
		if err := uc.Waves.Save(ctx, w); err != nil {
			return views.Wave{}, err
		}
		swept, err := uc.sweepWaiting(ctx, cmd.StationNodeID)
		if err != nil {
			return views.Wave{}, err
		}
		if err := uc.publish(ctx, append(events, swept...)); err != nil {
			return views.Wave{}, err
		}
		// The sweep may have inducted into the new wave: return it as saved.
		saved, err := uc.Waves.Get(ctx, w.ID())
		if err != nil {
			return views.Wave{}, err
		}
		return views.WaveFrom(saved), nil
	})
}

// mutate loads a wave, applies one command and saves it with its events.
func (w writer) mutateWave(ctx context.Context, id wave.ID, apply func(*wave.DeliveryWave) ([]shared.Event, error)) (*wave.DeliveryWave, error) {
	wv, err := w.Waves.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	events, err := apply(wv)
	if err != nil {
		return nil, err
	}
	if err := w.Waves.Save(ctx, wv); err != nil {
		return nil, err
	}
	return wv, w.publish(ctx, events)
}

// CloseInduction closes induction of an OPEN wave.
type CloseInduction struct{ writer }

// NewCloseInduction builds the use case.
func NewCloseInduction(d Deps) *CloseInduction { return &CloseInduction{writer{d}} }

// Execute moves the wave OPEN to INDUCTION_CLOSED.
func (uc *CloseInduction) Execute(ctx context.Context, id wave.ID) (views.Wave, error) {
	return transact(ctx, uc.UoW, func(ctx context.Context) (views.Wave, error) {
		wv, err := uc.mutateWave(ctx, id, func(w *wave.DeliveryWave) ([]shared.Event, error) { return nil, w.CloseInduction() })
		if err != nil {
			return views.Wave{}, err
		}
		return views.WaveFrom(wv), nil
	})
}

// DispatchWave dispatches an INDUCTION_CLOSED wave.
type DispatchWave struct{ writer }

// NewDispatchWave builds the use case.
func NewDispatchWave(d Deps) *DispatchWave { return &DispatchWave{writer{d}} }

// Execute dispatches the wave, re-inducts the packages no route holds (A11) and
// completes the wave when it has no route left to run (A9).
func (uc *DispatchWave) Execute(ctx context.Context, id wave.ID) (views.Wave, error) {
	return transact(ctx, uc.UoW, func(ctx context.Context) (views.Wave, error) {
		wv, err := uc.mutateWave(ctx, id, func(w *wave.DeliveryWave) ([]shared.Event, error) { return nil, w.Dispatch() })
		if err != nil {
			return views.Wave{}, err
		}
		if err := uc.reinductLeftovers(ctx, wv); err != nil {
			return views.Wave{}, err
		}
		done, err := uc.completeWaveIfDone(ctx, wv.ID())
		if err != nil {
			return views.Wave{}, err
		}
		return views.WaveFrom(done), nil
	})
}

// reinductLeftovers moves the packages inducted in the wave that no route of it
// holds onto the next wave.
func (w writer) reinductLeftovers(ctx context.Context, wv *wave.DeliveryWave) error {
	// Next waves in one ordered lock, before the first placement (ADR 0022).
	if err := w.Waves.LockOpen(ctx, wv.StationNodeID(), w.now()); err != nil {
		return err
	}
	routed, err := w.Routes.PackagesInWave(ctx, wv.ID())
	if err != nil {
		return err
	}
	held := make(map[string]bool, len(routed))
	for _, tn := range routed {
		held[tn] = true
	}
	for _, in := range wv.Inductions() {
		if held[in.TrackingNumber] {
			continue
		}
		events, err := w.reinduct(ctx, wv.StationNodeID(), in.TrackingNumber, in.StopKey)
		if err != nil {
			return err
		}
		if err := w.publish(ctx, events); err != nil {
			return err
		}
	}
	return nil
}

// refuseInactivePartner refuses to start a route whose partner is INACTIVE
// (route.ErrPartnerInactive, 409 partner-inactive): a deactivated partner
// starts no route. Such a PLANNED route exists only between a PlanRoute that
// committed concurrently with the deactivation and the heal pass that
// releases it (ADR 0022).
func (w writer) refuseInactivePartner(ctx context.Context, r *route.Route) error {
	if r.DSPID() == "" { // UNASSIGNED or UNCOVERED
		return nil // no partner to check: Start answers illegal-transition (ADR 0025)
	}
	p, err := w.Partners.Get(ctx, r.DSPID())
	if err != nil {
		return err
	}
	if p.State() != partner.StateActive {
		return fmt.Errorf("%w: StartRoute of route %s needs partner %s ACTIVE but it is %s", route.ErrPartnerInactive, r.ID(), p.ID(), p.State())
	}
	return nil
}

// lockOwnAndNextOpen locks, in one ordered statement, the station's OPEN
// waves from the given wave's cutoff on (the wave itself included while it
// is OPEN) and every one a placement can pick now.
func (w writer) lockOwnAndNextOpen(ctx context.Context, id wave.ID) error {
	wv, err := w.Waves.Get(ctx, id)
	if err != nil {
		return err
	}
	after := w.now()
	if own := wv.InductCutoffAt().Add(-time.Nanosecond); own.Before(after) {
		after = own
	}
	return w.Waves.LockOpen(ctx, wv.StationNodeID(), after)
}

// lockedRoute loads a route with its wave for a writer that may complete the
// wave or re-induct onto a next wave. Lock order (ADR 0022): the route's own
// wave row first (waiting), and only then the route, read again after the
// lock so the writer never acts on a route another writer changed while it
// waited.
func (w writer) lockedRoute(ctx context.Context, id route.ID) (*route.Route, *wave.DeliveryWave, error) {
	r, err := w.Routes.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if err := w.Waves.Lock(ctx, r.WaveID()); err != nil {
		return nil, nil, err
	}
	wv, err := w.Waves.Get(ctx, r.WaveID())
	if err != nil {
		return nil, nil, err
	}
	r, err = w.Routes.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return r, wv, nil
}

// completeWaveIfDone completes a DISPATCHED wave when every route of it is
// COMPLETED (policy CompleteWaveOnLastRoute, A9); otherwise it returns the wave
// as stored. It takes the wave row lock before it counts the open routes, so
// two writers finishing the last two routes of the wave (a DELIVERED or
// COLLECTED last attempt on each, or one of those and a CloseRoute) can not
// each see the other's route still open and leave the wave DISPATCHED
// (ADR 0022).
func (w writer) completeWaveIfDone(ctx context.Context, id wave.ID) (*wave.DeliveryWave, error) {
	if err := w.Waves.Lock(ctx, id); err != nil {
		return nil, err
	}
	wv, err := w.Waves.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	open, err := w.Routes.CountUncompleted(ctx, id)
	if err != nil || open > 0 || wv.State() != wave.StateDispatched {
		return wv, err
	}
	if err := wv.Complete(); err != nil {
		return nil, err
	}
	return wv, w.Waves.Save(ctx, wv)
}

// DeclareWaveCostCommand is the input of DeclareWaveCost.
type DeclareWaveCostCommand struct {
	WaveID           wave.ID
	CostPerStopCents int64
}

// DeclareWaveCost records the planner's declared marginal cost of one stop on
// the wave (ADR 0011, roadmap F7) and publishes WaveCostDeclared.
type DeclareWaveCost struct{ writer }

// NewDeclareWaveCost builds the use case.
func NewDeclareWaveCost(d Deps) *DeclareWaveCost { return &DeclareWaveCost{writer{d}} }

// Execute declares the cost on a wave that still runs and returns the wave.
func (uc *DeclareWaveCost) Execute(ctx context.Context, cmd DeclareWaveCostCommand) (views.Wave, error) {
	return transact(ctx, uc.UoW, func(ctx context.Context) (views.Wave, error) {
		wv, err := uc.mutateWave(ctx, cmd.WaveID, func(w *wave.DeliveryWave) ([]shared.Event, error) {
			return w.DeclareCost(cmd.CostPerStopCents, uc.now())
		})
		if err != nil {
			return views.Wave{}, err
		}
		return views.WaveFrom(wv), nil
	})
}

// DeclareWaveEmissionCommand is the input of DeclareWaveEmission.
type DeclareWaveEmissionCommand struct {
	WaveID       wave.ID
	GCo2ePerStop int64
}

// DeclareWaveEmission records the planner's declared marginal greenhouse
// emission of one stop on the wave (ADR 0016, roadmap C9) and publishes
// WaveEmissionDeclared.
type DeclareWaveEmission struct{ writer }

// NewDeclareWaveEmission builds the use case.
func NewDeclareWaveEmission(d Deps) *DeclareWaveEmission { return &DeclareWaveEmission{writer{d}} }

// Execute declares the emission on a wave that still runs and returns the wave.
func (uc *DeclareWaveEmission) Execute(ctx context.Context, cmd DeclareWaveEmissionCommand) (views.Wave, error) {
	return transact(ctx, uc.UoW, func(ctx context.Context) (views.Wave, error) {
		wv, err := uc.mutateWave(ctx, cmd.WaveID, func(w *wave.DeliveryWave) ([]shared.Event, error) {
			return w.DeclareEmission(cmd.GCo2ePerStop, uc.now())
		})
		if err != nil {
			return views.Wave{}, err
		}
		return views.WaveFrom(wv), nil
	})
}

// CancelWaveCommand is the input of CancelWave.
type CancelWaveCommand struct {
	WaveID wave.ID
	Reason string
}

// CancelWave cancels an OPEN wave and re-inducts its packages.
type CancelWave struct{ writer }

// NewCancelWave builds the use case.
func NewCancelWave(d Deps) *CancelWave { return &CancelWave{writer{d}} }

// Execute cancels the wave (DeliveryWaveCancelled) and moves every package it
// holds onto the next eligible wave (G17); a package no wave takes is deferred.
func (uc *CancelWave) Execute(ctx context.Context, cmd CancelWaveCommand) (views.Wave, error) {
	return transact(ctx, uc.UoW, func(ctx context.Context) (views.Wave, error) {
		// Its own OPEN wave and the next ones in one ordered lock, before
		// the cancel writes anything (ADR 0022).
		if err := uc.lockOwnAndNextOpen(ctx, cmd.WaveID); err != nil {
			return views.Wave{}, err
		}
		wv, err := uc.mutateWave(ctx, cmd.WaveID, func(w *wave.DeliveryWave) ([]shared.Event, error) {
			return w.Cancel(cmd.Reason, uc.now())
		})
		if err != nil {
			return views.Wave{}, err
		}
		for _, in := range wv.Inductions() {
			events, err := uc.reinduct(ctx, wv.StationNodeID(), in.TrackingNumber, in.StopKey)
			if err != nil {
				return views.Wave{}, err
			}
			if err := uc.publish(ctx, events); err != nil {
				return views.Wave{}, err
			}
		}
		return views.WaveFrom(wv), nil
	})
}
