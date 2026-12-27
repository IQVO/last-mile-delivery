//go:build integration

package postgres_test

// Lock-order regression tests of the wave, route and history rows (ADR 0022).

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/postgres"
	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/system"
	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/history"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
	"github.com/claudioed/last-mile-delivery/internal/testing/pgtest"
)

// lockGraphDeps: full deps, no lock_timeout (a waiting lock only ends by commit or
// by Postgres's deadlock detector, deadlock_timeout 1s by default).
func lockGraphDeps(t *testing.T) usecases.Deps {
	t.Helper()
	url := pgtest.URL(t)
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	pool, err := postgres.NewPool(context.Background(), url+sep+"options=-c%20lock_timeout%3D8s")
	must(t, err)
	t.Cleanup(pool.Close)
	return usecases.Deps{
		Waves: postgres.NewWaveRepository(pool), Routes: postgres.NewRouteRepository(pool), Partners: postgres.NewPartnerRepository(pool),
		Histories: postgres.NewHistoryRepository(pool), DeliveryPoints: postgres.NewDeliveryPointRepository(pool),
		Stations: postgres.NewStationRepository(pool), ServiceAreas: postgres.NewServiceAreaRepository(pool),
		PackageStops: postgres.NewPackageStopRepository(pool), Inbound: postgres.NewInboundPackageRepository(pool), Holds: postgres.NewHoldRepository(pool),
		Inbox: postgres.NewInbox(pool), Outbox: postgres.NewOutbox(pool, &stubEncoder{}), UoW: postgres.NewUnitOfWork(pool),
		Clock: system.Clock{}, IDs: system.IDs{},
	}
}

type ind struct{ tn, stop string }

// seedWave stores a wave of node-ds-01 with real-time cutoff now+cutoff, the
// given inductions and an AT_STATION-free INDUCTED history per package; closed
// moves it to INDUCTION_CLOSED.
func seedWave(t *testing.T, d usecases.Deps, id wave.ID, cutoff time.Duration, capacity int, closed bool, ins ...ind) *wave.DeliveryWave {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	c := now.Add(cutoff)
	w, _, err := wave.Schedule(wave.NewWave{ID: id, StationNodeID: "node-ds-01", ServiceDate: c.Format("2006-01-02"),
		InductCutoffAt: c, WindowStart: c.Add(time.Hour), WindowEnd: c.Add(9 * time.Hour), StopCapacity: capacity}, now)
	must(t, err)
	must(t, d.Waves.Save(ctx, w))
	for _, in := range ins {
		_, err := w.Induct(in.tn, in.stop, wave.KindDelivery, now, now)
		must(t, err)
		must(t, d.Waves.Save(ctx, w))
		h, _, err := history.Arrive(in.tn, "node-ds-01", "asg-"+in.tn, true, now.Add(-time.Minute), now)
		must(t, err)
		must(t, d.Histories.Save(ctx, h))
	}
	if closed {
		must(t, w.CloseInduction())
		must(t, d.Waves.Save(ctx, w))
	}
	return w
}

func seedRoute(t *testing.T, d usecases.Deps, id route.ID, dsp partner.ID, w *wave.DeliveryWave, tns ...string) {
	t.Helper()
	ctx := context.Background()
	p, err := d.Partners.Get(ctx, dsp)
	if errors.Is(err, ports.ErrNotFound) {
		pp, cerr := partner.Contract(partner.NewPartner{ID: dsp, StationNodeID: "node-ds-01", VanCapacity: 5})
		must(t, cerr)
		must(t, d.Partners.Save(ctx, pp))
		p = pp
	} else {
		must(t, err)
	}
	wv, err := d.Waves.Get(ctx, w.ID())
	must(t, err)
	routed, err := d.Routes.PackagesInWave(ctx, w.ID())
	must(t, err)
	held := map[string]bool{}
	for _, tn := range routed {
		held[tn] = true
	}
	var stops []route.Stop
	for i, tn := range tns {
		stops = append(stops, route.Stop{No: i + 1, TrackingNumbers: []string{tn}})
	}
	r, _, err := route.Plan(id, stops, route.Planning{Wave: wv, Partner: p, Routed: held}, time.Now())
	must(t, err)
	must(t, d.Routes.Save(ctx, r))
}

