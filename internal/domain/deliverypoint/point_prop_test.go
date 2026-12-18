package deliverypoint

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

var propStart = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

// propPointModel is the oracle of one DeliveryPointProfile: the counters the
// observations must have produced, the newest attempt instant, and which
// packages an event already told while a strike naming them stays open.
type propPointModel struct {
	p        *Profile
	counters [6]int // attempts, delivered, safePlaceUsed, notHome, access, other
	last     time.Time
	version  int64
	told     map[string]bool
	now      time.Time
}

// propObservation draws an observation, valid most of the time.
func propObservation(t *rapid.T) Observation {
	o := Observation{
		RouteID:        rapid.SampledFrom([]string{"route-1", "route-2", "route-3", "route-4", "route-5", "route-6", "route-7", "route-8"}).Draw(t, "route"),
		TrackingNumber: rapid.SampledFrom([]string{"TRK-1", "TRK-2", "TRK-3", "TRK-4", "TRK-5", "TRK-6", "TRK-7"}).Draw(t, "tn"),
		Outcome:        rapid.SampledFrom([]route.Outcome{route.OutcomeFailed, route.OutcomeFailed, route.OutcomeDelivered, route.OutcomeCollected}).Draw(t, "outcome"),
		At:             propStart.Add(time.Duration(rapid.IntRange(0, 150*24).Draw(t, "hours")) * time.Hour),
	}
	o.Detail = rapid.SampledFrom([]route.Detail{route.DetailNotHome, route.DetailNotHome, route.DetailAccessProblem, route.DetailOther, route.DetailSafePlaceUsed, ""}).Draw(t, "detail")
	switch rapid.IntRange(0, 11).Draw(t, "fault") {
	case 0:
		o.RouteID = "has space"
	case 1:
		o.TrackingNumber = ""
	case 2:
		o.At = time.Time{}
	case 3:
		o.Outcome = "LOST"
	}
	return o
}

func (o Observation) propValid() bool {
	return shared.ValidID(o.RouteID) && shared.ValidID(o.TrackingNumber) && o.Outcome.Valid() && o.Detail.Valid(o.Outcome) && !o.At.IsZero()
}

func (m *propPointModel) tally(o Observation) {
	m.counters[0]++
	switch {
	case o.Outcome == route.OutcomeDelivered:
		m.counters[1]++
		if o.Detail == route.DetailSafePlaceUsed {
			m.counters[2]++
		}
	case o.Detail == route.DetailNotHome:
		m.counters[3]++
	case o.Detail == route.DetailAccessProblem:
		m.counters[4]++
	default:
		m.counters[5]++
	}
}

// survivors is what the strikes held before the observation are once its expiry,
// the reset by a delivery and the ring eviction made room for its own strike
// have run: the strikes whose package names the told set is pruned to.
func (m *propPointModel) survivors(strikes []Strike, o Observation, ref time.Time) []Strike {
	cutoff := ref.AddDate(0, 0, -StrikeWindowDays)
	var kept []Strike
	for _, s := range strikes {
		if !s.At.Before(cutoff) {
			kept = append(kept, s)
		}
	}
	own := slices.ContainsFunc(kept, func(s Strike) bool { return s.RouteID == o.RouteID })
	if o.Outcome == route.OutcomeDelivered && !own {
		return nil
	}
	if _, counted := o.counted(); counted && !own && len(kept) >= MaxStrikes {
		return kept[1:] // the ring evicts its oldest strike to make room for this one
	}
	return kept
}

