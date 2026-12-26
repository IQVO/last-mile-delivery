package repocontract

import (
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// savedOfferedRoute stores wave1 (INDUCTION_CLOSED, one package) with one
// UNASSIGNED route offered to dsp for ttl, one hour before the window ends.
func savedOfferedRoute(t *testing.T, f Fixture, id route.ID, w *wave.DeliveryWave, dsp partner.ID, ttl time.Duration) *route.Route {
	t.Helper()
	r, err := route.PlanUnassigned(id, []route.Stop{{No: 1, TrackingNumbers: []string{trk1}}}, route.Planning{Wave: w})
	noErr(t, err)
	noErr(t, f.Routes.Save(ctxb(), r))
	_, err = r.StartCascade(route.Cascade{Ranked: []*partner.DeliveryServicePartner{NewPartner(t, dsp, station1)}, TTL: ttl, OfferID: route.OfferID("offer-" + string(id))},
		w, w.WindowEnd().Add(-time.Hour))
	noErr(t, err)
	noErr(t, f.Routes.Save(ctxb(), r))
	return r
}

func offerWave(t *testing.T, f Fixture) *wave.DeliveryWave {
	t.Helper()
	w := NewWave(t, wave1, station1, "2026-10-24", 2)
	_, err := w.Induct(trk1, stopKeyA, wave.KindDelivery, Now, Now)
	noErr(t, err)
	noErr(t, w.CloseInduction())
	noErr(t, f.Waves.Save(ctxb(), NewWave(t, wave1, station1, "2026-10-24", 2)))
	return w
}

// routeUncovered proves an UNCOVERED route round-trips without a dspId, holds no
// package of its wave and counts as done (ADR 0025).
func routeUncovered(t *testing.T, f Fixture) {
	w := offerWave(t, f)
	r := savedOfferedRoute(t, f, routeA, w, dspA, time.Minute)
	_, err := r.DeclineOffer(route.Refusal{OfferID: "offer-route-1", NextID: "offer-none"}, w, w.WindowEnd().Add(-time.Hour))
	noErr(t, err)
	noErr(t, f.Routes.Save(ctxb(), r))

	got, err := f.Routes.Get(ctxb(), routeA)
	noErr(t, err)
	if !reflect.DeepEqual(got.Snapshot(), r.Snapshot()) || got.State() != route.StateUncovered {
		t.Fatalf("snapshot = %+v, want %+v", got.Snapshot(), r.Snapshot())
	}
	if tns, err := f.Routes.PackagesInWave(ctxb(), wave1); err != nil || tns == nil || len(tns) != 0 {
		t.Fatalf("packages in wave = %#v, %v, want an empty list", tns, err)
	}
	if n, err := f.Routes.CountUncompleted(ctxb(), wave1); err != nil || n != 0 {
		t.Fatalf("uncompleted = %d, %v, want 0", n, err)
	}
}

// routeListDueOffers proves the sweep listing: expired offers, offers to
// inactive partners and ended windows; after the cursor, ascending, bounded.
func routeListDueOffers(t *testing.T, f Fixture) {
	w := offerWave(t, f)
	savePartner(t, f, dspA, true)
	savePartner(t, f, dspB, false)
	savedOfferedRoute(t, f, routeC, w, dspA, time.Minute) // expires first
	savedOfferedRoute(t, f, routeA, w, dspB, time.Hour)   // inactive offeree
	savedOfferedRoute(t, f, "route-2", w, dspA, time.Hour)
	offered := w.WindowEnd().Add(-time.Hour)
	cases := []struct {
		name  string
		now   time.Time
		after route.ID
		limit int
		want  []route.ID
	}{
		{"only the inactive offeree", offered, "", 10, []route.ID{routeA}},
		{"at a deadline", offered.Add(time.Minute), "", 10, []route.ID{routeA, routeC}},
		{"bounded", offered.Add(time.Minute), "", 1, []route.ID{routeA}},
		{"after the cursor", offered.Add(time.Minute), routeA, 10, []route.ID{routeC}},
		{"window ended", w.WindowEnd(), "", 10, []route.ID{routeA, "route-2", routeC}},
	}
	for _, c := range cases {
		got, err := f.Routes.ListDueOffers(ctxb(), c.now, c.after, c.limit)
		noErr(t, err)
		if !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s: ListDueOffers = %v, want %v", c.name, got, c.want)
		}
	}
}