func isDeadlock(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "40P01") || strings.Contains(err.Error(), "deadlock"))
}

// pauseOnRouteSave pauses on the first Routes.Save, BEFORE it.
type pauseOnRouteSave struct {
	ports.RouteRepository
	once       *sync.Once
	at, resume chan struct{}
}

func (p pauseOnRouteSave) Save(ctx context.Context, r *route.Route) error {
	p.once.Do(func() { p.at <- struct{}{}; <-p.resume })
	return p.RouteRepository.Save(ctx, r)
}

// pauseOnWaveSave pauses AFTER the n-th Waves.Save of the unit of work.
type pauseOnWaveSave struct {
	ports.WaveRepository
	n          int
	count      *int
	at, resume chan struct{}
}

func (p pauseOnWaveSave) Save(ctx context.Context, w *wave.DeliveryWave) error {
	err := p.WaveRepository.Save(ctx, w)
	*p.count++
	if *p.count == p.n {
		p.at <- struct{}{}
		<-p.resume
	}
	return err
}

// one dispatched wave-1 with route-1 (dsp-1: TRK-1, TRK-2) OUT_FOR_DELIVERY.
func outForDelivery(t *testing.T) usecases.Deps {
	t.Helper()
	d := lockGraphDeps(t)
	ctx := context.Background()
	w := seedWave(t, d, "wave-1", time.Hour, 5, true, ind{"TRK-1", "k-1"}, ind{"TRK-2", "k-2"})
	seedRoute(t, d, "route-1", "dsp-1", w, "TRK-1", "TRK-2")
	_, err := usecases.NewDispatchWave(d).Execute(ctx, "wave-1")
	must(t, err)
	_, err = usecases.NewStartRoute(d).Execute(ctx, "route-1")
	must(t, err)
	return d
}

func deliver(d usecases.Deps, rt route.ID, tn string, outcome route.Outcome) error {
	cmd := usecases.RecordAttemptCommand{RouteID: rt, TrackingNumber: tn, Outcome: outcome, At: time.Now().UTC()}
	if outcome == route.OutcomeFailed {
		cmd.FailureReason = "NO_ACCESS"
	}
	_, err := usecases.NewRecordAttempt(d).Execute(context.Background(), cmd)
	return err
}

func closeRoute(d usecases.Deps, rt route.ID) error {
	_, err := usecases.NewCloseRoute(d).Execute(context.Background(), usecases.CloseRouteCommand{RouteID: rt, ClosedAt: time.Now().UTC(), Reason: "VAN_BREAKDOWN"})
	return err
}

// P-B. A NON-last DELIVERED attempt has saved the package history (row held)
// and is about to save the route; CloseRoute saves the route and re-inducts
// that same package (history row). History -> route against route -> history.
func TestCloseRouteVsDeliveredAttemptHistoryDeadlock(t *testing.T) {
	d := outForDelivery(t)
	at, resume := make(chan struct{}), make(chan struct{})
	da := d
	da.Routes = pauseOnRouteSave{RouteRepository: d.Routes, once: &sync.Once{}, at: at, resume: resume}
	attempted := make(chan error, 1)
	go func() { attempted <- deliver(da, "route-1", "TRK-1", route.OutcomeDelivered) }()
	waitFor(t, at, "the attempt never reached its route save")
	closed := make(chan error, 1)
	go func() { closed <- closeRoute(d, "route-1") }()
	time.Sleep(400 * time.Millisecond)
	close(resume)
	e1, e2 := <-attempted, <-closed
	t.Logf("attempt: %v | close: %v", e1, e2)
	if isDeadlock(e1) || isDeadlock(e2) {
		t.Fatalf("40P01 between RecordAttempt(DELIVERED) and CloseRoute of the same route: attempt=%v close=%v", e1, e2)
	}
}

