//go:build integration

package postgres_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/history"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// pausingRoutes holds DispatchWave inside its unit of work right after it read
// the routed packages of the wave (wave row already updated to DISPATCHED,
// not committed yet).
type pausingRoutes struct {
	ports.RouteRepository
	read, resume chan struct{}
}

func (p pausingRoutes) PackagesInWave(ctx context.Context, id wave.ID) ([]string, error) {
	out, err := p.RouteRepository.PackagesInWave(ctx, id)
	select {
	case p.read <- struct{}{}:
		<-p.resume
	default:
	}
	return out, err
}

// pausingWaves holds the release inside its unit of work right after it read
// the route's wave for the first time (route already RELEASED, not committed).
type pausingWaves struct {
	ports.WaveRepository
	read, resume chan struct{}
}

func (p pausingWaves) Get(ctx context.Context, id wave.ID) (*wave.DeliveryWave, error) {
	out, err := p.WaveRepository.Get(ctx, id)
	select {
	case p.read <- struct{}{}:
		<-p.resume
	default:
	}
	return out, err
}

// arrived stores the package histories of the planned route, so a re-induction
// has a history to move.
func arrived(t *testing.T, d usecases.Deps) {
	t.Helper()
	for _, tn := range []string{"TRK-1", "TRK-2"} {
		h, _, err := history.Arrive(tn, "node-ds-01", "asg-"+tn, true, time.Now().Add(-time.Hour), time.Now())
		must(t, err)
		must(t, d.Histories.Save(context.Background(), h))
	}
}

func waitFor(t *testing.T, ch chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal(what)
	}
}

// noPackageStranded runs a heal pass (it retries a route the release skipped)
// and then requires every package of route-1 to be held by a route, or
// re-inducted, or deferred: never INDUCTED in a wave no route of which holds
// it, and the wave never COMPLETED over a released route's packages.
func noPackageStranded(t *testing.T, d usecases.Deps) {
	t.Helper()
	ctx := context.Background()
	_, err := usecases.NewReleaseRoutesOfInactivePartners(d).Execute(ctx, usecases.ReleaseBatch)
	must(t, err)
	wv, err := d.Waves.Get(ctx, "wave-1")
	must(t, err)
	r, err := d.Routes.Get(ctx, "route-1")
	must(t, err)
	if r.State() != route.StateReleased {
		t.Fatalf("route-1 = %s after the heal pass, want RELEASED", r.State())
	}
	for _, tn := range []string{"TRK-1", "TRK-2"} {
		h, err := d.Histories.Get(ctx, tn)
		must(t, err)
		if h.Status() == history.StatusInducted {
			t.Errorf("%s still INDUCTED in wave-1 (%s) although route-1 is RELEASED and no route holds it: neither re-inducted nor deferred", tn, wv.State())
		}
	}
	if wv.State() != wave.StateCompleted {
		t.Errorf("wave-1 = %s, want COMPLETED once its only route is released and its packages moved on", wv.State())
	}
}

// DispatchWave is in flight (wave updated, packages read, not committed) when
// the deactivation releases the wave's PLANNED route. The release must not act
// on the stale INDUCTION_CLOSED wave: it skips the route while the wave is
// busy, and the heal pass releases it into the DISPATCHED wave afterwards.
func TestReleaseDuringDispatchLeavesNoPackageStranded(t *testing.T) {
	ctx := context.Background()
	_, d := plannedRouteOfAnActivePartner(t)
	arrived(t, d)
	read, resume := make(chan struct{}), make(chan struct{})
	dd := d
	dd.Routes = pausingRoutes{RouteRepository: d.Routes, read: read, resume: resume}
	dispatched := make(chan error, 1)
	go func() {
		_, err := usecases.NewDispatchWave(dd).Execute(ctx, "wave-1")
		dispatched <- err
	}()
	waitFor(t, read, "dispatch never read the routed packages")
	_, out, err := usecases.NewDeactivatePartner(d).Deactivate(ctx, "dsp-1")
	close(resume)
	must(t, err)
	if !reflect.DeepEqual(out.Skipped, []route.ID{"route-1"}) || len(out.Released) != 0 || len(out.Untouched) != 0 {
		t.Fatalf("outcome %+v, want route-1 skipped: its wave is held by the dispatch", out)
	}
	must(t, <-dispatched)
	noPackageStranded(t, d)
}

// The opposite order: the release has read the wave (INDUCTION_CLOSED) and
// not committed when DispatchWave runs. Dispatch must not dispatch past the
// release: it waits for the wave, then sees the route RELEASED and re-inducts
// its packages itself.
func TestDispatchDuringReleaseLeavesNoPackageStranded(t *testing.T) {
	ctx := context.Background()
	_, d := plannedRouteOfAnActivePartner(t)
	arrived(t, d)
	read, resume := make(chan struct{}), make(chan struct{})
	dr := d
	dr.Waves = pausingWaves{WaveRepository: d.Waves, read: read, resume: resume}
	released := make(chan error, 1)
	go func() {
		_, _, err := usecases.NewDeactivatePartner(dr).Deactivate(ctx, "dsp-1")
		released <- err
	}()
	waitFor(t, read, "the release never read the wave")
	dispatched := make(chan error, 1)
	go func() {
		_, err := usecases.NewDispatchWave(d).Execute(ctx, "wave-1")
		dispatched <- err
	}()
	// Give an unserialised dispatch the time to commit before the release does.
	select {
	case err := <-dispatched:
		dispatched <- err
	case <-time.After(500 * time.Millisecond):
	}
	close(resume)
	must(t, <-released)
	must(t, <-dispatched)
	noPackageStranded(t, d)
}
