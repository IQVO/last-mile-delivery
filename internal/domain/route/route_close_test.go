package route

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

var closedAt = t2.Add(30 * time.Minute)

func TestCloseMarksEveryUnattemptedPackageAndRaisesOneEventEach(t *testing.T) {
	r := started(t)
	_, err := r.RecordAttempt("TRK-2", wave.KindDelivery, OutcomeDelivered, "", "", t2, t2)
	wantNoErr(t, err)
	before := r.Version()
	now := closedAt.Add(time.Minute)
	events, err := r.Close("van broke down", closedAt, now)
	wantNoErr(t, err)
	assertState(t, r, StateClosed, before+1)
	h := shared.Header{Version: before + 1, At: now}
	want := []shared.Event{
		PackageNotAttempted{Header: h, RouteID: "route-1", WaveID: "wave-1", TrackingNumber: "TRK-1", StationNodeID: "node-ds-01", ClosedAt: closedAt, Reason: "van broke down"},
		PackageNotAttempted{Header: h, RouteID: "route-1", WaveID: "wave-1", TrackingNumber: "TRK-3", StationNodeID: "node-ds-01", ClosedAt: closedAt, Reason: "van broke down"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %+v\nwant %+v", events, want)
	}
	if got := r.NotAttempted(); !reflect.DeepEqual(got, []string{"TRK-1", "TRK-3"}) {
		t.Fatalf("NotAttempted = %v", got)
	}
	a, ok := r.AttemptOf("TRK-1")
	if !ok || a.Outcome != OutcomeNotAttempted || a.FailureReason != "" || a.Detail != "" || !a.At.Equal(closedAt) {
		t.Fatalf("attempt of TRK-1 = %+v %v", a, ok)
	}
	if d, _ := r.AttemptOf("TRK-2"); d.Outcome != OutcomeDelivered {
		t.Fatalf("the recorded attempt changed: %+v", d)
	}
	ev := events[0]
	if ev.EventName() != "PackageNotAttempted" || ev.Entity() != "route" || ev.SubjectID() != "route-1" {
		t.Fatalf("event identity = %s %s %s", ev.EventName(), ev.Entity(), ev.SubjectID())
	}
}

func TestCloseStoresTheClosingInstantInUTC(t *testing.T) {
	r := started(t)
	local := closedAt.In(time.FixedZone("x", -3*3600))
	events, err := r.Close("end of shift", local, closedAt)
	wantNoErr(t, err)
	if got := events[0].(PackageNotAttempted).ClosedAt; got.Location() != time.UTC || !got.Equal(closedAt) {
		t.Fatalf("closedAt = %v", got)
	}
}

func TestCloseRefusals(t *testing.T) {
	long := strings.Repeat("x", MaxCloseReason+1)
	cases := []struct {
		name   string
		build  func(*testing.T) *Route
		reason string
		at     time.Time
		target error
	}{
		{"from PLANNED", planned, "r", closedAt, shared.ErrIllegalTransition},
		{"from COMPLETED", completedRoute, "r", closedAt, shared.ErrIllegalTransition},
		{"from CLOSED", closedRoute, "r", closedAt, shared.ErrIllegalTransition},
		{"every package attempted (it completes instead)", func(t *testing.T) *Route { r := started(t); attemptAll(t, r); return r }, "r", closedAt, shared.ErrIllegalTransition},
		{"empty reason", started, "", closedAt, shared.ErrValidation},
		{"untrimmed reason", started, " r", closedAt, shared.ErrValidation},
		{"reason too long", started, long, closedAt, shared.ErrValidation},
		{"no instant", started, "r", time.Time{}, shared.ErrValidation},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := c.build(t)
			before, state, attempts := r.Version(), r.State(), len(r.Attempts())
			events, err := r.Close(c.reason, c.at, closedAt)
			wantIs(t, err, c.target)
			if events != nil || r.Version() != before || r.State() != state || len(r.Attempts()) != attempts {
				t.Fatal("a refused close changed the route")
			}
		})
	}
	r := started(t)
	_, err := r.Close(strings.Repeat("x", MaxCloseReason), closedAt, closedAt)
	wantNoErr(t, err)
}

func closedRoute(t *testing.T) *Route {
	t.Helper()
	r := started(t)
	_, err := r.Close("end of shift", closedAt, closedAt)
	wantNoErr(t, err)
	return r
}

