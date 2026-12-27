//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
)

// shiftedClock is the system clock moved into the past, so an offer made with it
// is already expired for the real one.
type shiftedClock struct{ at time.Time }

func (c shiftedClock) Now() time.Time { return c.at }

// unassignedRoute stores wave-1 (INDUCTION_CLOSED, TRK-1 and TRK-2), the next
// wave-2, dsp-1's route-1 (TRK-1) and the UNASSIGNED route-2 (TRK-2).
func unassignedRoute(t *testing.T) usecases.Deps {
	t.Helper()
	ctx := context.Background()
	d := lockGraphDeps(t)
	w := seedWave(t, d, "wave-1", time.Hour, 5, true, ind{"TRK-1", "k-1"}, ind{"TRK-2", "k-2"})
	seedWave(t, d, "wave-2", 20*time.Hour, 5, false)
	seedRoute(t, d, "route-1", "dsp-1", w, "TRK-1")
	wv, err := d.Waves.Get(ctx, "wave-1")
	must(t, err)
	r, err := route.PlanUnassigned("route-2", []route.Stop{{No: 1, TrackingNumbers: []string{"TRK-2"}}}, route.Planning{Wave: wv, Routed: map[string]bool{"TRK-1": true}})
	must(t, err)
	must(t, d.Routes.Save(ctx, r))
	return d
}

func wantState(t *testing.T, d usecases.Deps, id route.ID, want route.State) {
	t.Helper()
	got, err := d.Routes.Get(context.Background(), id)
	must(t, err)
	if got.State() != want {
		t.Fatalf("%s = %s, want %s", id, got.State(), want)
	}
}

// expiredOffer offers route-2 to dsp-1 with an offer that is past its deadline
// for the sweep and still answerable on the answerer's clock.
func expiredOffer(t *testing.T) (sweeper, answerer usecases.Deps, offer route.OfferID) {
	t.Helper()
	d := unassignedRoute(t)
	answerer = d
	answerer.Clock = shiftedClock{time.Now().Add(-2 * time.Minute)}
	v, err := usecases.NewOfferRoute(answerer).Execute(context.Background(),
		usecases.OfferRouteCommand{RouteID: "route-2", Ranked: []partner.ID{"dsp-1"}, TTL: time.Minute})
	must(t, err)
	return d, answerer, route.OfferID(v.Offers[0].OfferID)
}

// The sweep never waits: while another writer holds the wave or the route row
// (an accept, a DispatchWave, a CloseRoute) the pass leaves the route alone and
// the next one takes it.
func TestOfferSweepSkipsHeldRows(t *testing.T) {
	for name, lock := range map[string]func(context.Context, usecases.Deps) error{
		"route row": func(ctx context.Context, d usecases.Deps) error {
			_, err := d.Routes.TryLock(ctx, "route-2")
			return err
		},
		"wave row": func(ctx context.Context, d usecases.Deps) error { return d.Waves.Lock(ctx, "wave-1") },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			d := unassignedRoute(t)
			wv, err := d.Waves.Get(ctx, "wave-1")
			must(t, err)
			d.Clock = shiftedClock{wv.WindowEnd()}
			sweep := usecases.NewExpireRouteOffers(d)
			must(t, d.UoW.Do(ctx, func(held context.Context) error {
				must(t, lock(held, d))
				start := time.Now()
				// ctx, not held: the sweep runs in its own transaction.
				if n, err := sweep.Execute(ctx, usecases.ExpiryBatch); err != nil || n != 0 || time.Since(start) >= time.Second {
					t.Fatalf("sweep with a held row: %d, %v", n, err)
				}
				return nil
			}))
			if n, err := sweep.Execute(ctx, usecases.ExpiryBatch); err != nil || n != 1 {
				t.Fatalf("next pass: %d, %v, want 1", n, err)
			}
			wantState(t, d, "route-2", route.StateUncovered)
		})
	}
}

// The sweep against an accept, a DispatchWave and a CloseRoute, started
// together: no deadlock, and the route ends in exactly one terminal answer.
func TestOfferSweepRaces(t *testing.T) {
	ctx := context.Background()
	for range 5 {
		sweeper, answerer, offer := expiredOffer(t)
		start := make(chan struct{})
		run := func(fn func() error) chan error {
			out := make(chan error, 1)
			go func() { <-start; out <- fn() }()
			return out
		}
		swept := run(func() error {
			_, err := usecases.NewExpireRouteOffers(sweeper).Execute(ctx, usecases.ExpiryBatch)
			return err
		})
		accepted := run(func() error {
			_, err := usecases.NewAcceptOffer(answerer).Execute(ctx, "route-2", offer)
			return err
		})
		dispatched := run(func() error {
			_, err := usecases.NewDispatchWave(answerer).Execute(ctx, "wave-1")
			return err
		})
		closed := run(func() error { return closeRoute(answerer, "route-2") })
		close(start)
		se, ae, de, ce := <-swept, <-accepted, <-dispatched, <-closed
		if isDeadlock(se) || isDeadlock(ae) || isDeadlock(de) || isDeadlock(ce) {
			t.Fatalf("40P01: sweep=%v accept=%v dispatch=%v close=%v", se, ae, de, ce)
		}
		if se != nil || de != nil {
			t.Fatalf("sweep=%v dispatch=%v", se, de)
		}
		// A sweep that found a row held leaves the route to the next pass.
		_, err := usecases.NewExpireRouteOffers(sweeper).Execute(ctx, usecases.ExpiryBatch)
		must(t, err)
		want := route.StateUncovered
		if ae == nil {
			want = route.StatePlanned
		}
		wantState(t, sweeper, "route-2", want)
	}
}
