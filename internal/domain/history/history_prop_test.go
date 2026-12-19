package history

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

var propAt = time.Date(2026, 10, 24, 6, 0, 0, 0, time.UTC)

// propHistoryModel is the oracle of one PackageAttemptHistory: the status, the
// failed attempts and the version the documented rules say it holds. The
// identity (tracking number, station, assignment, arrival) is the Arrive input,
// written down as literals and never read back from the aggregate.
type propHistoryModel struct {
	h       *History
	cov     *modelCoverage
	status  Status
	failed  int
	version int64
	now     time.Time
}

const (
	propTN         = "TRK-1"
	propStation    = "node-ds-01"
	propAssignment = "asg-1"
)

func propIsAny(err error, want []error) bool {
	return err != nil && slices.ContainsFunc(want, func(w error) bool { return errors.Is(err, w) })
}

// propDeferred and propReturned are the events the documented rules predict at
// version v and instant now.
func propDeferred(v int64, now time.Time) shared.Event {
	return PackageInductionDeferred{Header: shared.Header{Version: v, At: now}, TrackingNumber: propTN, AssignmentID: propAssignment}
}

func propReturned(v int64, now time.Time) shared.Event {
	return PackageReturnInitiated{Header: shared.Header{Version: v, At: now}, TrackingNumber: propTN}
}

// step runs one command and compares it with the model: want lists the
// sentinels the command breaks (any one is an acceptable refusal, which must
// change nothing and raise nothing); empty means it must succeed at version+1
// raising exactly the events expect builds from the model (whole values).
func (m *propHistoryModel) step(t *rapid.T, name string, run func(time.Time) ([]shared.Event, error), want []error, expect func(int64, time.Time) []shared.Event, accept func()) {
	m.now = m.now.Add(time.Minute)
	before := m.h.Snapshot()
	got, err := run(m.now)
	if len(want) > 0 {
		if !propIsAny(err, want) {
			t.Fatalf("%s: got %v, want one of %v", name, err, want)
		}
		if len(got) != 0 || !reflect.DeepEqual(before, m.h.Snapshot()) {
			t.Fatalf("%s: a refused command raised %d events or changed the history", name, len(got))
		}
		m.cov.ran("refused:" + name)
		return
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	m.version++
	if wantEvents := expect(m.version, m.now); !reflect.DeepEqual(got, wantEvents) {
		t.Fatalf("%s: raised %+v, want %+v", name, got, wantEvents)
	}
	accept()
	m.cov.ran("ok:" + name)
}

func propNone(int64, time.Time) []shared.Event { return nil }

func (m *propHistoryModel) place(t *rapid.T) {
	var want []error
	if m.status != StatusAtStation {
		want = append(want, shared.ErrIllegalTransition)
	}
	m.step(t, "Place", func(time.Time) ([]shared.Event, error) { return nil, m.h.Place() }, want, propNone, func() { m.status = StatusInducted })
}

func (m *propHistoryModel) unplace(t *rapid.T) {
	var want []error
	if m.status != StatusInducted {
		want = append(want, shared.ErrIllegalTransition)
	}
	m.step(t, "Unplace", m.h.Unplace, want, func(v int64, now time.Time) []shared.Event { return []shared.Event{propDeferred(v, now)} }, func() { m.status = StatusAtStation })
}

func (m *propHistoryModel) fail(t *rapid.T) {
	placed := rapid.Bool().Draw(t, "placed")
	if got, want := m.h.WouldReturn(), m.failed+1 >= MaxFailedAttempts; got != want {
		t.Fatalf("WouldReturn = %v with %d failed attempts", got, m.failed)
	}
	var want []error
	if m.status != StatusInducted {
		want = append(want, shared.ErrIllegalTransition)
	}
	expect, next := func(v int64, now time.Time) []shared.Event { return []shared.Event{propDeferred(v, now)} }, StatusAtStation
	switch {
	case m.failed+1 >= MaxFailedAttempts:
		expect, next = func(v int64, now time.Time) []shared.Event { return []shared.Event{propReturned(v, now)} }, StatusReturnInitiated
	case placed:
		expect, next = propNone, StatusInducted
	}
	m.step(t, "RecordFailure", func(now time.Time) ([]shared.Event, error) { return m.h.RecordFailure(placed, now) }, want, expect, func() {
		m.failed++
		m.status = next
	})
}

func (m *propHistoryModel) deliver(t *rapid.T) {
	var want []error
	switch m.status {
	case StatusInducted:
	case StatusDelivered:
		want = append(want, shared.ErrAlreadyDelivered)
	default:
		want = append(want, shared.ErrIllegalTransition)
	}
	m.step(t, "RecordDelivered", func(time.Time) ([]shared.Event, error) { return nil, m.h.RecordDelivered() }, want, propNone, func() { m.status = StatusDelivered })
}

// check holds after every action: the history agrees with the model (identity
// included), a package returns exactly when its third attempt failed, and the
// history restores from its own snapshot unchanged, also when the persisted
// arrival instant comes back in another zone.
func (m *propHistoryModel) check(t *rapid.T) {
	h := m.h
	want := Snapshot{
		TrackingNumber: propTN, StationNodeID: propStation, AssignmentID: propAssignment, FailedAttempts: m.failed,
		Status: m.status, ArrivedAt: propAt, Version: m.version,
	}
	got := Snapshot{
		TrackingNumber: h.TrackingNumber(), StationNodeID: h.StationNodeID(), AssignmentID: h.AssignmentID(), FailedAttempts: h.FailedAttempts(),
		Status: h.Status(), ArrivedAt: h.ArrivedAt(), Version: h.Version(),
	}
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(h.Snapshot(), want) {
		t.Fatalf("history %+v (snapshot %+v), model %+v", got, h.Snapshot(), want)
	}
	if h.FailedAttempts() > MaxFailedAttempts || (h.Status() == StatusReturnInitiated) != (h.FailedAttempts() == MaxFailedAttempts) {
		t.Fatalf("%d failed attempts in %s", h.FailedAttempts(), h.Status())
	}
	snap := h.Snapshot()
	back, err := Restore(snap)
	if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("snapshot does not restore unchanged: %v", err)
	}
	zoned := snap
	zoned.ArrivedAt = snap.ArrivedAt.In(time.FixedZone("BRT", -3*3600))
	back, err = Restore(zoned)
	if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("a snapshot read back in another zone does not restore to the UTC one: %v", err)
	}
}

