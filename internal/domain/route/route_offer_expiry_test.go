package route

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

func TestExpireLeavesAnAnswerableOfferAlone(t *testing.T) {
	r, wv, ps, now := cascade(t, time.Minute, "dsp-1", "dsp-2")
	before := r.Snapshot()
	in := Expiry{Offeree: ps[0], Rest: ps[1:], NextID: "offer-2"}
	if got := r.Expire(in, wv, now.Add(time.Minute-time.Microsecond)); got != nil || !reflect.DeepEqual(r.Snapshot(), before) {
		t.Fatalf("expire before the deadline = %+v", got)
	}
}

func TestExpireOffersTheNextCandidateAtTheDeadline(t *testing.T) {
	r, wv, ps, now := cascade(t, time.Minute, "dsp-1", "dsp-2")
	at := now.Add(time.Minute)
	got := r.Expire(Expiry{Offeree: ps[0], Rest: ps[1:], NextID: "offer-2"}, wv, at)
	want := RouteOfferExpired{Header: shared.Header{Version: 3, At: at}, RouteID: "route-1", OfferID: "offer-1", DSPID: "dsp-1"}
	if len(got) != 2 || got[0] != shared.Event(want) {
		t.Fatalf("events = %+v", got)
	}
	next, ok := r.OpenOffer()
	if !ok || next.ID != "offer-2" || next.DSPID != "dsp-2" || next.Rank != 2 || r.Offers()[0].State != OfferExpired {
		t.Fatalf("offers = %+v", r.Offers())
	}
	if _, err := r.AcceptOffer("offer-1", ps[0], wv, at); !errors.Is(err, ErrOfferExpired) {
		t.Fatalf("accepting the expired offer = %v", err)
	}
	if _, err := Restore(r.Snapshot()); err != nil {
		t.Fatal(err)
	}
}

func TestExpireTreatsAnInactiveOffereeAsExpiredAndSkipsInactiveCandidates(t *testing.T) {
	r, wv, ps, now := cascade(t, time.Minute, "dsp-1", "dsp-2", "dsp-3")
	got := r.Expire(Expiry{Offeree: inactive(t, "dsp-1"), Rest: []*partner.DeliveryServicePartner{inactive(t, "dsp-2"), ps[2]}, NextID: "offer-2"}, wv, now)
	next, ok := r.OpenOffer()
	if len(got) != 2 || !ok || next.DSPID != "dsp-3" || next.Rank != 3 {
		t.Fatalf("events = %+v, offers %+v", got, r.Offers())
	}
}

func TestExpireUncoversWhenNoCandidateIsLeft(t *testing.T) {
	r, wv, ps, now := cascade(t, time.Minute, "dsp-1")
	at := now.Add(time.Minute)
	got := r.Expire(Expiry{Offeree: ps[0], NextID: "offer-2"}, wv, at)
	want := RouteUncovered{
		Header: shared.Header{Version: 3, At: at}, RouteID: "route-1", WaveID: "wave-1", StationNodeID: "node-1",
		TrackingNumbers: []string{"TRK-1", "TRK-2"}, Reason: UncoveredExhausted,
	}
	if len(got) != 2 || !reflect.DeepEqual(got[1], shared.Event(want)) || r.State() != StateUncovered || r.DSPID() != "" {
		t.Fatalf("events = %+v, route %+v", got, r.Snapshot())
	}
	if again := r.Expire(Expiry{}, wv, at); again != nil {
		t.Fatalf("second expire = %+v", again)
	}
	if _, err := Restore(r.Snapshot()); err != nil {
		t.Fatal(err)
	}
}

func TestExpireUncoversAtTheWindowEnd(t *testing.T) {
	r, wv, ps, _ := cascade(t, time.Minute, "dsp-1", "dsp-2")
	got := r.Expire(Expiry{Offeree: ps[0], Rest: ps[1:], NextID: "offer-2"}, wv, wv.WindowEnd())
	if len(got) != 2 || got[1].(RouteUncovered).Reason != UncoveredWindowClosed || len(r.Offers()) != 1 {
		t.Fatalf("events = %+v", got)
	}
}

func TestExpireOfARouteNeverOffered(t *testing.T) {
	r, wv, now := offerFixture(t)
	if got := r.Expire(Expiry{}, wv, now); got != nil {
		t.Fatalf("inside the window = %+v", got)
	}
	got := r.Expire(Expiry{}, wv, wv.WindowEnd())
	if len(got) != 1 || got[0].(RouteUncovered).Reason != UncoveredWindowClosed || r.State() != StateUncovered || r.Version() != 2 {
		t.Fatalf("at the window end = %+v, route %+v", got, r.Snapshot())
	}
}
