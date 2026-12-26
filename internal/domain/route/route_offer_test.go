package route

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

func offerFixture(t *testing.T) (*Route, *wave.DeliveryWave, time.Time) {
	t.Helper()
	cutoff := time.Date(2026, 10, 24, 8, 0, 0, 0, time.UTC)
	wv, _, err := wave.Schedule(wave.NewWave{
		ID: "wave-1", StationNodeID: "node-1", ServiceDate: "2026-10-24", InductCutoffAt: cutoff,
		WindowStart: cutoff.Add(time.Hour), WindowEnd: cutoff.Add(2 * time.Hour), StopCapacity: 5,
	}, cutoff.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, tn := range []string{"TRK-1", "TRK-2"} {
		if _, err := wv.Induct(tn, "k-"+tn, wave.KindDelivery, cutoff.Add(-time.Hour), cutoff.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := wv.CloseInduction(); err != nil {
		t.Fatal(err)
	}
	r, err := PlanUnassigned("route-1", []Stop{{No: 1, TrackingNumbers: []string{"TRK-1"}}, {No: 2, TrackingNumbers: []string{"TRK-2"}}}, Planning{Wave: wv})
	if err != nil {
		t.Fatal(err)
	}
	return r, wv, cutoff
}

func candidate(t *testing.T, id, station string, capacity int) *partner.DeliveryServicePartner {
	t.Helper()
	p, err := partner.Contract(partner.NewPartner{ID: partner.ID(id), StationNodeID: station, VanCapacity: capacity})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func inactive(t *testing.T, id string) *partner.DeliveryServicePartner {
	t.Helper()
	p := candidate(t, id, "node-1", 2)
	if err := p.Deactivate(); err != nil {
		t.Fatal(err)
	}
	return p
}

func cascade(t *testing.T, ttl time.Duration, ids ...string) (*Route, *wave.DeliveryWave, []*partner.DeliveryServicePartner, time.Time) {
	t.Helper()
	r, wv, now := offerFixture(t)
	ps := make([]*partner.DeliveryServicePartner, 0, len(ids))
	for _, id := range ids {
		ps = append(ps, candidate(t, id, "node-1", 2))
	}
	if _, err := r.StartCascade(Cascade{Ranked: ps, TTL: ttl, OfferID: "offer-1"}, wv, now); err != nil {
		t.Fatal(err)
	}
	return r, wv, ps, now
}

func TestCheckCascadeBounds(t *testing.T) {
	many := make([]partner.ID, MaxCandidates+1)
	for i := range many {
		many[i] = partner.ID(rune('a' + i))
	}
	for name, c := range map[string]struct {
		ids []partner.ID
		ttl time.Duration
		ok  bool
	}{
		"one":           {many[:1], MinOfferTTL, true},
		"twenty":        {many[:MaxCandidates], MaxOfferTTL, true},
		"none":          {nil, DefaultOfferTTL, false},
		"too many":      {many, DefaultOfferTTL, false},
		"repeated":      {[]partner.ID{"a", "a"}, DefaultOfferTTL, false},
		"ttl too short": {many[:1], MinOfferTTL - time.Second, false},
		"ttl too long":  {many[:1], MaxOfferTTL + time.Second, false},
	} {
		if err := CheckCascade(c.ids, c.ttl); (err == nil) != c.ok || (!c.ok && !errors.Is(err, shared.ErrValidation)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestStartCascadeOffersTheFirstCandidate(t *testing.T) {
	r, wv, now := offerFixture(t)
	p := candidate(t, "dsp-1", "node-1", 2)
	events, err := r.StartCascade(Cascade{Ranked: []*partner.DeliveryServicePartner{p}, TTL: time.Minute, OfferID: "offer-1"}, wv, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []shared.Event{RouteOffered{
		Header: shared.Header{Version: 2, At: now}, RouteID: "route-1", WaveID: "wave-1", OfferID: "offer-1", DSPID: "dsp-1",
		StationNodeID: "node-1", Rank: 1, StopCount: 2, ExpiresAt: now.Add(time.Minute),
	}}
	if !reflect.DeepEqual(events, want) || r.State() != StateUnassigned || r.Version() != 2 {
		t.Fatalf("events = %+v, state %s v%d", events, r.State(), r.Version())
	}
	again, err := Restore(r.Snapshot())
	if err != nil || !reflect.DeepEqual(again.Snapshot(), r.Snapshot()) {
		t.Fatalf("restore = %v", err)
	}
}

func TestOfferDeadlineIsCappedByTheWindowEnd(t *testing.T) {
	r, wv, _, _ := cascade(t, MaxOfferTTL, "dsp-1")
	if got := r.Offers()[0].ExpiresAt; !got.Equal(wv.WindowEnd()) {
		t.Fatalf("expiresAt = %v, want %v", got, wv.WindowEnd())
	}
}

func TestStartCascadeRefusals(t *testing.T) {
	r, wv, now := offerFixture(t)
	good := candidate(t, "dsp-1", "node-1", 2)
	start := func(at time.Time, ps ...*partner.DeliveryServicePartner) error {
		_, err := r.StartCascade(Cascade{Ranked: ps, TTL: time.Minute, OfferID: "offer-1"}, wv, at)
		return err
	}
	for name, c := range map[string]struct {
		err  error
		want error
	}{
		"inactive":       {start(now, good, inactive(t, "dsp-2")), ErrPartnerInactive},
		"other station":  {start(now, good, candidate(t, "dsp-2", "node-2", 2)), ErrPartnerStationMismatch},
		"small van":      {start(now, good, candidate(t, "dsp-2", "node-1", 1)), ErrRouteOverCapacity},
		"window is over": {start(wv.WindowEnd(), good), shared.ErrIllegalTransition},
		"no candidate":   {start(now), shared.ErrValidation},
	} {
		if !errors.Is(c.err, c.want) {
			t.Errorf("%s: %v, want %v", name, c.err, c.want)
		}
	}
	if r.Version() != 1 || len(r.Offers()) != 0 {
		t.Fatalf("a refusal changed the route: v%d", r.Version())
	}
}

func TestStartCascadeNeedsNoOpenOfferAndAnUnassignedRoute(t *testing.T) {
	r, wv, ps, now := cascade(t, time.Minute, "dsp-1")
	in := Cascade{Ranked: ps, TTL: time.Minute, OfferID: "offer-2"}
	if _, err := r.StartCascade(in, wv, now); !errors.Is(err, ErrOffersAlreadyOpen) {
		t.Fatalf("second cascade = %v", err)
	}
	if _, err := r.AcceptOffer("offer-1", ps[0], wv, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.StartCascade(in, wv, now); !errors.Is(err, shared.ErrIllegalTransition) {
		t.Fatalf("cascade on a PLANNED route = %v", err)
	}
}

func TestAcceptOfferPlansTheRoute(t *testing.T) {
	r, wv, ps, now := cascade(t, time.Minute, "dsp-1")
	at := now.Add(time.Minute - time.Microsecond)
	events, err := r.AcceptOffer("offer-1", ps[0], wv, at)
	if err != nil {
		t.Fatal(err)
	}
	head := shared.Header{Version: 3, At: at}
	want := []shared.Event{
		RouteOfferAccepted{Header: head, RouteID: "route-1", OfferID: "offer-1", DSPID: "dsp-1"},
		RoutePlanned{Header: head, RouteID: "route-1", WaveID: "wave-1", DSPID: "dsp-1", StopCount: 2},
	}
	if !reflect.DeepEqual(events, want) || r.State() != StatePlanned || r.DSPID() != "dsp-1" || r.Offers()[0].State != OfferAccepted {
		t.Fatalf("events = %+v, route %+v", events, r.Snapshot())
	}
	if _, err := Restore(r.Snapshot()); err != nil {
		t.Fatal(err)
	}
}

func TestAcceptOfferRefusals(t *testing.T) {
	r, wv, ps, now := cascade(t, time.Minute, "dsp-1")
	accept := func(id OfferID, p *partner.DeliveryServicePartner, at time.Time) error {
		_, err := r.AcceptOffer(id, p, wv, at)
		return err
	}
	for name, c := range map[string]struct {
		err  error
		want error
	}{
		"unknown offer":    {accept("offer-9", ps[0], now), ErrOfferNotFound},
		"at the deadline":  {accept("offer-1", ps[0], now.Add(time.Minute)), ErrOfferExpired},
		"window is over":   {accept("offer-1", ps[0], wv.WindowEnd()), ErrOfferExpired},
		"another partner":  {accept("offer-1", candidate(t, "dsp-2", "node-1", 2), now), shared.ErrValidation},
		"inactive partner": {accept("offer-1", inactive(t, "dsp-1"), now), ErrPartnerInactive},
	} {
		if !errors.Is(c.err, c.want) {
			t.Errorf("%s: %v, want %v", name, c.err, c.want)
		}
	}
	if r.Version() != 2 || r.State() != StateUnassigned {
		t.Fatalf("a refusal changed the route: %+v", r.Snapshot())
	}
}

func TestDeclineSkipsCandidatesThatCannotRunTheRoute(t *testing.T) {
	r, wv, ps, now := cascade(t, time.Minute, "dsp-1", "dsp-2", "dsp-3")
	if got := r.NextCandidates("offer-1"); !reflect.DeepEqual(got, []partner.ID{"dsp-2", "dsp-3"}) {
		t.Fatalf("next = %v", got)
	}
	events, err := r.DeclineOffer(Refusal{OfferID: "offer-1", Rest: []*partner.DeliveryServicePartner{inactive(t, "dsp-2"), ps[2]}, NextID: "offer-2"}, wv, now)
	if err != nil || len(events) != 2 {
		t.Fatalf("decline = %+v, %v", events, err)
	}
	next, ok := r.OfferByID("offer-2")
	if !ok || next.Rank != 3 || next.DSPID != "dsp-3" || next.State != OfferOpen || r.Offers()[0].State != OfferDeclined || r.Version() != 3 {
		t.Fatalf("offers = %+v", r.Offers())
	}
	if _, err := r.DeclineOffer(Refusal{OfferID: "offer-1", NextID: "offer-3"}, wv, now); !errors.Is(err, ErrOfferNotOpen) {
		t.Fatalf("second decline = %v", err)
	}
}

func TestDeclineWithNoSuccessorUncoversTheRoute(t *testing.T) {
	r, wv, ps, now := cascade(t, time.Minute, "dsp-1")
	events, err := r.DeclineOffer(Refusal{OfferID: "offer-1", NextID: "offer-2"}, wv, now)
	if err != nil || len(events) != 2 || r.State() != StateUncovered || len(r.Offers()) != 1 {
		t.Fatalf("decline = %+v, %v", events, err)
	}
	if u, ok := events[1].(RouteUncovered); !ok || u.Reason != UncoveredExhausted {
		t.Fatalf("second event = %+v", events[1])
	}
	if _, err := r.StartCascade(Cascade{Ranked: ps, TTL: time.Minute, OfferID: "offer-2"}, wv, now); !errors.Is(err, shared.ErrIllegalTransition) {
		t.Fatalf("offering an uncovered route = %v", err)
	}
}

func TestRestoreRefusesBrokenOffers(t *testing.T) {
	r, _, _, _ := cascade(t, time.Minute, "dsp-1", "dsp-2")
	for name, broken := range map[string]func(*Snapshot){
		"ttl without candidates":    func(s *Snapshot) { s.Candidates, s.Offers = nil, nil },
		"offers without candidates": func(s *Snapshot) { s.Candidates, s.OfferTTL = nil, 0 },
		"bad ttl":                   func(s *Snapshot) { s.OfferTTL = time.Second },
		"bad candidate":             func(s *Snapshot) { s.Candidates[1] = "" },
		"bad rank":                  func(s *Snapshot) { s.Offers[0].Rank = 0 },
		"bad state":                 func(s *Snapshot) { s.Offers[0].State = "LOST" },
		"no deadline":               func(s *Snapshot) { s.Offers[0].ExpiresAt = s.Offers[0].OfferedAt },
		"two open":                  func(s *Snapshot) { s.Offers = append(s.Offers, s.Offers[0]) },
		"open on a planned route":   func(s *Snapshot) { s.State, s.DSPID = StatePlanned, "dsp-1" },
	} {
		s := r.Snapshot()
		broken(&s)
		if _, err := Restore(s); !errors.Is(err, shared.ErrInvalidSnapshot) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestADispatchedWaveStillTakesOffers(t *testing.T) {
	r, wv, now := offerFixture(t)
	if err := wv.Dispatch(); err != nil {
		t.Fatal(err)
	}
	p := candidate(t, "dsp-1", "node-1", 2)
	if _, err := r.StartCascade(Cascade{Ranked: []*partner.DeliveryServicePartner{p}, TTL: time.Minute, OfferID: "offer-1"}, wv, now); err != nil {
		t.Fatal(err)
	}
}

// The partner that just declined is not offered the route again.
func TestDeclineNeverReoffersTheSameRank(t *testing.T) {
	r, wv, ps, now := cascade(t, time.Minute, "dsp-1")
	events, err := r.DeclineOffer(Refusal{OfferID: "offer-1", Rest: ps, NextID: "offer-2"}, wv, now)
	if err != nil || len(events) != 2 || r.State() != StateUncovered || len(r.Offers()) != 1 {
		t.Fatalf("decline = %+v, %v", events, err)
	}
}
