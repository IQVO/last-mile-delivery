package route

import (
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

func TestReleaseMovesPlannedToReleasedAndRaisesRouteReleased(t *testing.T) {
	r := planned(t)
	before := r.Version()
	now := t2.Add(time.Minute)
	events, err := r.Release(ReleasePartnerDeactivated, now)
	wantNoErr(t, err)
	assertState(t, r, StateReleased, before+1)
	want := []shared.Event{RouteReleased{
		Header: shared.Header{Version: before + 1, At: now}, RouteID: "route-1", WaveID: "wave-1", DSPID: r.DSPID(),
		StationNodeID: "node-ds-01", TrackingNumbers: r.Packages(), Reason: ReleasePartnerDeactivated,
	}}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %+v\nwant %+v", events, want)
	}
	ev := events[0]
	if ev.EventName() != "RouteReleased" || ev.Entity() != "route" || ev.SubjectID() != "route-1" {
		t.Fatalf("event identity = %s %s %s", ev.EventName(), ev.Entity(), ev.SubjectID())
	}
	if len(r.Attempts()) != 0 || !r.HasPackage("TRK-1") {
		t.Fatalf("a released route keeps its stops and has no attempt: %+v", r.Snapshot())
	}
}

func TestReleaseRefusesEveryStateButPlanned(t *testing.T) {
	out := started(t)
	rel := planned(t)
	_, err := rel.Release(ReleasePartnerDeactivated, t2)
	wantNoErr(t, err)
	for name, r := range map[string]*Route{"out for delivery": out, "completed": completedRoute(t), "released": rel} {
		before := r.Version()
		if _, err := r.Release(ReleasePartnerDeactivated, t2); err == nil {
			t.Fatalf("%s: Release succeeded", name)
		} else {
			wantIs(t, err, shared.ErrIllegalTransition)
		}
		if r.Version() != before {
			t.Fatalf("%s: version moved on a refusal", name)
		}
	}
}

func TestReleaseRefusesAnUnknownReason(t *testing.T) {
	r := planned(t)
	_, err := r.Release("BORED", t2)
	wantIs(t, err, shared.ErrValidation)
	assertState(t, r, StatePlanned, 1)
	if !ReleasePartnerDeactivated.Valid() || ReleaseReason("").Valid() {
		t.Fatal("ReleaseReason.Valid")
	}
}

func TestReleasedSnapshotRestoresAndRefusesAttempts(t *testing.T) {
	r := planned(t)
	_, err := r.Release(ReleasePartnerDeactivated, t2)
	wantNoErr(t, err)
	got, err := Restore(r.Snapshot())
	wantNoErr(t, err)
	if !reflect.DeepEqual(got.Snapshot(), r.Snapshot()) || !StateReleased.Valid() {
		t.Fatalf("restore = %+v", got.Snapshot())
	}
	s := r.Snapshot()
	s.Attempts = []Attempt{{TrackingNumber: "TRK-1", Outcome: OutcomeDelivered, At: t2}}
	if _, err := Restore(s); err == nil {
		t.Fatal("a RELEASED route with an attempt restored")
	}
}