func (m *propPointModel) observe(t *rapid.T) {
	o := propObservation(t)
	// Observation OBS-1 (PBT.md): an attempt reported more than StrikeWindowDays
	// before the newest one seen is struck AFTER the expiry step of its own
	// Observe, so it counts (and can flag) until the next observation drops it.
	// Whether that is intended is the owner's call: the generator keeps reported
	// instants inside the window of the newest one.
	if floor := m.last.AddDate(0, 0, -StrikeWindowDays); !o.At.IsZero() && o.At.Before(floor) {
		o.At = floor
	}
	m.now = m.now.Add(time.Minute)
	before := m.p.Snapshot()
	events, err := m.p.Observe(o, m.now)
	if !o.propValid() {
		if !errors.Is(err, shared.ErrValidation) || len(events) != 0 || !reflect.DeepEqual(before, m.p.Snapshot()) {
			t.Fatalf("Observe(%+v) = %v, %v: an invalid observation must be refused and change nothing", o, events, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("Observe(%+v): %v", o, err)
	}
	m.version++
	m.tally(o)
	ref := o.At.UTC()
	if m.last.After(ref) {
		ref = m.last
	}
	m.last = ref
	// the told set keeps only the packages some surviving strike still names
	named := map[string]bool{}
	for _, s := range m.survivors(before.Strikes, o, ref) {
		for _, tn := range s.TrackingNumbers {
			named[tn] = true
		}
	}
	for tn := range m.told {
		if !named[tn] {
			delete(m.told, tn)
		}
	}
	m.checkStrikes(t, before.Strikes, o, ref)
	m.checkEvents(t, events, o.At.UTC())
}

// checkStrikes: a delivery never adds a strike and never drops one of its own
// route: after it the strikes are those that survived the window, or none when
// no surviving strike belongs to the delivering route (the point is fine again).
func (m *propPointModel) checkStrikes(t *rapid.T, before []Strike, o Observation, ref time.Time) {
	if o.Outcome != route.OutcomeDelivered {
		return
	}
	var want, got []string
	for _, s := range m.survivors(before, o, ref) {
		want = append(want, s.RouteID)
	}
	for _, s := range m.p.Snapshot().Strikes {
		got = append(got, s.RouteID)
	}
	if !slices.Equal(want, got) {
		t.Fatalf("after a delivery on %s the open strikes are %v, want %v", o.RouteID, got, want)
	}
}

// checkEvents: every DeliveryPointFlagged names 1..MaxEventPackages packages that
// an open strike names and no earlier event told while that strike stayed open,
// carries the number of open strikes, the flag reason and the attempt instant, and the events of one
// observation share no package.
func (m *propPointModel) checkEvents(t *rapid.T, events []shared.Event, at time.Time) {
	snap := m.p.Snapshot()
	open := map[string]bool{}
	for _, s := range snap.Strikes {
		for _, tn := range s.TrackingNumbers {
			open[tn] = true
		}
	}
	for _, e := range events {
		ev, ok := e.(DeliveryPointFlagged)
		if !ok || ev.AggregateVersion() != m.version || ev.SubjectID() != m.p.StopKey() || ev.Failures != m.p.OpenStrikes() || ev.Reason != m.p.FlagReason() ||
			len(ev.TrackingNumbers) < 1 || len(ev.TrackingNumbers) > MaxEventPackages || !ev.FlaggedAt.Equal(at) {
			t.Fatalf("event %+v does not match the profile (version %d, %d open strikes, reason %q)", e, m.version, m.p.OpenStrikes(), m.p.FlagReason())
		}
		for _, tn := range ev.TrackingNumbers {
			if !open[tn] || m.told[tn] {
				t.Fatalf("event tells %s, which is open=%v and already told=%v", tn, open[tn], m.told[tn])
			}
			m.told[tn] = true
		}
	}
}

// check holds after every action: counters, version and newest attempt agree
// with the model; the ring, the window and the flag follow ADR 0014; and the
// profile restores from its own snapshot unchanged.
func (m *propPointModel) check(t *rapid.T) {
	p := m.p
	got := [6]int{p.Attempts(), p.Delivered(), p.SafePlaceUsed(), p.FailedNotHome(), p.FailedAccess(), p.FailedOther()}
	if got != m.counters || p.Version() != m.version || !p.LastAttemptAt().Equal(m.last) {
		t.Fatalf("profile counters %v v%d last %v, model %v v%d last %v", got, p.Version(), p.LastAttemptAt(), m.counters, m.version, m.last)
	}
	snap := p.Snapshot()
	if len(snap.Strikes) > MaxStrikes || p.Flagged() != (len(snap.Strikes) >= FlagAfterStrikes) {
		t.Fatalf("%d open strikes with flag %v", len(snap.Strikes), p.Flagged())
	}
	routes := map[string]bool{}
	for _, s := range snap.Strikes {
		if routes[s.RouteID] || s.At.Before(m.last.AddDate(0, 0, -StrikeWindowDays)) {
			t.Fatalf("strike %+v repeats a route or is older than the %d-day window before %v", s, StrikeWindowDays, m.last)
		}
		routes[s.RouteID] = true
	}
	if m.version == 0 {
		return // a fresh profile is stored only once Observe made it version 1
	}
	back, err := Restore(snap)
	if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("snapshot does not restore unchanged: %v", err)
	}
}

// TestPointObservationsProp feeds a profile random observations (failures with
// and without a counted category, deliveries, collections, a few invalid ones)
// at random instants and checks the contract of ADR 0014 after every one: the
// counters are the tally of the accepted observations, an invalid observation
// changes nothing, strikes are one per route inside a 5-slot ring and a
// 60-day window, the flag is open exactly while two strikes are, an event names
// each package of an open strike once while that strike stays open, and the
// profile always restores from its own snapshot.
func TestPointObservationsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p, err := New("9f2c4a1e7b3d")
		if err != nil {
			t.Fatalf("new: %v", err)
		}
		m := &propPointModel{p: p, told: map[string]bool{}, now: propStart}
		t.Repeat(map[string]func(*rapid.T){"observe": m.observe, "observe2": m.observe, "": m.check})
	})
}

