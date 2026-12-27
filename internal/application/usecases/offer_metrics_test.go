package usecases_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

type offerSpy struct{ got []string }

func (s *offerSpy) OfferClosed(_ context.Context, outcome string) { s.got = append(s.got, outcome) }
func (s *offerSpy) RouteUncovered(_ context.Context, reason string) {
	s.got = append(s.got, reason)
}
func (s *offerSpy) PlanToAccept(_ context.Context, d time.Duration) {
	s.got = append(s.got, d.String())
}

// The offer metrics of ADR 0025: one count per ended offer and uncovered route,
// and the time from planning to acceptance; a refused command counts nothing.
func TestOfferMetricsAreRecorded(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	spy := &offerSpy{}
	e.deps.OfferMetrics = spy
	e.station(t, "node-ds-01")
	w := e.wave(t, 1, 5)
	e.label(t, "l-1", "TRK-1", "stop-1")
	e.label(t, "l-2", "TRK-2", "stop-2")
	e.arrive(t, "a-1", "TRK-1", "TRK-2")
	dsp1, dsp2 := partner.ID(e.partner(t, 5).DSPID), partner.ID(e.partner(t, 5).DSPID)
	_, err := usecases.NewCloseInduction(e.deps).Execute(ctx, wave.ID(w.WaveID))
	noErr(t, err)

	planAndOffer := func(tn string, ranked ...partner.ID) (route.ID, route.OfferID) {
		v, err := usecases.NewPlanRoute(e.deps).Execute(ctx, usecases.PlanRouteCommand{
			WaveID: wave.ID(w.WaveID), Unassigned: true, Stops: []route.Stop{{No: 1, TrackingNumbers: []string{tn}}},
		})
		noErr(t, err)
		id := route.ID(v.RouteID)
		v, err = usecases.NewOfferRoute(e.deps).Execute(ctx, usecases.OfferRouteCommand{RouteID: id, Ranked: ranked, TTL: time.Hour})
		noErr(t, err)
		return id, route.OfferID(v.Offers[0].OfferID)
	}

	id, offer := planAndOffer("TRK-1", dsp1, dsp2)
	v, err := usecases.NewDeclineOffer(e.deps).Execute(ctx, id, offer)
	noErr(t, err)
	e.clock.Set(t0.Add(90 * time.Second))
	_, err = usecases.NewAcceptOffer(e.deps).Execute(ctx, id, route.OfferID(v.Offers[1].OfferID))
	noErr(t, err)
	_, err = usecases.NewAcceptOffer(e.deps).Execute(ctx, id, offer)
	wantIs(t, err, route.ErrOfferNotOpen)

	planAndOffer("TRK-2", dsp1)
	e.clock.Set(t0.Add(2 * time.Hour))
	_, err = usecases.NewExpireRouteOffers(e.deps).Execute(ctx, 10)
	noErr(t, err)

	want := []string{"declined", "accepted", "1m30s", "expired", "EXHAUSTED"}
	if !reflect.DeepEqual(spy.got, want) {
		t.Fatalf("metrics = %v, want %v", spy.got, want)
	}
}