func (m *propHistoryModel) states() []string {
	return []string{string(m.status), fmt.Sprintf("failed=%d", m.failed)}
}

func runHistoryModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		placed := rapid.Bool().Draw(t, "placed")
		h, events, err := Arrive(propTN, propStation, propAssignment, placed, propAt, propAt)
		m := &propHistoryModel{h: h, cov: cov, status: StatusInducted, version: 1, now: propAt}
		var wantEvents []shared.Event
		if !placed {
			m.status, wantEvents = StatusAtStation, []shared.Event{propDeferred(1, propAt)}
		}
		if err != nil || !reflect.DeepEqual(events, wantEvents) {
			t.Fatalf("arrive: %v, %+v, %v", h, events, err)
		}
		cov.repeat(t, map[string]func(*rapid.T){
			"place": m.place, "unplace": m.unplace, "fail": m.fail, "fail2": m.fail, "deliver": m.deliver,
		}, m.check, m.states)
	})
}

// TestHistoryModelProp drives a package from its arrival through random place /
// unplace / failed attempt / delivered commands, valid and invalid, and checks
// every outcome against the documented rules: the third failed attempt (and
// only it) returns the package, DELIVERED and RETURN_INITIATED are terminal, a
// second delivery is ErrAlreadyDelivered, a package that waits raises
// PackageInductionDeferred (the whole event, assignment id included), refused
// commands change nothing and raise nothing, and the history always restores
// from its own snapshot.
func TestHistoryModelProp(t *testing.T) { runHistoryModel(t, nil) }

// TestHistoryModelPropCoverage: at rapid's default 100 checks the generator
// reaches every status, every failure count, and both the accepted and the
// refused outcome of every command.
func TestHistoryModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runHistoryModel(t, cov)
	for _, c := range []string{"Place", "Unplace", "RecordFailure", "RecordDelivered"} {
		cov.declare("ok:" + c)
		cov.declare("refused:" + c)
	}
	cov.require(t, string(StatusAtStation), string(StatusInducted), string(StatusDelivered), string(StatusReturnInitiated), "failed=1", "failed=2", "failed=3")
}

