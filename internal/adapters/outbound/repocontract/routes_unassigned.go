package repocontract

import (
	"reflect"
	"testing"

	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// routeUnassigned proves an UNASSIGNED route round-trips without a dspId, holds
// its packages and keeps its wave open (ADR 0025).
func routeUnassigned(t *testing.T, f Fixture) {
	w := NewWave(t, wave1, station1, "2026-10-24", 2)
	_, err := w.Induct(trk1, stopKeyA, wave.KindDelivery, Now, Now)
	noErr(t, err)
	noErr(t, w.CloseInduction())
	r, err := route.PlanUnassigned(routeA, []route.Stop{{No: 1, TrackingNumbers: []string{trk1}}}, route.Planning{Wave: w})
	noErr(t, err)
	noErr(t, f.Routes.Save(ctxb(), r))

	got, err := f.Routes.Get(ctxb(), routeA)
	noErr(t, err)
	if !reflect.DeepEqual(got.Snapshot(), r.Snapshot()) || got.State() != route.StateUnassigned || got.DSPID() != "" {
		t.Fatalf("snapshot = %+v, want %+v", got.Snapshot(), r.Snapshot())
	}
	if tns, err := f.Routes.PackagesInWave(ctxb(), wave1); err != nil || !reflect.DeepEqual(tns, []string{trk1}) {
		t.Fatalf("packages in wave = %v, %v, want [%s]", tns, err, trk1)
	}
	if n, err := f.Routes.CountUncompleted(ctxb(), wave1); err != nil || n != 1 {
		t.Fatalf("uncompleted = %d, %v, want 1", n, err)
	}
}
