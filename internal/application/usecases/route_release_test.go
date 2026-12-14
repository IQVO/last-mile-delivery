package usecases_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/history"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// plannedInClosedWave: wave-1 INDUCTION_CLOSED with route-1 PLANNED for dsp-1
// (TRK-1, TRK-2 at k-a; TRK-3) and an ACTIVE dsp-2 of the same station.
func plannedInClosedWave(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.station(t, "node-ds-01")
	e.wave(t, 2, 5)
	e.wave(t, 48, 5)
	e.partner(t, 2)
	e.partner(t, 2)
	e.label(t, "lb-1", "TRK-1", "k-a")
	e.label(t, "lb-2", "TRK-2", "k-a")
	e.arrive(t, "ev-1", "TRK-1", "TRK-2", "TRK-3")
	e.closeAndPlan(t, "wave-1", "dsp-1", stop(1, "TRK-1", "TRK-2"), stop(2, "TRK-3"))
	return e
}

func deactivate(t *testing.T, e *env, id string) usecases.ReleaseOutcome {
	t.Helper()
	p, out, err := usecases.NewDeactivatePartner(e.deps).Deactivate(context.Background(), partner.ID(id))
	noErr(t, err)
	if p.State != "INACTIVE" || p.DSPID != id {
		t.Fatalf("partner = %+v", p)
	}
	return out
}

func TestDeactivatePartnerReleasesAPlannedRouteBackToTheWavePool(t *testing.T) {
	e := plannedInClosedWave(t)
	before := len(e.eventNames())
	out := deactivate(t, e, "dsp-1")
	if !reflect.DeepEqual(out.Released, []route.ID{"route-1"}) || len(out.Skipped) != 0 || len(out.Untouched) != 0 {
		t.Fatalf("outcome = %+v", out)
	}
	if r := e.loadRoute(t, "route-1"); r.State() != route.StateReleased {
		t.Fatalf("route-1 = %s, want RELEASED", r.State())
	}
	if got := e.eventNames()[before:]; !reflect.DeepEqual(got, []string{"RouteReleased:route-1"}) {
		t.Fatalf("events = %v", got)
	}
	ev := e.store.Outbox().Events()[before].(route.RouteReleased)
	if ev.Reason != route.ReleasePartnerDeactivated || ev.DSPID != "dsp-1" || !reflect.DeepEqual(ev.TrackingNumbers, []string{"TRK-1", "TRK-2", "TRK-3"}) {
		t.Fatalf("RouteReleased = %+v", ev)
	}
	// The packages are back in the wave's planning pool: an ACTIVE partner
	// plans them again in the same wave.
	again := e.closeAndPlan(t, "wave-1", "dsp-2", stop(1, "TRK-1", "TRK-2"), stop(2, "TRK-3"))
	if again.State != "PLANNED" || again.DSPID != "dsp-2" {
		t.Fatalf("re-plan = %+v", again)
	}
	if _, ok := e.loadWave(t, "wave-2").Induction("TRK-1"); ok {
		t.Fatal("a released package of an INDUCTION_CLOSED wave stays in that wave")
	}
}

func TestDeactivatePartnerReinductsTheReleasedPackagesOfADispatchedWave(t *testing.T) {
	e := dispatchedRoute(t, true)
	before := len(e.eventNames())
	out := deactivate(t, e, "dsp-1")
	if !reflect.DeepEqual(out.Released, []route.ID{"route-1"}) {
		t.Fatalf("outcome = %+v", out)
	}
	if got := e.eventNames()[before]; got != "RouteReleased:route-1" {
		t.Fatalf("first event = %s, want RouteReleased", got)
	}
	for _, tn := range []string{"TRK-1", "TRK-2", "TRK-3"} {
		if _, ok := e.loadWave(t, "wave-2").Induction(tn); !ok {
			t.Fatalf("%s must be re-inducted onto the next wave", tn)
		}
		assertHistory(t, e, tn, history.StatusInducted, 0)
	}
	if got := e.loadWave(t, "wave-1").State(); got != wave.StateCompleted {
		t.Fatalf("wave-1 = %s, want COMPLETED: its only route is RELEASED", got)
	}
}

func TestDeactivatePartnerDefersAReleasedPackageNoWaveTakes(t *testing.T) {
	e := dispatchedRoute(t, false)
	deactivate(t, e, "dsp-1")
	for _, tn := range []string{"TRK-1", "TRK-2", "TRK-3"} {
		assertHistory(t, e, tn, history.StatusAtStation, 0)
	}
}

func TestDeactivatePartnerLeavesARouteOutForDeliveryUntouched(t *testing.T) {
	e := dispatchedRoute(t, true)
	e.start(t)
	before := len(e.eventNames())
	out := deactivate(t, e, "dsp-1")
	if !reflect.DeepEqual(out.Untouched, []route.ID{"route-1"}) || len(out.Released) != 0 {
		t.Fatalf("outcome = %+v", out)
	}
	if r := e.loadRoute(t, "route-1"); r.State() != route.StateOutForDelivery {
		t.Fatalf("route-1 = %s", r.State())
	}
	if got := e.eventNames()[before:]; len(got) != 0 {
		t.Fatalf("events = %v, want none", got)
	}
}

func TestDeactivatePartnerTwiceReleasesNothingMore(t *testing.T) {
	e := plannedInClosedWave(t)
	deactivate(t, e, "dsp-1")
	e.wantUnchanged(t, func() {
		_, _, err := usecases.NewDeactivatePartner(e.deps).Deactivate(context.Background(), "dsp-1")
		wantIs(t, err, shared.ErrIllegalTransition)
	})
}

func TestReleaseHealReleasesAPlannedRouteOfAnInactivePartner(t *testing.T) {
	e := plannedInClosedWave(t)
	deactivate(t, e, "dsp-1")
	heal := usecases.NewReleaseRoutesOfInactivePartners(e.deps)
	n, err := heal.Execute(context.Background(), 10)
	noErr(t, err)
	if n != 0 {
		t.Fatalf("heal released %d, want 0: the deactivation released every route", n)
	}
	// A PLANNED route of an INACTIVE partner the deactivation did not
	// release: a skipped row, a route beyond the batch, or a PlanRoute that
	// committed while the deactivation ran (its listing could not see it).
	// Simulate one by restoring a PLANNED route of the INACTIVE partner.
	r := e.loadRoute(t, "route-1")
	snap := r.Snapshot()
	snap.ID, snap.State, snap.Version = "route-9", route.StatePlanned, 1
	snap.Stops = []route.Stop{{No: 1, TrackingNumbers: []string{"TRK-3"}}}
	planned, err := route.Restore(snap)
	noErr(t, err)
	noErr(t, e.deps.Routes.Save(context.Background(), planned))
	n, err = heal.Execute(context.Background(), 10)
	noErr(t, err)
	if n != 1 || e.loadRoute(t, "route-9").State() != route.StateReleased {
		t.Fatalf("heal released %d, route-9 = %s", n, e.loadRoute(t, "route-9").State())
	}
	e.wantUnchanged(t, func() {
		n, err := heal.Execute(context.Background(), 10)
		noErr(t, err)
		if n != 0 {
			t.Fatalf("a second pass released %d", n)
		}
	})
}
