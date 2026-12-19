package deliverypoint

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// pmStrike is the model of one open strike: a route that failed at the point
// with a counted category, the packages of that visit, and which of them an
// event already carried.
type pmStrike struct {
	route    string
	packages []string
	category Category
	at       time.Time
	told     []string
}

// pmModel is an independent model of one DeliveryPointProfile (ADR 0014,
// ADR 0018): plain counters, a list of strikes, the flag instant and the newest
// attempt instant. It never reads the profile's state to predict the next one.
type pmModel struct {
	p        *Profile
	cov      *modelCoverage
	stopKey  string
	attempts int
	outcome  map[string]int // DELIVERED, SAFE_PLACE, NOT_HOME, ACCESS_PROBLEM, OTHER
	strikes  []pmStrike
	flagged  time.Time
	last     time.Time
	version  int64
	now      time.Time
}

// pmValid is the documented validity of an observation: valid ids, a driver
// outcome, a detail allowed for it, and an instant.
func pmValid(o Observation) bool {
	details := map[route.Outcome][]route.Detail{
		route.OutcomeDelivered: {"", route.DetailSafePlaceUsed},
		route.OutcomeFailed:    {"", route.DetailNotHome, route.DetailAccessProblem, route.DetailOther},
		route.OutcomeCollected: {""},
	}
	allowed, known := details[o.Outcome]
	return shared.ValidID(o.RouteID) && shared.ValidID(o.TrackingNumber) && known && slices.Contains(allowed, o.Detail) && !o.At.IsZero()
}

// pmCategory is the strike category of an attempt: only FAILED with NOT_HOME
// or ACCESS_PROBLEM counts.
func pmCategory(o Observation) (Category, bool) {
	if o.Outcome != route.OutcomeFailed {
		return "", false
	}
	switch o.Detail {
	case route.DetailNotHome:
		return CategoryNotHome, true
	case route.DetailAccessProblem:
		return CategoryAccessProblem, true
	}
	return "", false
}

// pmDraw draws an observation relative to the newest attempt seen: on it, hours
// or days after it, and back to exactly StrikeWindowDays before it (the window
// boundary), with one broken field in some draws.
func (m *pmModel) pmDraw(t *rapid.T) Observation {
	o := Observation{
		RouteID:        rapid.SampledFrom([]string{"route-1", "route-2", "route-3", "route-4", "route-5", "route-6", "route-7"}).Draw(t, "route"),
		TrackingNumber: rapid.SampledFrom([]string{"TRK-1", "TRK-2", "TRK-3", "TRK-4", "TRK-5", "TRK-6", "TRK-7", "TRK-8"}).Draw(t, "tn"),
		Outcome:        rapid.SampledFrom([]route.Outcome{route.OutcomeFailed, route.OutcomeFailed, route.OutcomeFailed, route.OutcomeFailed, route.OutcomeFailed, route.OutcomeDelivered, route.OutcomeCollected}).Draw(t, "outcome"),
	}
	switch o.Outcome {
	case route.OutcomeFailed:
		o.Detail = rapid.SampledFrom([]route.Detail{route.DetailNotHome, route.DetailNotHome, route.DetailAccessProblem, route.DetailOther, ""}).Draw(t, "detail")
	case route.OutcomeDelivered:
		o.Detail = rapid.SampledFrom([]route.Detail{"", route.DetailSafePlaceUsed}).Draw(t, "detail")
	}
	base := m.last
	if base.IsZero() {
		base = propStart
	}
	window := StrikeWindowDays * 24 * time.Hour
	// -window is the boundary that still counts; -window - 1h and -window - 20 days are reported more than
	// the window before the newest attempt and must not open a strike.
	o.At = base.Add(rapid.SampledFrom([]time.Duration{0, 0, time.Hour, time.Hour, 24 * time.Hour, 24 * time.Hour, 20 * 24 * time.Hour, window, window + time.Hour, -time.Hour, -window, -window - time.Hour, -window - 20*24*time.Hour}).Draw(t, "offset"))
	switch rapid.IntRange(0, 29).Draw(t, "fault") {
	case 0:
		o.RouteID = "has space"
	case 1:
		o.TrackingNumber = ""
	case 2:
		o.At = time.Time{}
	case 3:
		o.Outcome = rapid.SampledFrom([]route.Outcome{"LOST", route.OutcomeNotAttempted}).Draw(t, "badOutcome")
	case 4:
		o.Detail = rapid.SampledFrom([]route.Detail{route.DetailSafePlaceUsed, route.DetailNotHome, "BOGUS"}).Draw(t, "badDetail")
	}
	return o
}

