//go:build integration

package postgres_test

// The wave completion lock. Two writers finish the last
// two routes of one wave at the same time; the wave completes exactly once and
// never stays DISPATCHED with no open route.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// countBarrier holds every CountUncompleted answer (read, not returned) until both writers counted, or
// 1.5 s passed (a writer serialised behind a wave lock never arrives in time).
type countBarrier struct {
	ports.RouteRepository
	wg *sync.WaitGroup
}

func (b countBarrier) CountUncompleted(ctx context.Context, id wave.ID) (int, error) {
	n, err := b.RouteRepository.CountUncompleted(ctx, id)
	b.wg.Done()
	done := make(chan struct{})
	go func() { b.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(1500 * time.Millisecond):
	}
	return n, err
}

// twoRoutes: wave-1 DISPATCHED with route-1 (dsp-1: TRK-1) and route-2
// (dsp-2: TRK-2); route-1 OUT_FOR_DELIVERY, route-2 started when start2.
func twoRoutes(t *testing.T, start2 bool) usecases.Deps {
	t.Helper()
	d := lockGraphDeps(t)
	ctx := context.Background()
	w := seedWave(t, d, "wave-1", time.Hour, 5, true, ind{"TRK-1", "k-1"}, ind{"TRK-2", "k-2"})
	seedRoute(t, d, "route-1", "dsp-1", w, "TRK-1")
	seedRoute(t, d, "route-2", "dsp-2", w, "TRK-2")
	_, err := usecases.NewDispatchWave(d).Execute(ctx, "wave-1")
	must(t, err)
	_, err = usecases.NewStartRoute(d).Execute(ctx, "route-1")
	must(t, err)
	if start2 {
		_, err = usecases.NewStartRoute(d).Execute(ctx, "route-2")
		must(t, err)
	}
	return d
}

func barrierDeps(d usecases.Deps, wg *sync.WaitGroup) usecases.Deps {
	db := d
	db.Routes = countBarrier{RouteRepository: d.Routes, wg: wg}
	return db
}

func wantCompletedOnce(t *testing.T, d usecases.Deps, e1, e2 error) {
	t.Helper()
	if e1 != nil || e2 != nil {
		t.Fatalf("writers: %v | %v", e1, e2)
	}
	ctx := context.Background()
	_, err := usecases.NewReleaseRoutesOfInactivePartners(d).Execute(ctx, usecases.ReleaseBatch)
	must(t, err)
	wv, err := d.Waves.Get(ctx, "wave-1")
	must(t, err)
	open, err := d.Routes.CountUncompleted(ctx, "wave-1")
	must(t, err)
	if open != 0 || wv.State() != wave.StateCompleted {
		t.Fatalf("wave-1 = %s with %d open routes, want COMPLETED with 0", wv.State(), open)
	}
}

func both(f1, f2 func() error) (error, error) {
	c1, c2 := make(chan error, 1), make(chan error, 1)
	go func() { c1 <- f1() }()
	go func() { c2 <- f2() }()
	return <-c1, <-c2
}

// Two last-package DELIVERED attempts on the two last routes.
func TestCompletionTwoDeliveredLastRoutes(t *testing.T) {
	d := twoRoutes(t, true)
	wg := &sync.WaitGroup{}
	wg.Add(2)
	db := barrierDeps(d, wg)
	e1, e2 := both(
		func() error { return deliver(db, "route-1", "TRK-1", route.OutcomeDelivered) },
		func() error { return deliver(db, "route-2", "TRK-2", route.OutcomeDelivered) })
	wantCompletedOnce(t, d, e1, e2)
}

// A last-package DELIVERED attempt on route-1 and CloseRoute of route-2.
func TestCompletionDeliveredAndCloseRoute(t *testing.T) {
	d := twoRoutes(t, true)
	wg := &sync.WaitGroup{}
	wg.Add(2)
	db := barrierDeps(d, wg)
	e1, e2 := both(
		func() error { return deliver(db, "route-1", "TRK-1", route.OutcomeDelivered) },
		func() error { return closeRoute(db, "route-2") })
	wantCompletedOnce(t, d, e1, e2)
}

// CloseRoute of route-1 and a release of the PLANNED route-2 (dsp-2
// deactivated): the release may skip on the busy wave; the heal pass then
// releases it and completes the wave.
func TestCompletionCloseRouteAndRelease(t *testing.T) {
	d := twoRoutes(t, false)
	wg := &sync.WaitGroup{}
	wg.Add(2)
	db := barrierDeps(d, wg)
	e1, e2 := both(
		func() error { return closeRoute(db, "route-1") },
		func() error {
			_, _, err := usecases.NewDeactivatePartner(db).Deactivate(context.Background(), "dsp-2")
			return err
		})
	wantCompletedOnce(t, d, e1, e2)
}

// CloseRoute of route-1 and a last-package FAILED attempt on route-2.
func TestCompletionCloseRouteAndFailedLast(t *testing.T) {
	d := twoRoutes(t, true)
	wg := &sync.WaitGroup{}
	wg.Add(2)
	db := barrierDeps(d, wg)
	e1, e2 := both(
		func() error { return closeRoute(db, "route-1") },
		func() error { return deliver(db, "route-2", "TRK-2", route.OutcomeFailed) })
	wantCompletedOnce(t, d, e1, e2)
}