// P-C. Two re-inducting writers of one station place their packages one by
// one in the order of their own inductions, so they take the next-wave rows
// in package order, not cutoff order: writer A takes wave-3 then wave-2
// (its first package's stop is new and wave-2 is full of stops), writer B
// takes wave-2 then wave-3.
func TestTwoReinductionsTakeNextWavesInPackageOrder(t *testing.T) {
	d := lockGraphDeps(t)
	ctx := context.Background()
	seedWave(t, d, "wave-1a", time.Hour, 5, true, ind{"TRK-A1", "k-x"}, ind{"TRK-A2", "k-a"})
	seedWave(t, d, "wave-1b", time.Hour, 5, true, ind{"TRK-B1", "k-a"}, ind{"TRK-B2", "k-y"})
	seedWave(t, d, "wave-2", 2*time.Hour, 1, false, ind{"TRK-Q", "k-a"})
	seedWave(t, d, "wave-3", 3*time.Hour, 10, false)
	at, resume := make(chan struct{}), make(chan struct{})
	n := 0
	da := d
	da.Waves = pauseOnWaveSave{WaveRepository: d.Waves, n: 2, count: &n, at: at, resume: resume}
	a := make(chan error, 1)
	go func() { _, err := usecases.NewDispatchWave(da).Execute(ctx, "wave-1a"); a <- err }()
	waitFor(t, at, "dispatch of wave-1a never placed its first leftover")
	b := make(chan error, 1)
	go func() { _, err := usecases.NewDispatchWave(d).Execute(ctx, "wave-1b"); b <- err }()
	time.Sleep(400 * time.Millisecond) // B holds wave-2 and waits on wave-3
	close(resume)
	e1, e2 := <-a, <-b
	t.Logf("dispatch 1a: %v | dispatch 1b: %v", e1, e2)
	if isDeadlock(e1) || isDeadlock(e2) {
		t.Fatalf("40P01 between two dispatches re-inducting into wave-2/wave-3: 1a=%v 1b=%v", e1, e2)
	}
}

// Two CancelWaves of two OPEN waves of one station: each re-inducts its
// packages into the other wave (the earliest OPEN wave left). Without one
// ordered lock of the station's OPEN waves, A holds wave-a and waits on wave-b
// while B holds wave-b and waits on wave-a.
func TestTwoCancelWavesReinductIntoEachOther(t *testing.T) {
	d := lockGraphDeps(t)
	ctx := context.Background()
	seedWave(t, d, "wave-a", time.Hour, 10, false, ind{"TRK-A1", "k-a1"})
	seedWave(t, d, "wave-b", 2*time.Hour, 10, false, ind{"TRK-B1", "k-b1"})
	at, resume := make(chan struct{}), make(chan struct{})
	n := 0
	da := d
	da.Waves = pauseOnWaveSave{WaveRepository: d.Waves, n: 1, count: &n, at: at, resume: resume}
	a := make(chan error, 1)
	go func() {
		_, err := usecases.NewCancelWave(da).Execute(ctx, usecases.CancelWaveCommand{WaveID: "wave-a", Reason: "storm"})
		a <- err
	}()
	waitFor(t, at, "the cancel of wave-a never saved its own wave")
	b := make(chan error, 1)
	go func() {
		_, err := usecases.NewCancelWave(d).Execute(ctx, usecases.CancelWaveCommand{WaveID: "wave-b", Reason: "storm"})
		b <- err
	}()
	time.Sleep(400 * time.Millisecond) // B holds wave-b and waits on wave-a
	close(resume)
	e1, e2 := <-a, <-b
	t.Logf("cancel a: %v | cancel b: %v", e1, e2)
	if isDeadlock(e1) || isDeadlock(e2) {
		t.Fatalf("40P01 between two CancelWaves of one station: a=%v b=%v", e1, e2)
	}
	if e1 != nil || e2 != nil {
		t.Fatalf("cancels: a=%v b=%v", e1, e2)
	}
}
