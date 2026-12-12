package repocontract

import (
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// routeClosed proves a CLOSED route and its NOT_ATTEMPTED attempts persist
// and that CountUncompleted treats CLOSED as done (ADR 0021).
func routeClosed(t *testing.T, f Fixture) {
	r := savedStartedRoute(t, f, "route-1", wave1)
	_, err := r.RecordAttempt(trk1, wave.KindDelivery, route.OutcomeDelivered, "", "", Now.Add(time.Hour), Now)
	noErr(t, err)
	noErr(t, f.Routes.Save(ctxb(), r))
	if n, err := f.Routes.CountUncompleted(ctxb(), wave1); err != nil || n != 1 {
		t.Fatalf("uncompleted before the close = %d, %v, want 1", n, err)
	}
	_, err = r.Close("van breakdown", Now.Add(2*time.Hour), Now.Add(2*time.Hour))
	noErr(t, err)
	noErr(t, f.Routes.Save(ctxb(), r))
	got, err := f.Routes.Get(ctxb(), "route-1")
	noErr(t, err)
	if !reflect.DeepEqual(got.Snapshot(), r.Snapshot()) {
		t.Fatalf("snapshot = %+v, want %+v", got.Snapshot(), r.Snapshot())
	}
	if got.State() != route.StateClosed || !reflect.DeepEqual(got.NotAttempted(), []string{trk2, trk3}) {
		t.Fatalf("state %s, not attempted %v", got.State(), got.NotAttempted())
	}
	if n, err := f.Routes.CountUncompleted(ctxb(), wave1); err != nil || n != 0 {
		t.Fatalf("uncompleted after the close = %d, %v, want 0", n, err)
	}
}

// routeCollected proves the COLLECTED outcome of a PICKUP package (ADR 0017)
// persists like the other reportable outcomes.
func routeCollected(t *testing.T, f Fixture) {
	r := savedStartedRoute(t, f, "route-1", wave1)
	_, err := r.RecordAttempt(trk1, wave.KindPickup, route.OutcomeCollected, "", "", Now.Add(time.Hour), Now)
	noErr(t, err)
	noErr(t, f.Routes.Save(ctxb(), r))
	got, err := f.Routes.Get(ctxb(), "route-1")
	noErr(t, err)
	if a, ok := got.AttemptOf(trk1); !ok || a.Outcome != route.OutcomeCollected {
		t.Fatalf("attempt = %+v %v, want COLLECTED", a, ok)
	}
}