// TestArriveAcceptsExactlyValidArrivalsProp: Arrive succeeds exactly when the
// tracking number and the station are valid ids, the assignment id is empty or
// a trimmed text of at most MaxAssignmentID characters and the arrival instant
// is set; a success is version 1, INDUCTED without an event when a wave took
// the package and AT_STATION with PackageInductionDeferred when none did.
func TestArriveAcceptsExactlyValidArrivalsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tn := rapid.SampledFrom([]string{"TRK-1", "TRK-1", "", "has space", "-lead"}).Draw(t, "tn")
		station := rapid.SampledFrom([]string{"node-ds-01", "node-ds-01", "", "a/b"}).Draw(t, "station")
		assignment := rapid.SampledFrom([]string{"", "asg-1", " padded", strings.Repeat("a", MaxAssignmentID), strings.Repeat("a", MaxAssignmentID+1), "tab\t"}).Draw(t, "assignment")
		at := rapid.SampledFrom([]time.Time{propAt, {}}).Draw(t, "at")
		placed := rapid.Bool().Draw(t, "placed")
		valid := shared.ValidID(tn) && shared.ValidID(station) && (assignment == "" || shared.ValidTextN(assignment, MaxAssignmentID)) && !at.IsZero()
		h, events, err := Arrive(tn, station, assignment, placed, at, propAt)
		if !valid {
			if h != nil || len(events) != 0 || !errors.Is(err, shared.ErrValidation) {
				t.Fatalf("Arrive(%q, %q, %q, %v) = %v, %v, %v, want a validation refusal", tn, station, assignment, at, h, events, err)
			}
			return
		}
		wantStatus, wantEvents := StatusInducted, 0
		if !placed {
			wantStatus, wantEvents = StatusAtStation, 1
		}
		if err != nil || h.Version() != 1 || h.FailedAttempts() != 0 || h.Status() != wantStatus || len(events) != wantEvents {
			t.Fatalf("Arrive(%q, %q, %q, placed=%v) = %v, %v, %v", tn, station, assignment, placed, h, events, err)
		}
	})
}

// FuzzRestoreSnapshotJSON: a persisted history, however corrupt, never panics
// Restore; a refusal is an invalid-snapshot error; an accepted row has 0 to
// MaxFailedAttempts failures, is RETURN_INITIATED exactly when it holds
// MaxFailedAttempts, and snapshots back to itself and restores again.
func FuzzRestoreSnapshotJSON(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `null`,
		`{"TrackingNumber":"TRK-1","StationNodeID":"node-ds-01","AssignmentID":"asg-1","FailedAttempts":1,"Status":"INDUCTED","ArrivedAt":"2026-10-24T06:00:00Z","Version":3}`,
		`{"TrackingNumber":"TRK-1","StationNodeID":"node-ds-01","FailedAttempts":3,"Status":"RETURN_INITIATED","ArrivedAt":"2026-10-24T06:00:00Z","Version":5}`,
		`{"TrackingNumber":"TRK-1","StationNodeID":"node-ds-01","FailedAttempts":3,"Status":"AT_STATION","ArrivedAt":"2026-10-24T06:00:00Z","Version":5}`,
		`{"TrackingNumber":"TRK-1","StationNodeID":"node-ds-01","FailedAttempts":-1,"Status":"DELIVERED","ArrivedAt":"2026-10-24T06:00:00Z","Version":1}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var s Snapshot
		if json.Unmarshal(raw, &s) != nil {
			t.Skip()
		}
		h, err := Restore(s)
		if err != nil {
			if !errors.Is(err, shared.ErrInvalidSnapshot) {
				t.Fatalf("a refusal is %v, want ErrInvalidSnapshot", err)
			}
			return
		}
		if h.FailedAttempts() < 0 || h.FailedAttempts() > MaxFailedAttempts || (h.Status() == StatusReturnInitiated) != (h.FailedAttempts() == MaxFailedAttempts) || h.Version() < 1 {
			t.Fatalf("accepted a history in %s with %d failures at version %d", h.Status(), h.FailedAttempts(), h.Version())
		}
		snap := h.Snapshot()
		back, err := Restore(snap)
		if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
			t.Fatalf("an accepted row does not restore from its own snapshot: %v", err)
		}
	})
}