func (m *pmModel) toldAnywhere(tn string) bool {
	return slices.ContainsFunc(m.strikes, func(s pmStrike) bool { return slices.Contains(s.told, tn) })
}

// apply is ADR 0014 step by step on the model; it returns the predicted events.
func (m *pmModel) apply(o Observation, now time.Time) []shared.Event {
	at := o.At.UTC()
	ref := at
	if m.last.After(ref) {
		ref = m.last
	}
	m.expire(ref)
	m.tally(o)
	own := m.strike(o, at, ref)
	// 4. a delivery by a route with no open strike clears the point
	if o.Outcome == route.OutcomeDelivered && own < 0 {
		if len(m.strikes) > 0 {
			m.cov.ran("reset-by-delivery")
		}
		m.strikes, m.flagged = nil, time.Time{}
	}
	m.last = ref
	m.version++
	return m.flag(at, now)
}

// expire: 1. strikes older than the window measured from the newest attempt
// expire, and the flag closes below FlagAfterStrikes.
func (m *pmModel) expire(ref time.Time) {
	kept := m.strikes[:0:0]
	for _, s := range m.strikes {
		if !s.at.Before(ref.AddDate(0, 0, -StrikeWindowDays)) {
			kept = append(kept, s)
		} else {
			m.cov.ran("expired")
		}
	}
	m.strikes = kept
	if len(m.strikes) < FlagAfterStrikes {
		m.flagged = time.Time{}
	}
}

// tally: 2. every attempt is counted once, by outcome and detail.
func (m *pmModel) tally(o Observation) {
	m.attempts++
	switch {
	case o.Outcome == route.OutcomeDelivered:
		m.outcome["DELIVERED"]++
		if o.Detail == route.DetailSafePlaceUsed {
			m.outcome["SAFE_PLACE"]++
		}
	case o.Detail == route.DetailNotHome, o.Detail == route.DetailAccessProblem:
		m.outcome[string(o.Detail)]++
	default:
		m.outcome["OTHER"]++
	}
}

// strike: 3. a counted failure opens a strike for its route or joins it. It
// returns the index of the route's strike that was open before (-1: none).
func (m *pmModel) strike(o Observation, at, ref time.Time) int {
	own := slices.IndexFunc(m.strikes, func(s pmStrike) bool { return s.route == o.RouteID })
	c, counted := pmCategory(o)
	switch {
	case !counted:
	case own >= 0:
		if s := &m.strikes[own]; !slices.Contains(s.packages, o.TrackingNumber) && len(s.packages) < MaxStrikePackages {
			s.packages = append(s.packages, o.TrackingNumber)
			m.cov.ran("joined-strike")
		}
	case at.Before(ref.AddDate(0, 0, -StrikeWindowDays)):
		// older than the window from the newest attempt: it does not count (ADR 0014, ADR 0018)
		m.cov.ran("backdated-not-struck")
	default:
		m.strikes = append(m.strikes, pmStrike{route: o.RouteID, packages: []string{o.TrackingNumber}, category: c, at: at})
		if len(m.strikes) > MaxStrikes {
			m.strikes = m.strikes[1:]
			m.cov.ran("ring-evicted")
		}
	}
	return own
}

// flag: while FlagAfterStrikes strikes are open the flag is open (from the
// first instant it opened); the packages no event carried yet are told, in
// strike order, MaxEventPackages per event.
func (m *pmModel) flag(at, now time.Time) []shared.Event {
	if len(m.strikes) < FlagAfterStrikes {
		return nil
	}
	if m.flagged.IsZero() {
		m.flagged = at
	}
	var fresh []string
	for _, s := range m.strikes {
		for _, tn := range s.packages {
			if !m.toldAnywhere(tn) && !slices.Contains(fresh, tn) {
				fresh = append(fresh, tn)
			}
		}
	}
	for i := range m.strikes {
		s := &m.strikes[i]
		var add []string
		for _, tn := range s.packages {
			if !slices.Contains(s.told, tn) && (slices.Contains(fresh, tn) || m.toldAnywhere(tn)) {
				add = append(add, tn)
			}
		}
		s.told = append(s.told, add...)
	}
	reason := CategoryNotHome
	if slices.ContainsFunc(m.strikes, func(s pmStrike) bool { return s.category == CategoryAccessProblem }) {
		reason = CategoryAccessProblem
	}
	var events []shared.Event
	for len(fresh) > 0 {
		n := min(len(fresh), MaxEventPackages)
		events = append(events, DeliveryPointFlagged{
			Header: shared.Header{Version: m.version, At: now}, StopKey: m.stopKey, Reason: reason, Failures: len(m.strikes),
			TrackingNumbers: slices.Clone(fresh[:n]), FlaggedAt: at,
		})
		fresh = fresh[n:]
	}
	if len(events) > 1 {
		m.cov.ran("events>1")
	}
	return events
}