// TestNewAcceptsExactlyAddressStopKeysProp: New succeeds exactly for a valid
// stop key that is not a package-own "pkg:" stop, which never gets a profile.
func TestNewAcceptsExactlyAddressStopKeysProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		key := rapid.OneOf(
			rapid.StringMatching(`[0-9a-f]{12}`),
			rapid.SampledFrom([]string{"", "pkg:TRK-1", "pkg:", " padded", "tab\there", "nul\x00", "pkgx:1"}),
			rapid.StringMatching(`.{0,140}`),
		).Draw(t, "key")
		want := shared.ValidStopKey(key) && !strings.HasPrefix(key, "pkg:")
		p, err := New(key)
		if (err == nil) != want || (err != nil && (p != nil || !errors.Is(err, shared.ErrValidation))) {
			t.Fatalf("New(%q) = %v, %v, want accepted=%v", key, p, err, want)
		}
		if err == nil && (p.Version() != 0 || p.Attempts() != 0 || p.Flagged()) {
			t.Fatalf("New(%q) is not empty: %+v", key, p.Snapshot())
		}
	})
}

// FuzzRestoreSnapshotJSON: a persisted profile, however corrupt, never panics
// Restore; a refusal is an invalid-snapshot error; an accepted row has counters
// that add up, at most MaxStrikes strikes of distinct routes, a flag open exactly
// when FlagAfterStrikes strikes are, and snapshots back to itself.
func FuzzRestoreSnapshotJSON(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `null`,
		`{"StopKey":"9f2c4a1e7b3d","Attempts":1,"Delivered":1,"LastAttemptAt":"2026-11-02T09:00:00Z","Version":1}`,
		`{"StopKey":"9f2c4a1e7b3d","Attempts":2,"FailedNotHome":2,"Strikes":[{"RouteID":"route-1","TrackingNumbers":["TRK-1"],"Category":"NOT_HOME","At":"2026-11-02T09:00:00Z"},{"RouteID":"route-2","TrackingNumbers":["TRK-2"],"Category":"NOT_HOME","At":"2026-11-03T09:00:00Z","Told":["TRK-1"]}],"FlaggedAt":"2026-11-03T09:00:00Z","LastAttemptAt":"2026-11-03T09:00:00Z","Version":2}`,
		`{"StopKey":"pkg:TRK-1","Attempts":1,"Delivered":1,"LastAttemptAt":"2026-11-02T09:00:00Z","Version":1}`,
		`{"StopKey":"9f2c4a1e7b3d","Attempts":5,"Delivered":1,"LastAttemptAt":"2026-11-02T09:00:00Z","Version":1}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var s Snapshot
		if json.Unmarshal(raw, &s) != nil {
			t.Skip()
		}
		p, err := Restore(s)
		if err != nil {
			if !errors.Is(err, shared.ErrInvalidSnapshot) {
				t.Fatalf("a refusal is %v, want ErrInvalidSnapshot", err)
			}
			return
		}
		sum := int64(p.Delivered()) + int64(p.FailedNotHome()) + int64(p.FailedAccess()) + int64(p.FailedOther())
		if int64(p.Attempts()) != min(sum, shared.MaxInt32) || p.SafePlaceUsed() > p.Delivered() || p.OpenStrikes() > MaxStrikes || p.Flagged() != (p.OpenStrikes() >= FlagAfterStrikes) || p.Version() < 1 {
			t.Fatalf("accepted %+v", p.Snapshot())
		}
		snap := p.Snapshot()
		back, err := Restore(snap)
		if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
			t.Fatalf("an accepted row does not restore from its own snapshot: %v", err)
		}
	})
}
