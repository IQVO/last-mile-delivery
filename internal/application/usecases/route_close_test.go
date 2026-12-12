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

// failingOutbox refuses every append, so the unit of work of a use case
// fails after its aggregates were changed in memory.
type failingOutbox struct{ ports.EventOutbox }

func (failingOutbox) Append(context.Context, ...shared.Event) error {
	return errors.New("outbox unavailable")
}

// routesConflictingOnceOnClose answers ErrConcurrentUpdate to the first Save
// of a CLOSED route, as a concurrent writer of the same route would.
type routesConflictingOnceOnClose struct {
	ports.RouteRepository
	saves *int
}

func (r routesConflictingOnceOnClose) Save(ctx context.Context, rt *route.Route) error {
	*r.saves++
	if *r.saves == 1 && rt.State() == route.StateClosed {
		return ports.ErrConcurrentUpdate
	}
	return r.RouteRepository.Save(ctx, rt)
}

// CloseRoute re-inducts several packages and closes the route in one unit of
// work: when the outbox append fails, nothing of it is kept.
func TestCloseRouteIsAllOrNothingWhenTheOutboxFails(t *testing.T) {
	e := dispatchedRoute(t, true)
	e.start(t)
	_, err := e.attempt("TRK-1", route.OutcomeDelivered, "", t0.Add(8*time.Hour))
	noErr(t, err)
	d := e.deps
	d.Outbox = failingOutbox{d.Outbox}
	_, err = usecases.NewCloseRoute(d).Execute(context.Background(),
		usecases.CloseRouteCommand{RouteID: "route-1", ClosedAt: closedAt, Reason: "van breakdown"})
	if err == nil {
		t.Fatal("CloseRoute succeeded although the outbox failed")
	}
	if r := e.loadRoute(t, "route-1"); r.State() != route.StateOutForDelivery {
		t.Fatalf("route = %s, want OUT_FOR_DELIVERY after a failed close", r.State())
	}
	for _, tn := range []string{"TRK-2", "TRK-3"} {
		if _, ok := e.loadWave(t, "wave-2").Induction(tn); ok {
			t.Fatalf("%s re-inducted onto wave-2 although the close failed", tn)
		}
		assertHistory(t, e, tn, history.StatusInducted, 0)
	}
	if got := e.loadWave(t, "wave-1").State(); got != wave.StateDispatched {
		t.Fatalf("wave-1 = %s, want DISPATCHED", got)
	}
}

// A concurrent update of the route makes CloseRoute re-run its whole unit of
// work once: the events are published once and no package is inducted twice.
func TestCloseRouteRetriesAConcurrentUpdateOnceWithoutDuplicates(t *testing.T) {
	e := dispatchedRoute(t, true)
	e.start(t)
	_, err := e.attempt("TRK-1", route.OutcomeDelivered, "", t0.Add(8*time.Hour))
	noErr(t, err)
	before := len(e.eventNames())
	saves := 0
	d := e.deps
	d.Routes = routesConflictingOnceOnClose{d.Routes, &saves}
	_, err = usecases.NewCloseRoute(d).Execute(context.Background(),
		usecases.CloseRouteCommand{RouteID: "route-1", ClosedAt: closedAt, Reason: "van breakdown"})
	noErr(t, err)
	if got := e.eventNames()[before:]; len(got) != 4 {
		t.Fatalf("events after a retried close = %v, want 2 PackageNotAttempted and 2 capacity changes, once", got)
	}
	if got := e.loadWave(t, "wave-2").AssignedStops(); got != 2 {
		t.Fatalf("wave-2 stops = %d, want 2 (no double induction on the retry)", got)
	}
	if r := e.loadRoute(t, "route-1"); r.State() != route.StateClosed {
		t.Fatalf("route = %s, want CLOSED", r.State())
	}
}