func TestAClosedRouteTakesNoAttemptAndNoTransition(t *testing.T) {
	r := closedRoute(t)
	before := r.Version()
	_, err := r.RecordAttempt("TRK-1", wave.KindDelivery, OutcomeDelivered, "", "", t2, t2)
	wantIs(t, err, ErrRouteNotStarted)
	wantIs(t, r.Complete(), shared.ErrIllegalTransition)
	_, err = r.Start(t1, closedWave(t))
	wantIs(t, err, shared.ErrIllegalTransition)
	assertState(t, r, StateClosed, before)
}

func TestTheDriverCannotReportNotAttempted(t *testing.T) {
	r := started(t)
	_, err := r.RecordAttempt("TRK-1", wave.KindDelivery, OutcomeNotAttempted, "", "", t2, t2)
	wantIs(t, err, shared.ErrValidation)
	if OutcomeNotAttempted.Valid() {
		t.Fatal("NOT_ATTEMPTED is not a reportable outcome")
	}
}

func TestAStopWithANotAttemptedPackageHasNoOutcome(t *testing.T) {
	r := started(t)
	_, err := r.RecordAttempt("TRK-1", wave.KindDelivery, OutcomeDelivered, "", "", t2, t2)
	wantNoErr(t, err)
	_, err = r.RecordAttempt("TRK-3", wave.KindDelivery, OutcomeDelivered, "", "", t2, t2)
	wantNoErr(t, err)
	_, err = r.Close("end of shift", closedAt, closedAt)
	wantNoErr(t, err)
	assertOutcome(t, r, 1, "", false)
	assertOutcome(t, r, 2, OutcomeDelivered, true)
}

func TestClosedRouteRoundTrip(t *testing.T) {
	r := closedRoute(t)
	got, err := Restore(r.Snapshot())
	wantNoErr(t, err)
	if !reflect.DeepEqual(got.Snapshot(), r.Snapshot()) {
		t.Fatalf("round trip changed the route:\n got %+v\nwant %+v", got.Snapshot(), r.Snapshot())
	}
}

func notAttempted(tn string) Attempt {
	return Attempt{TrackingNumber: tn, Outcome: OutcomeNotAttempted, At: closedAt}
}

func TestRestoreOfClosedRoutes(t *testing.T) {
	closed := []Attempt{allAttempts()[0], notAttempted("TRK-2"), notAttempted("TRK-3")}
	if _, err := Restore(snapshotWith(StateClosed, closed)); err != nil {
		t.Fatalf("Restore of a closed route: %v", err)
	}
	corrupt := []struct {
		name string
		snap Snapshot
	}{
		{"closed with a missing attempt", snapshotWith(StateClosed, closed[:2])},
		{"closed without a not-attempted package", snapshotWith(StateClosed, allAttempts())},
		{"not attempted on an out-for-delivery route", snapshotWith(StateOutForDelivery, closed[:2])},
		{"not attempted on a completed route", snapshotWith(StateCompleted, closed)},
		{"not attempted with a reason", snapshotWith(StateClosed, []Attempt{allAttempts()[0], {TrackingNumber: "TRK-2", Outcome: OutcomeNotAttempted, FailureReason: "x", At: closedAt}, notAttempted("TRK-3")})},
		{"not attempted with a detail", snapshotWith(StateClosed, []Attempt{allAttempts()[0], {TrackingNumber: "TRK-2", Outcome: OutcomeNotAttempted, Detail: DetailOther, At: closedAt}, notAttempted("TRK-3")})},
	}
	for _, c := range corrupt {
		t.Run(c.name, func(t *testing.T) {
			_, err := Restore(c.snap)
			wantIs(t, err, shared.ErrInvalidSnapshot)
		})
	}
}

func TestClosedIsAValidStateAndNotAttemptedAStoredOutcome(t *testing.T) {
	if !StateClosed.Valid() {
		t.Fatal("CLOSED is a route state")
	}
	if !OutcomeNotAttempted.Stored() || !OutcomeDelivered.Stored() || !OutcomeFailed.Stored() || !OutcomeCollected.Stored() || Outcome("LOST").Stored() {
		t.Fatal("Stored is the reportable outcomes plus NOT_ATTEMPTED")
	}
}