func (m *pmModel) observe(t *rapid.T) { m.observeOne(t, m.pmDraw(t)) }

// visit is one route failing at the point with several packages at once (a
// shared address): 2 to 6 distinct packages, one counted category, one
// instant. It is what makes one flag tell more than MaxEventPackages packages.
func (m *pmModel) visit(t *rapid.T) {
	o := m.pmDraw(t)
	o.Outcome = route.OutcomeFailed
	o.Detail = rapid.SampledFrom([]route.Detail{route.DetailNotHome, route.DetailAccessProblem}).Draw(t, "visitDetail")
	pool := []string{"TRK-1", "TRK-2", "TRK-3", "TRK-4", "TRK-5", "TRK-6", "TRK-7", "TRK-8"}
	for _, i := range rapid.Permutation(pool).Draw(t, "visitPackages")[:rapid.IntRange(2, 6).Draw(t, "visitSize")] {
		o.TrackingNumber = i
		m.observeOne(t, o)
	}
}

func (m *pmModel) observeOne(t *rapid.T, o Observation) {
	m.now = m.now.Add(time.Minute)
	before := m.p.Snapshot()
	events, err := m.p.Observe(o, m.now)
	if !pmValid(o) {
		if !errors.Is(err, shared.ErrValidation) || len(events) != 0 || !reflect.DeepEqual(before, m.p.Snapshot()) {
			t.Fatalf("Observe(%+v) = %v, %v: an invalid observation must be refused and change nothing", o, events, err)
		}
		m.cov.ran("refused:Observe")
		return
	}
	if err != nil {
		t.Fatalf("Observe(%+v): %v", o, err)
	}
	want := m.apply(o, m.now)
	if len(events) != len(want) || (len(want) > 0 && !reflect.DeepEqual(events, want)) {
		t.Fatalf("Observe(%+v) raised %+v, model %+v", o, events, want)
	}
	m.cov.ran("ok:Observe:" + string(o.Outcome))
}

// snapshot is the profile the model predicts, in its persisted form.
func (m *pmModel) snapshot() Snapshot {
	var strikes []Strike
	for _, s := range m.strikes {
		strikes = append(strikes, Strike{RouteID: s.route, TrackingNumbers: slices.Clone(s.packages), Category: s.category, At: s.at, Told: slices.Clone(s.told)})
	}
	return Snapshot{
		StopKey: m.stopKey, Attempts: m.attempts, Delivered: m.outcome["DELIVERED"], SafePlaceUsed: m.outcome["SAFE_PLACE"],
		FailedNotHome: m.outcome["NOT_HOME"], FailedAccess: m.outcome["ACCESS_PROBLEM"], FailedOther: m.outcome["OTHER"],
		Strikes: strikes, FlaggedAt: m.flagged, LastAttemptAt: m.last, Version: m.version,
	}
}

// pmView is what the profile shows through its getters.
type pmView struct {
	StopKey                                                         string
	Attempts, Delivered, SafePlace, NotHome, Access, Other, Strikes int
	Flagged                                                         bool
	FlaggedAt, Last                                                 time.Time
	Reason                                                          Category
	Version                                                         int64
}

func pmViewOf(p *Profile) pmView {
	return pmView{
		StopKey: p.StopKey(), Attempts: p.Attempts(), Delivered: p.Delivered(), SafePlace: p.SafePlaceUsed(), NotHome: p.FailedNotHome(),
		Access: p.FailedAccess(), Other: p.FailedOther(), Strikes: p.OpenStrikes(), Flagged: p.Flagged(), FlaggedAt: p.FlaggedAt(),
		Last: p.LastAttemptAt(), Reason: p.FlagReason(), Version: p.Version(),
	}
}

