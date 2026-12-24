package usecases_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// storePlanned stores a PLANNED route of dsp-1 in waveID holding TRK-3,
// restored from route-1's snapshot (the only way to hold a PLANNED route of a
// partner that may be INACTIVE already).
func storePlanned(t *testing.T, e *env, id route.ID, waveID wave.ID) {
	t.Helper()
	snap := e.loadRoute(t, "route-1").Snapshot()
	snap.ID, snap.WaveID, snap.State, snap.Version, snap.Attempts = id, waveID, route.StatePlanned, 1, nil
	snap.Stops = []route.Stop{{No: 1, TrackingNumbers: []string{"TRK-3"}}}
	r, err := route.Restore(snap)
	noErr(t, err)
	noErr(t, e.deps.Routes.Save(context.Background(), r))
}

// A release in a DISPATCHED wave with no later wave publishes, in the same
// unit of work, the PackageInductionDeferred of every package it re-inducts.
func TestReleaseInADispatchedWavePublishesTheDeferrals(t *testing.T) {
	e := dispatchedRoute(t, false)
	before := len(e.eventNames())
	deactivate(t, e, "dsp-1")
	want := []string{"RouteReleased:route-1", "PackageInductionDeferred:TRK-1", "PackageInductionDeferred:TRK-2", "PackageInductionDeferred:TRK-3"}
	if got := e.eventNames()[before:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// A deactivation releases at most ReleaseBatch routes; the heal pass takes the
// rest.
func TestDeactivationReleasesAtMostTheBatch(t *testing.T) {
	e := plannedInClosedWave(t)
	for i := 0; i < usecases.ReleaseBatch; i++ {
		storePlanned(t, e, route.ID(fmt.Sprintf("route-x%03d", i)), "wave-1")
	}
	out := deactivate(t, e, "dsp-1")
	if len(out.Released) != usecases.ReleaseBatch {
		t.Fatalf("released %d, want exactly %d", len(out.Released), usecases.ReleaseBatch)
	}
	n, err := usecases.NewReleaseRoutesOfInactivePartners(e.deps).Execute(context.Background(), usecases.ReleaseBatch)
	noErr(t, err)
	if n != 1 {
		t.Fatalf("heal released %d, want the 1 left over", n)
	}
}

// A route that fails on every pass (its wave is gone) neither starves the
// routes after it nor is forgotten: the cursor moves past it on a full page and
// wraps to the start on a short one; the failure is returned.
func TestHealRotatesPastAFailingRouteAndWraps(t *testing.T) {
	e := plannedInClosedWave(t)
	deactivate(t, e, "dsp-1")
	storePlanned(t, e, "route-0", "wave-gone")
	storePlanned(t, e, "route-9", "wave-1")
	heal := usecases.NewReleaseRoutesOfInactivePartners(e.deps)
	ctx := context.Background()
	if n, err := heal.Execute(ctx, 1); err == nil || n != 0 {
		t.Fatalf("pass 1 = %d, %v, want 0 and route-0's failure", n, err)
	}
	if n, err := heal.Execute(ctx, 1); err != nil || n != 1 || e.loadRoute(t, "route-9").State() != route.StateReleased {
		t.Fatalf("pass 2 = %d, %v, want route-9 released past the failing route-0", n, err)
	}
	if n, err := heal.Execute(ctx, 1); err != nil || n != 0 {
		t.Fatalf("pass 3 = %d, %v, want an empty page", n, err)
	}
	if _, err := heal.Execute(ctx, 1); err == nil {
		t.Fatal("pass 4 must wrap to the start and try route-0 again")
	}
}

// staleList answers the PLANNED listing with route-1 although it already left:
// the listing ran before StartRoute committed, the lock after.
type staleList struct{ ports.RouteRepository }

func (s staleList) ListOfPartner(ctx context.Context, dsp partner.ID, state route.State, limit int) ([]route.ID, error) {
	if state == route.StatePlanned {
		return []route.ID{"route-1"}, nil
	}
	return s.RouteRepository.ListOfPartner(ctx, dsp, state, limit)
}

// A route listed PLANNED that is OUT_FOR_DELIVERY once locked is left alone:
// the deactivation succeeds and releases nothing.
func TestARouteStartedBetweenListAndLockIsNotReleased(t *testing.T) {
	e := dispatchedRoute(t, true)
	e.start(t)
	d := e.deps
	d.Routes = staleList{e.deps.Routes}
	p, out, err := usecases.NewDeactivatePartner(d).Deactivate(context.Background(), "dsp-1")
	noErr(t, err)
	if p.State != "INACTIVE" || len(out.Released) != 0 || len(out.Skipped) != 0 {
		t.Fatalf("partner %s, outcome %+v, want INACTIVE and nothing released", p.State, out)
	}
	if r := e.loadRoute(t, "route-1"); r.State() != route.StateOutForDelivery {
		t.Fatalf("route-1 = %s", r.State())
	}
}
