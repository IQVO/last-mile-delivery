package repocontract

import (
	"context"
	"reflect"
	"testing"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// savedPlannedRoute stores a PLANNED route of the partner in wave1 (the three
// packages of savedStartedRoute).
func savedPlannedRoute(t *testing.T, f Fixture, id route.ID, dsp partner.ID) *route.Route {
	t.Helper()
	w := NewWave(t, wave1, station1, "2026-10-24", 2)
	for _, in := range [][2]string{{trk1, stopKeyA}, {trk2, stopKeyA}, {trk3, stopKeyB}} {
		_, err := w.Induct(in[0], in[1], wave.KindDelivery, Now, Now)
		noErr(t, err)
	}
	noErr(t, w.CloseInduction())
	r, _, err := route.Plan(id, []route.Stop{{No: 1, TrackingNumbers: []string{trk1, trk2}}, {No: 2, TrackingNumbers: []string{trk3}}},
		route.Planning{Wave: w, Partner: NewPartner(t, dsp, station1)}, Now)
	noErr(t, err)
	noErr(t, f.Routes.Save(ctxb(), r))
	return r
}

// savePartner stores an ACTIVE partner and, when active is false, then
// deactivates it, one saved version per command as the service does.
func savePartner(t *testing.T, f Fixture, id partner.ID, active bool) {
	t.Helper()
	noErr(t, f.Partners.Save(ctxb(), NewPartner(t, id, station1)))
	if active {
		return
	}
	p, err := f.Partners.Get(ctxb(), id)
	noErr(t, err)
	noErr(t, p.Deactivate())
	noErr(t, f.Partners.Save(ctxb(), p))
}

// routeReleased proves a RELEASED route round-trips, holds no package of its
// wave and counts as done (ADR 0022).
func routeReleased(t *testing.T, f Fixture) {
	r := savedPlannedRoute(t, f, routeA, dspA)
	_, err := r.Release(route.ReleasePartnerDeactivated, Now)
	noErr(t, err)
	noErr(t, f.Routes.Save(ctxb(), r))
	got, err := f.Routes.Get(ctxb(), routeA)
	noErr(t, err)
	if !reflect.DeepEqual(got.Snapshot(), r.Snapshot()) || got.State() != route.StateReleased {
		t.Fatalf("snapshot = %+v, want %+v", got.Snapshot(), r.Snapshot())
	}
	if tns, err := f.Routes.PackagesInWave(ctxb(), wave1); err != nil || tns == nil || len(tns) != 0 {
		t.Fatalf("packages in wave = %#v, %v, want an empty list: a released route holds none", tns, err)
	}
	if n, err := f.Routes.CountUncompleted(ctxb(), wave1); err != nil || n != 0 {
		t.Fatalf("uncompleted = %d, %v, want 0", n, err)
	}
}

// routeListOfPartner proves the partner/state listing: only that partner,
// only that state, ascending, bounded, empty non-nil when none.
func routeListOfPartner(t *testing.T, f Fixture) {
	got, err := f.Routes.ListOfPartner(ctxb(), dspA, route.StatePlanned, 10)
	noErr(t, err)
	if got == nil || len(got) != 0 {
		t.Fatalf("no route: want an empty non-nil list, got %#v", got)
	}
	savedPlannedRoute(t, f, routeC, dspA)
	savedPlannedRoute(t, f, routeA, dspA)
	savedPlannedRoute(t, f, "route-5", dspB)
	savedStartedRoute(t, f, "route-2", "wave-2") // dsp-1, OUT_FOR_DELIVERY
	cases := []struct {
		name  string
		dsp   partner.ID
		state route.State
		limit int
		want  []route.ID
	}{
		{"planned of dsp-1", dspA, route.StatePlanned, 10, []route.ID{routeA, routeC}},
		{"bounded", dspA, route.StatePlanned, 1, []route.ID{routeA}},
		{"out for delivery", dspA, route.StateOutForDelivery, 10, []route.ID{"route-2"}},
		{"the other partner", dspB, route.StatePlanned, 10, []route.ID{"route-5"}},
		{"a state none is in", dspA, route.StateCompleted, 10, []route.ID{}},
	}
	for _, c := range cases {
		got, err := f.Routes.ListOfPartner(ctxb(), c.dsp, c.state, c.limit)
		noErr(t, err)
		if !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s: ListOfPartner = %v, want %v", c.name, got, c.want)
		}
	}
}

// routeListPlannedOfInactive proves the heal-pass listing: PLANNED routes of
// INACTIVE partners only, after the cursor, ascending, bounded.
func routeListPlannedOfInactive(t *testing.T, f Fixture) {
	savePartner(t, f, dspA, false)
	savePartner(t, f, dspB, true)
	savedPlannedRoute(t, f, routeC, dspA)
	savedPlannedRoute(t, f, routeA, dspA)
	savedPlannedRoute(t, f, "route-2", dspB)
	savedStartedRoute(t, f, "route-4", "wave-2") // dsp-1 but OUT_FOR_DELIVERY
	cases := []struct {
		after route.ID
		limit int
		want  []route.ID
	}{
		{"", 10, []route.ID{routeA, routeC}},
		{"", 1, []route.ID{routeA}},
		{routeA, 10, []route.ID{routeC}},
		{routeC, 10, []route.ID{}},
	}
	for _, c := range cases {
		got, err := f.Routes.ListPlannedOfInactivePartners(ctxb(), c.after, c.limit)
		noErr(t, err)
		if !reflect.DeepEqual(got, c.want) {
			t.Fatalf("after %q limit %d = %v, want %v", c.after, c.limit, got, c.want)
		}
	}
}

// routeTryLock proves TryLock takes a free route inside a unit of work and
// answers ErrNotFound for an unknown one.
func routeTryLock(t *testing.T, f Fixture) {
	savedPlannedRoute(t, f, routeA, dspA)
	noErr(t, f.UoW.Do(ctxb(), func(ctx context.Context) error {
		ok, err := f.Routes.TryLock(ctx, routeA)
		noErr(t, err)
		if !ok {
			t.Fatal("a free route must be locked")
		}
		_, err = f.Routes.TryLock(ctx, "nope")
		wantErr(t, err, ports.ErrNotFound)
		return nil
	}))
}

// The partner and route ids of the release cases.
const (
	dspA   partner.ID = "dsp-1"
	dspB   partner.ID = "dsp-2"
	routeA route.ID   = "route-1"
	routeC route.ID   = "route-3"
)
