package repocontract

import (
	"context"
	"reflect"
	"testing"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
)

const (
	holdDate        = "2026-10-26"
	laterHoldDate   = "2026-10-28"
	labelAssignment = "a-label"
	otherAssignment = "a-other"
)

var holdCases = []named{
	{"save then get round-trips and replaces the hold of an assignment", holdRoundTrip},
	{"not before matches the assignment or a tracking number, latest wins", holdNotBefore},
	{"a package of an assignment has arrived by any of the three ties", holdAnyArrived},
	{"list waiting leaves out packages held past the latest service date", holdListWaiting},
	{"the locks are taken inside a unit of work", holdLocks},
}

func saveHold(t *testing.T, f Fixture, assignment, date string, numbers ...string) {
	t.Helper()
	noErr(t, f.Holds.Save(ctxb(), hold.Hold{AssignmentID: assignment, ChangeID: "c-" + assignment, NotBeforeDate: date, TrackingNumbers: numbers}))
}

func holdRoundTrip(t *testing.T, f Fixture) {
	_, err := f.Holds.Get(ctxb(), "a-1")
	wantErr(t, err, ports.ErrNotFound)
	saveHold(t, f, "a-1", holdDate, trk1)
	noErr(t, f.Holds.Save(ctxb(), hold.Hold{AssignmentID: "a-1", ChangeID: "c-2", NotBeforeDate: "2026-10-27"}))
	got, err := f.Holds.Get(ctxb(), "a-1")
	noErr(t, err)
	if got.ChangeID != "c-2" || got.NotBeforeDate != "2026-10-27" || len(got.TrackingNumbers) != 0 {
		t.Fatalf("hold = %+v", got)
	}
}

func holdNotBefore(t *testing.T, f Fixture) {
	saveHold(t, f, "a-1", holdDate, trk1)
	saveHold(t, f, "a-2", laterHoldDate, trk2)
	for _, c := range []struct{ tracking, assignment, want string }{
		{trk1, "", holdDate}, {trk3, "a-1", holdDate}, {trk1, "a-2", laterHoldDate}, {trk3, "", ""}, {trk3, "a-9", ""},
	} {
		got, err := f.Holds.NotBefore(ctxb(), c.tracking, c.assignment)
		noErr(t, err)
		if got != c.want {
			t.Fatalf("NotBefore(%q, %q) = %q, want %q", c.tracking, c.assignment, got, c.want)
		}
	}
}

func holdAnyArrived(t *testing.T, f Fixture) {
	noErr(t, f.Histories.Save(ctxb(), NewHistory(t, trk1, station1, 0)))
	noErr(t, f.PackageStops.Save(ctxb(), views.PackageStop{TrackingNumber: trk1, StopKey: stopKeyA, AssignmentID: labelAssignment}))
	own := NewHistory(t, trk1, station1, 0).AssignmentID()
	for _, c := range []struct {
		assignment string
		numbers    []string
		want       bool
	}{
		{labelAssignment, nil, true},
		{otherAssignment, []string{trk2, trk1}, true},
		{otherAssignment, []string{trk2}, false},
		{otherAssignment, nil, false},
		{own, nil, own != ""},
	} {
		got, err := f.Histories.AnyArrived(ctxb(), c.assignment, c.numbers)
		noErr(t, err)
		if got != c.want {
			t.Fatalf("AnyArrived(%q, %v) = %v, want %v", c.assignment, c.numbers, got, c.want)
		}
	}
}

func holdListWaiting(t *testing.T, f Fixture) {
	for _, tn := range []string{trk1, trk2, trk3} {
		noErr(t, f.Histories.Save(ctxb(), NewHistory(t, tn, station1, 0)))
	}
	noErr(t, f.PackageStops.Save(ctxb(), views.PackageStop{TrackingNumber: trk2, StopKey: stopKeyA, AssignmentID: labelAssignment}))
	saveHold(t, f, "a-number", holdDate, trk1)
	saveHold(t, f, labelAssignment, laterHoldDate)
	for latest, want := range map[string][]string{
		"":            {trk3},
		"2026-10-25":  {trk3},
		holdDate:      {trk1, trk3},
		laterHoldDate: {trk1, trk2, trk3},
	} {
		got, err := f.Histories.ListWaiting(ctxb(), station1, latest, 10)
		noErr(t, err)
		ids := []string{}
		for _, h := range got {
			ids = append(ids, h.TrackingNumber())
		}
		if !reflect.DeepEqual(ids, want) {
			t.Fatalf("latest %q: %v, want %v", latest, ids, want)
		}
	}
	// The held packages do not use up the limit.
	got, err := f.Histories.ListWaiting(ctxb(), station1, "", 1)
	noErr(t, err)
	if len(got) != 1 || got[0].TrackingNumber() != trk3 {
		t.Fatalf("limited = %v", got)
	}
}

func holdLocks(t *testing.T, f Fixture) {
	noErr(t, f.UoW.Do(ctxb(), func(ctx context.Context) error { return f.Holds.LockArrival(ctx) }))
	noErr(t, f.UoW.Do(ctxb(), func(ctx context.Context) error { return f.Holds.LockRequest(ctx) }))
}
