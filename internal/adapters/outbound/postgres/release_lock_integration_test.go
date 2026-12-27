//go:build integration

package postgres_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/postgres"
	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/repocontract"
	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/system"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
	"github.com/claudioed/last-mile-delivery/internal/testing/pgtest"
)

// lockTimeout bounds every lock wait of the service's pool in this test, so a
// deactivation that waits on the held row fails (55P03) instead of hanging.
const lockTimeout = 2 * time.Second

// A PLANNED route whose row another transaction holds (a single-route writer
// in flight) is skipped by the deactivation, never waited for: the call
// returns at once, the route stays PLANNED and is listed as skipped. Once the
// lock is gone the next heal pass releases it (ADR 0022). Without SKIP LOCKED
// in TryLock the deactivation blocks on the row and fails on lock_timeout.
func TestDeactivationSkipsALockedRouteAndTheHealPassReleasesIt(t *testing.T) {
	ctx := context.Background()
	pool, d := plannedRouteOfAnActivePartner(t)
	holder, err := pool.Begin(ctx)
	must(t, err)
	defer func() { _ = holder.Rollback(ctx) }()
	_, err = holder.Exec(ctx, `SELECT 1 FROM routes WHERE route_id = 'route-1' FOR UPDATE`)
	must(t, err)

	start := time.Now()
	v, out, err := usecases.NewDeactivatePartner(d).Deactivate(ctx, "dsp-1")
	took := time.Since(start)
	if err != nil || took >= lockTimeout {
		t.Fatalf("deactivation with a held route row: err=%v after %v (it must skip the row, not wait on it)", err, took)
	}
	if v.State != "INACTIVE" || !reflect.DeepEqual(out.Skipped, []route.ID{"route-1"}) || len(out.Released) != 0 {
		t.Fatalf("partner %s, outcome %+v, want INACTIVE with route-1 skipped", v.State, out)
	}
	wantRouteState(t, d, route.StatePlanned)

	must(t, holder.Rollback(ctx))
	heal := usecases.NewReleaseRoutesOfInactivePartners(d)
	if n, err := heal.Execute(ctx, usecases.ReleaseBatch); err != nil || n != 1 {
		t.Fatalf("heal pass released %d, %v, want 1", n, err)
	}
	wantRouteState(t, d, route.StateReleased)
	if n, err := heal.Execute(ctx, usecases.ReleaseBatch); err != nil || n != 0 {
		t.Fatalf("a second heal pass released %d, %v, want 0", n, err)
	}
}

// plannedRouteOfAnActivePartner stores wave-1 (INDUCTION_CLOSED, TRK-1 and
// TRK-2), the ACTIVE partner dsp-1 and its PLANNED route-1, one saved version
// per command, on a pool whose lock waits end at lockTimeout.
func plannedRouteOfAnActivePartner(t *testing.T) (pgtest.Pool, usecases.Deps) {
	t.Helper()
	ctx := context.Background()
	url := pgtest.URL(t)
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	pool, err := postgres.NewPool(ctx, url+sep+"options=-c%20lock_timeout%3D"+lockTimeout.String())
	must(t, err)
	t.Cleanup(pool.Close)
	d := usecases.Deps{
		Waves: postgres.NewWaveRepository(pool), Routes: postgres.NewRouteRepository(pool), Partners: postgres.NewPartnerRepository(pool),
		Histories: postgres.NewHistoryRepository(pool), PackageStops: postgres.NewPackageStopRepository(pool),
		Holds: postgres.NewHoldRepository(pool), Outbox: postgres.NewOutbox(pool, &stubEncoder{}), UoW: postgres.NewUnitOfWork(pool),
		Clock: system.Clock{}, IDs: system.IDs{},
	}
	w := repocontract.NewWave(t, "wave-1", "node-ds-01", "2026-10-24", 2)
	must(t, d.Waves.Save(ctx, w))
	for _, tn := range []string{"TRK-1", "TRK-2"} {
		_, err := w.Induct(tn, "k-"+tn, wave.KindDelivery, repocontract.Now, repocontract.Now)
		must(t, err)
		must(t, d.Waves.Save(ctx, w))
	}
	must(t, w.CloseInduction())
	must(t, d.Waves.Save(ctx, w))
	p := repocontract.NewPartner(t, "dsp-1", "node-ds-01")
	must(t, d.Partners.Save(ctx, p))
	r, _, err := route.Plan("route-1", []route.Stop{{No: 1, TrackingNumbers: []string{"TRK-1"}}, {No: 2, TrackingNumbers: []string{"TRK-2"}}},
		route.Planning{Wave: w, Partner: p}, repocontract.Now)
	must(t, err)
	must(t, d.Routes.Save(ctx, r))
	return pool, d
}

func wantRouteState(t *testing.T, d usecases.Deps, want route.State) {
	t.Helper()
	got, err := d.Routes.Get(context.Background(), "route-1")
	must(t, err)
	if got.State() != want {
		t.Fatalf("route-1 = %s, want %s", got.State(), want)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
