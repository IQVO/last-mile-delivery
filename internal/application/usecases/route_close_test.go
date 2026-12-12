package usecases_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/deliverypoint"
	"github.com/claudioed/last-mile-delivery/internal/domain/history"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

var closedAt = t0.Add(10 * time.Hour)

func (e *env) closeRoute(id, reason string) (usecases.CloseRouteCommand, error) {
	cmd := usecases.CloseRouteCommand{RouteID: route.ID(id), ClosedAt: closedAt, Reason: reason}
	_, err := usecases.NewCloseRoute(e.deps).Execute(context.Background(), cmd)
	return cmd, err
}

func assertHistory(t *testing.T, e *env, tn string, status history.Status, failed int) {
	t.Helper()
	h, err := e.deps.Histories.Get(context.Background(), tn)
	noErr(t, err)
	if h.Status() != status || h.FailedAttempts() != failed {
		t.Fatalf("history of %s = %s/%d, want %s/%d", tn, h.Status(), h.FailedAttempts(), status, failed)
	}
}

func TestCloseRouteReinductsTheSkippedPackagesWithoutAFailureAndCompletesTheWave(t *testing.T) {
	e := dispatchedRoute(t, true)
	e.start(t)
	_, err := e.attempt("TRK-1", route.OutcomeDelivered, "", t0.Add(8*time.Hour))
	noErr(t, err)
	before := len(e.eventNames())
	pointBefore, err := e.deps.DeliveryPoints.Get(context.Background(), "k-a")
	noErr(t, err)
	v, err := usecases.NewCloseRoute(e.deps).Execute(context.Background(), usecases.CloseRouteCommand{RouteID: "route-1", ClosedAt: closedAt, Reason: "van breakdown"})
	noErr(t, err)
	if v.State != "CLOSED" || len(v.Attempts) != 1 || v.Attempts[0].TrackingNumber != "TRK-1" {
		t.Fatalf("view = %+v (the view lists the recorded attempts only)", v)
	}
	if r := e.loadRoute(t, "route-1"); r.State() != route.StateClosed || !reflect.DeepEqual(r.NotAttempted(), []string{"TRK-2", "TRK-3"}) {
		t.Fatalf("route = %+v", r.Snapshot())
	}
	for _, tn := range []string{"TRK-2", "TRK-3"} {
		if _, ok := e.loadWave(t, "wave-2").Induction(tn); !ok {
			t.Fatalf("%s must be re-inducted onto the next wave", tn)
		}
		assertHistory(t, e, tn, history.StatusInducted, 0)
	}
	assertNoPointObservation(t, e, pointBefore)
	if got := e.loadWave(t, "wave-1").State(); got != wave.StateCompleted {
		t.Fatalf("wave-1 = %s, want COMPLETED once its only route is CLOSED", got)
	}
	want := []string{
		"PackageNotAttempted:route-1", "PackageNotAttempted:route-1",
		"DeliveryWaveCapacityChanged:wave-2", "DeliveryWaveCapacityChanged:wave-2",
	}
	if got := e.eventNames()[before:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	for _, ev := range e.store.Outbox().Events() {
		if a, ok := ev.(route.DeliveryAttempted); ok && a.Outcome == route.OutcomeNotAttempted {
			t.Fatal("NOT_ATTEMPTED never reaches DeliveryAttempted")
		}
	}
}

// assertNoPointObservation fails unless the close left the delivery points
// as they were: k-a keeps only TRK-1's delivery, pkg:TRK-3 has no profile.
func assertNoPointObservation(t *testing.T, e *env, before *deliverypoint.Profile) {
	t.Helper()
	point, err := e.deps.DeliveryPoints.Get(context.Background(), "k-a")
	noErr(t, err)
	if point.Attempts() != 1 || point.OpenStrikes() != 0 || !reflect.DeepEqual(point.Snapshot(), before.Snapshot()) {
		t.Fatalf("a skipped package is no attempt at its delivery point: %+v", point.Snapshot())
	}
	if _, err := e.deps.DeliveryPoints.Get(context.Background(), "pkg:TRK-3"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a point with only a skipped package has no profile: %v", err)
	}
}

func TestCloseRouteDefersASkippedPackageNoWaveTakes(t *testing.T) {
	e := dispatchedRoute(t, false)
	e.start(t)
	before := len(e.eventNames())
	_, err := e.closeRoute("route-1", "end of shift")
	noErr(t, err)
	for _, tn := range []string{"TRK-1", "TRK-2", "TRK-3"} {
		assertHistory(t, e, tn, history.StatusAtStation, 0)
	}
	want := []string{
		"PackageNotAttempted:route-1", "PackageNotAttempted:route-1", "PackageNotAttempted:route-1",
		"PackageInductionDeferred:TRK-1", "PackageInductionDeferred:TRK-2", "PackageInductionDeferred:TRK-3",
	}
	if got := e.eventNames()[before:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	if got := e.loadWave(t, "wave-1").State(); got != wave.StateCompleted {
		t.Fatalf("wave-1 = %s, want COMPLETED", got)
	}
}

func TestCloseRouteKeepsTheWaveOpenWhileAnotherRouteRuns(t *testing.T) {
	e := newEnv(t)
	e.station(t, "node-ds-01")
	e.wave(t, 2, 5)
	e.partner(t, 2)
	e.arrive(t, "ev-1", "TRK-1", "TRK-2")
	e.closeAndPlan(t, "wave-1", "dsp-1", stop(1, "TRK-1"))
	e.closeAndPlan(t, "wave-1", "dsp-1", stop(1, "TRK-2"))
	_, err := usecases.NewDispatchWave(e.deps).Execute(context.Background(), "wave-1")
	noErr(t, err)
	e.start(t)
	_, err = e.closeRoute("route-1", "end of shift")
	noErr(t, err)
	if got := e.loadWave(t, "wave-1").State(); got != wave.StateDispatched {
		t.Fatalf("wave-1 = %s, want DISPATCHED while route-2 is not done", got)
	}
}

func TestCloseRouteRefusalsChangeNothing(t *testing.T) {
	cases := []struct {
		name   string
		id     string
		reason string
		start  bool
		target error
	}{
		{"unknown route", "route-9", "r", true, ports.ErrNotFound},
		{"route not started", "route-1", "r", false, shared.ErrIllegalTransition},
		{"no reason", "route-1", "", true, shared.ErrValidation},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := dispatchedRoute(t, true)
			if c.start {
				e.start(t)
			}
			e.wantUnchanged(t, func() {
				_, err := e.closeRoute(c.id, c.reason)
				wantIs(t, err, c.target)
			})
		})
	}
}

func TestCloseRouteTwiceIsAnIllegalTransition(t *testing.T) {
	e := dispatchedRoute(t, true)
	e.start(t)
	_, err := e.closeRoute("route-1", "end of shift")
	noErr(t, err)
	e.wantUnchanged(t, func() {
		_, err := e.closeRoute("route-1", "end of shift")
		wantIs(t, err, shared.ErrIllegalTransition)
	})
}