func (m *pmModel) view() pmView {
	reason := Category("")
	if !m.flagged.IsZero() {
		reason = CategoryNotHome
		if slices.ContainsFunc(m.strikes, func(s pmStrike) bool { return s.category == CategoryAccessProblem }) {
			reason = CategoryAccessProblem
		}
	}
	s := m.snapshot()
	return pmView{
		StopKey: s.StopKey, Attempts: s.Attempts, Delivered: s.Delivered, SafePlace: s.SafePlaceUsed, NotHome: s.FailedNotHome,
		Access: s.FailedAccess, Other: s.FailedOther, Strikes: len(s.Strikes), Flagged: !m.flagged.IsZero(), FlaggedAt: m.flagged,
		Last: m.last, Reason: reason, Version: m.version,
	}
}

// check: the profile's getters and snapshot are the model's (strikes and told
// packages as whole values), the snapshot is a copy, and once stored (version
// 1 or more) the profile restores from its own snapshot, also when every
// instant comes back in another zone.
func (m *pmModel) check(t *rapid.T) {
	if got, want := pmViewOf(m.p), m.view(); got != want {
		t.Fatalf("profile %+v, model %+v", got, want)
	}
	snap := m.p.Snapshot()
	if want := m.snapshot(); !reflect.DeepEqual(snap, want) {
		t.Fatalf("snapshot %+v, model %+v", snap, want)
	}
	if len(snap.Strikes) > 0 {
		snap.Strikes[0].TrackingNumbers[0] = "TRK-ALIAS"
		if m.p.Snapshot().Strikes[0].TrackingNumbers[0] == "TRK-ALIAS" {
			t.Fatalf("Snapshot shares the profile's strike packages")
		}
		snap = m.p.Snapshot()
	}
	if m.version == 0 {
		return // a fresh profile is stored only once Observe made it version 1
	}
	back, err := Restore(snap)
	if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("snapshot does not restore unchanged: %v", err)
	}
	zone := time.FixedZone("BRT", -3*3600)
	zoned := snap
	zoned.Strikes = cloneStrikes(snap.Strikes)
	zoned.FlaggedAt, zoned.LastAttemptAt = snap.FlaggedAt.In(zone), snap.LastAttemptAt.In(zone)
	for i := range zoned.Strikes {
		zoned.Strikes[i].At = zoned.Strikes[i].At.In(zone)
	}
	back, err = Restore(zoned)
	if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("a snapshot read back in another zone does not restore to the UTC one: %v", err)
	}
}

func (m *pmModel) states() []string {
	var out []string
	if !m.flagged.IsZero() {
		out = append(out, "flagged")
		if m.view().Reason == CategoryAccessProblem {
			out = append(out, "flagged:ACCESS_PROBLEM")
		} else {
			out = append(out, "flagged:NOT_HOME")
		}
	}
	if len(m.strikes) == MaxStrikes {
		out = append(out, "ring-full")
	}
	return out
}

func runPointModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		p, err := New("9f2c4a1e7b3d")
		if err != nil {
			t.Fatalf("new: %v", err)
		}
		m := &pmModel{p: p, cov: cov, stopKey: "9f2c4a1e7b3d", outcome: map[string]int{}, now: propStart}
		cov.repeat(t, map[string]func(*rapid.T){"observe": m.observe, "observe2": m.observe, "visit": m.visit}, m.check, m.states)
	})
}

// TestPointModelProp drives a profile with random observations (counted and
// uncounted failures, deliveries with and without a safe place, collections,
// invalid ones, instants on the 60-day boundary) and compares every outcome
// with an independent model of ADR 0014: counters, strikes (one per route, a
// ring of MaxStrikes, a visit naming every failed package), the flag and its
// reason, the told packages, and each DeliveryPointFlagged as a whole value;
// a refused observation changes nothing, and the profile always restores
// from its own snapshot.
func TestPointModelProp(t *testing.T) { runPointModel(t, nil) }

// TestPointModelPropCoverage: at rapid's default 100 checks the generator
// opens the flag for both reasons, fills and evicts the ring, expires a strike,
// joins a strike, clears the point with a delivery and splits an event.
func TestPointModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runPointModel(t, cov)
	for _, c := range []string{"refused:Observe", "ok:Observe:DELIVERED", "ok:Observe:FAILED", "ok:Observe:COLLECTED", "expired", "ring-evicted", "joined-strike", "reset-by-delivery", "events>1", "backdated-not-struck"} {
		cov.declare(c)
	}
	cov.require(t, "flagged", "flagged:ACCESS_PROBLEM", "flagged:NOT_HOME", "ring-full")
}
