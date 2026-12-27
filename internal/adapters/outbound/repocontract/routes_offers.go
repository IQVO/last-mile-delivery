package repocontract

import (
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// routeOffers proves the offer cascade round-trips: candidates, TTL, the offers
// in order and the partner an acceptance assigns (ADR 0025).
func routeOffers(t *testing.T, f Fixture) {
	w := NewWave(t, wave1, station1, "2026-10-24", 2)
	_, err := w.Induct(trk1, stopKeyA, wave.KindDelivery, Now, Now)
	noErr(t, err)
	noErr(t, w.CloseInduction())
	r, err := route.PlanUnassigned(routeA, []route.Stop{{No: 1, TrackingNumbers: []string{trk1}}}, route.Planning{Wave: w, At: Now})
	noErr(t, err)
	noErr(t, f.Routes.Save(ctxb(), r))

	var ranked []*partner.DeliveryServicePartner
	for _, id := range []partner.ID{"dsp-a", "dsp-b"} {
		p, err := partner.Contract(partner.NewPartner{ID: id, StationNodeID: station1, VanCapacity: 2})
		noErr(t, err)
		ranked = append(ranked, p)
	}
	now := w.WindowEnd().Add(-time.Hour)
	roundTrip := func() {
		t.Helper()
		noErr(t, f.Routes.Save(ctxb(), r))
		got, err := f.Routes.Get(ctxb(), routeA)
		noErr(t, err)
		if !reflect.DeepEqual(got.Snapshot(), r.Snapshot()) {
			t.Fatalf("snapshot = %+v, want %+v", got.Snapshot(), r.Snapshot())
		}
	}
	_, err = r.StartCascade(route.Cascade{Ranked: ranked, TTL: time.Minute, OfferID: "offer-b"}, w, now)
	noErr(t, err)
	roundTrip()
	_, err = r.DeclineOffer(route.Refusal{OfferID: "offer-b", Rest: ranked[1:], NextID: "offer-a"}, w, now)
	noErr(t, err)
	roundTrip()
	_, err = r.AcceptOffer("offer-a", ranked[1], w, now)
	noErr(t, err)
	roundTrip()
}
