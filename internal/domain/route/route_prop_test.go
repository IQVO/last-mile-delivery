package route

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

	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

var propDay = time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC)

// propWorld is a closed wave with generated inductions, an ACTIVE partner of
// the same station, and the stops a planner may legally build from them.
type propWorld struct {
	wv    *wave.DeliveryWave
	dsp   *partner.DeliveryServicePartner
	stops []Stop
	kinds map[string]wave.Kind
	keys  map[string]string
}

// propDrawWorld draws 1 to 6 packages over up to 3 stop keys (DELIVERY or
// PICKUP), inducts them, closes induction and builds a valid route over a
// subset of them: one stop per stop key, numbered 1..n, within the van capacity.
func propDrawWorld(t *rapid.T) *propWorld {
	n := rapid.IntRange(1, 6).Draw(t, "packages")
	w, _, err := wave.Schedule(wave.NewWave{
		ID: "wave-1", StationNodeID: "node-ds-01", ServiceDate: "2026-10-24",
		InductCutoffAt: propDay.Add(2 * time.Hour), WindowStart: propDay.Add(6 * time.Hour), WindowEnd: propDay.Add(14 * time.Hour), StopCapacity: 3,
	}, propDay)
	if err != nil {
		t.Fatalf("schedule: %v", err)
	}
	world := &propWorld{wv: w, kinds: map[string]wave.Kind{}, keys: map[string]string{}}
	byKey := map[string][]string{}
	var order []string
	for i := range n {
		tn, key := fmt.Sprintf("TRK-%d", i), fmt.Sprintf("stop-%d", rapid.IntRange(0, 2).Draw(t, "key"))
		kind := rapid.SampledFrom([]wave.Kind{wave.KindDelivery, wave.KindDelivery, wave.KindPickup}).Draw(t, "kind")
		if _, err := w.Induct(tn, key, kind, propDay.Add(time.Hour), propDay); err != nil {
			t.Fatalf("induct: %v", err)
		}
		world.kinds[tn], world.keys[tn] = kind, key
		if !rapid.Bool().Draw(t, "onRoute") && i > 0 {
			continue // inducted but left off the route
		}
		if _, seen := byKey[key]; !seen {
			order = append(order, key)
		}
		byKey[key] = append(byKey[key], tn)
	}
	if err := w.CloseInduction(); err != nil {
		t.Fatalf("close induction: %v", err)
	}
	for i, key := range order {
		world.stops = append(world.stops, Stop{No: i + 1, TrackingNumbers: byKey[key]})
	}
	world.dsp, err = partner.Contract(partner.NewPartner{ID: "dsp-1", StationNodeID: "node-ds-01", VanCapacity: len(world.stops) + rapid.IntRange(0, 2).Draw(t, "spare")})
	if err != nil {
		t.Fatalf("contract: %v", err)
	}
	return world
}

func (w *propWorld) planning() Planning {
	return Planning{Wave: w.wv, Partner: w.dsp, Routed: map[string]bool{}}
}

// propRouteModel is the oracle of one Route: state, version and the attempts
// the documented rules say it holds. The identity is the Plan input (route-1,
// wave-1, dsp-1, node-ds-01) written down as literals.
type propRouteModel struct {
	r        *Route
	cov      *modelCoverage
	world    *propWorld
	state    State
	version  int64
	attempts []Attempt
	now      time.Time
}

const (
	propRouteID   ID     = "route-1"
	propStationID string = "node-ds-01"
)

func (m *propRouteModel) packages() []string {
	var out []string
	for _, s := range m.world.stops {
		out = append(out, s.TrackingNumbers...)
	}
	return out
}

func (m *propRouteModel) attemptOf(tn string) (Attempt, bool) {
	i := slices.IndexFunc(m.attempts, func(a Attempt) bool { return a.TrackingNumber == tn })
	if i < 0 {
		return Attempt{}, false
	}
	return m.attempts[i], true
}

func (m *propRouteModel) allAttempted() bool { return len(m.attempts) == len(m.packages()) }

func propIsAny(err error, want []error) bool {
	return err != nil && slices.ContainsFunc(want, func(w error) bool { return errors.Is(err, w) })
}

func propNoEvents(shared.Header) []shared.Event { return nil }

// step runs one command and compares it with the model: want lists the
// sentinels the command breaks (any one is an acceptable refusal, which must
// change nothing and raise nothing); empty means it must succeed at version+1
// raising exactly the events expect builds from the model under the header of
// that version and instant.
func (m *propRouteModel) step(t *rapid.T, name string, run func(time.Time) ([]shared.Event, error), want []error, expect func(shared.Header) []shared.Event, accept func()) {
	m.now = m.now.Add(time.Minute)
	before := m.r.Snapshot()
	got, err := run(m.now)
	if len(want) > 0 {
		if !propIsAny(err, want) {
			t.Fatalf("%s: got %v, want one of %v", name, err, want)
		}
		if len(got) != 0 || !reflect.DeepEqual(before, m.r.Snapshot()) {
			t.Fatalf("%s: a refused command raised %d events or changed the route", name, len(got))
		}
		m.cov.ran("refused:" + name)
		if len(want) == 1 {
			m.cov.ran("refused:" + name + ":" + want[0].Error())
		}
		return
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	m.version++
	if wantEvents := expect(shared.Header{Version: m.version, At: m.now}); !reflect.DeepEqual(got, wantEvents) {
		t.Fatalf("%s: raised %+v, want %+v", name, got, wantEvents)
	}
	accept()
	m.cov.ran("ok:" + name)
}

// gate keeps the commands that end a PLANNED route early (release) rare: three
// times in four the step starts the route instead, so the deep states are
// reached.
func (m *propRouteModel) gate(t *rapid.T, run func(*rapid.T)) {
	if m.state == StatePlanned && rapid.IntRange(0, 3).Draw(t, "endEarly") != 0 {
		m.start(t)
		return
	}
	run(t)
}

// startEvents is what Start raises: one PackageOutForDelivery or
// PackagePickupOut per package in stop order, then one StopEtaWindowAssigned
// per stop when at least MinEtaSpan of the wave's window is left. The ETA
// bounds are EtaWindows' (its own contract is TestEtaWindowsProp); route id,
// stop number, stop key and packages come from the model.
func (m *propRouteModel) startEvents(h shared.Header) []shared.Event {
	var events []shared.Event
	refs := make([]StopRef, 0, len(m.world.stops))
	for _, s := range m.world.stops {
		refs = append(refs, StopRef{No: s.No, StopKey: m.world.keys[s.TrackingNumbers[0]], TrackingNumbers: slices.Clone(s.TrackingNumbers)})
		for _, tn := range s.TrackingNumbers {
			if m.world.kinds[tn] == wave.KindPickup {
				events = append(events, PackagePickupOut{Header: h, RouteID: propRouteID, TrackingNumber: tn, StopKey: m.world.keys[tn], StationNodeID: propStationID, At: h.At})
				continue
			}
			events = append(events, PackageOutForDelivery{Header: h, RouteID: propRouteID, TrackingNumber: tn, StationNodeID: propStationID, At: h.At})
		}
	}
	start, end := propDay.Add(6*time.Hour), propDay.Add(14*time.Hour)
	if end.Sub(propMaxTime(h.At, start)) < MinEtaSpan {
		return events
	}
	windows := EtaWindows(EtaInput{Now: h.At, WindowStart: start, WindowEnd: end, Stops: refs})
	if len(windows) != len(refs) {
		panic(fmt.Sprintf("EtaWindows gave %d windows for %d stops", len(windows), len(refs)))
	}
	for i, e := range windows {
		events = append(events, StopEtaWindowAssigned{
			Header: h, RouteID: propRouteID, StopNo: refs[i].No, StopKey: refs[i].StopKey, TrackingNumbers: refs[i].TrackingNumbers,
			EtaStart: e.Start, EtaEnd: e.End,
		})
	}
	return events
}

func (m *propRouteModel) start(t *rapid.T) {
	var want []error
	nilWave := rapid.IntRange(0, 9).Draw(t, "nilWave") == 0
	if m.state != StatePlanned {
		want = append(want, shared.ErrIllegalTransition)
	}
	if nilWave {
		want = append(want, shared.ErrValidation)
	}
	wv := m.world.wv
	if nilWave {
		wv = nil
	}
	// the window end minus MinEtaSpan, one minute either side of it, or a spread
	late := propDay.Add(14*time.Hour - MinEtaSpan)
	m.now = rapid.SampledFrom([]time.Time{
		propDay.Add(time.Duration(rapid.IntRange(0, 900).Draw(t, "startMinute")) * time.Minute),
		late.Add(-2 * time.Minute), late.Add(-time.Minute), late,
	}).Draw(t, "startAt")
	m.step(t, "Start", func(now time.Time) ([]shared.Event, error) { return m.r.Start(now, wv) }, want, m.startEvents, func() { m.state = StateOutForDelivery })
}

func propMaxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// propAttemptDraw is one drawn attempt command.
type propAttemptDraw struct {
	tn      string
	outcome Outcome
	detail  Detail
	reason  string
	at      time.Time
}

func propDrawAttempt(t *rapid.T, pkgs []string) propAttemptDraw {
	return propAttemptDraw{
		tn:      rapid.SampledFrom(append(slices.Clone(pkgs), "TRK-X", "has space")).Draw(t, "tn"),
		outcome: rapid.SampledFrom([]Outcome{OutcomeDelivered, OutcomeDelivered, OutcomeFailed, OutcomeFailed, OutcomeCollected, OutcomeNotAttempted, "LOST"}).Draw(t, "outcome"),
		detail:  rapid.SampledFrom([]Detail{"", "", DetailNotHome, DetailAccessProblem, DetailOther, DetailSafePlaceUsed, "BOGUS"}).Draw(t, "detail"),
		reason:  rapid.SampledFrom([]string{"", "nobody home", "nobody home", " padded ", strings.Repeat("r", MaxFailureReason), strings.Repeat("r", MaxFailureReason+1)}).Draw(t, "reason"),
		at:      rapid.SampledFrom([]time.Time{propDay.Add(9 * time.Hour), propDay.Add(10 * time.Hour), {}}).Draw(t, "at"),
	}
}

// propLegalAttempt is a well-formed attempt of tn for its kind: DELIVERED (with
// or without a safe place), FAILED with a reason and any detail, or COLLECTED
// for a PICKUP package.
func propLegalAttempt(t *rapid.T, tn string, kind wave.Kind) propAttemptDraw {
	a := propAttemptDraw{tn: tn, at: propDay.Add(time.Duration(rapid.IntRange(7, 12).Draw(t, "legalHour")) * time.Hour)}
	outcomes := []Outcome{OutcomeDelivered, OutcomeFailed}
	if kind == wave.KindPickup {
		outcomes = append(outcomes, OutcomeCollected)
	}
	a.outcome = rapid.SampledFrom(outcomes).Draw(t, "legalOutcome")
	switch a.outcome {
	case OutcomeDelivered:
		a.detail = rapid.SampledFrom([]Detail{"", DetailSafePlaceUsed}).Draw(t, "legalDetail")
	case OutcomeFailed:
		a.detail = rapid.SampledFrom([]Detail{"", DetailNotHome, DetailAccessProblem, DetailOther}).Draw(t, "legalDetail")
		a.reason = "nobody home"
	}
	return a
}

// invalid says whether the documented attempt rules refuse the command: a valid
// id, a driver outcome, an instant, COLLECTED only for a PICKUP package, a detail
// that fits the outcome, and a failure reason exactly for a FAILED attempt.
func (a propAttemptDraw) invalid(kind wave.Kind) bool {
	switch {
	case !shared.ValidID(a.tn), !a.outcome.Valid(), a.at.IsZero(), !a.detail.Valid(a.outcome):
		return true
	case a.outcome == OutcomeCollected && kind != wave.KindPickup:
		return true
	case a.outcome == OutcomeFailed:
		return !shared.ValidTextN(a.reason, MaxFailureReason)
	}
	return a.reason != ""
}

// attempt draws half the time a legal attempt of a route package (most of them
// not attempted yet), else a noisy one; illegal ones must be refused.
func (m *propRouteModel) attempt(t *rapid.T) {
	var a propAttemptDraw
	if rapid.Bool().Draw(t, "legal") {
		tn := rapid.SampledFrom(m.packages()).Draw(t, "legalTN")
		a = propLegalAttempt(t, tn, m.world.kinds[tn])
	} else {
		a = propDrawAttempt(t, m.packages())
	}
	kind := m.world.kinds[a.tn]
	if kind == "" {
		kind = wave.KindDelivery
	}
	var want []error
	if a.invalid(kind) {
		want = append(want, shared.ErrValidation)
	}
	if m.state != StateOutForDelivery {
		want = append(want, ErrRouteNotStarted)
	}
	if !slices.Contains(m.packages(), a.tn) {
		want = append(want, ErrPackageNotOnRoute)
	}
	if prev, ok := m.attemptOf(a.tn); ok && prev.Outcome == OutcomeDelivered {
		want = append(want, ErrAlreadyDelivered)
	} else if ok {
		want = append(want, ErrAttemptAlreadyRecorded)
	}
	expect := func(h shared.Header) []shared.Event {
		return []shared.Event{DeliveryAttempted{
			Header: h, RouteID: propRouteID, TrackingNumber: a.tn, Outcome: a.outcome, Detail: a.detail, FailureReason: a.reason, At: a.at,
		}}
	}
	m.step(t, "RecordAttempt", func(now time.Time) ([]shared.Event, error) {
		return m.r.RecordAttempt(a.tn, kind, a.outcome, a.detail, a.reason, a.at, now)
	}, want, expect, func() {
		m.attempts = append(m.attempts, Attempt{TrackingNumber: a.tn, Outcome: a.outcome, Detail: a.detail, FailureReason: a.reason, At: a.at})
		m.cov.ran("ok:RecordAttempt:" + string(a.outcome))
	})
}

func (m *propRouteModel) complete(t *rapid.T) {
	var want []error
	if m.state != StateOutForDelivery {
		want = append(want, shared.ErrIllegalTransition)
	}
	if !m.allAttempted() {
		want = append(want, ErrRouteIncomplete)
	}
	m.step(t, "Complete", func(time.Time) ([]shared.Event, error) { return nil, m.r.Complete() }, want, propNoEvents, func() { m.state = StateCompleted })
}

// closeRoute closes the route; while it is OUT_FOR_DELIVERY with packages
// left, three times in four the step records an attempt instead, so COMPLETED
// (every package attempted) is reached as well as CLOSED.
func (m *propRouteModel) closeRoute(t *rapid.T) {
	if m.state == StateOutForDelivery && !m.allAttempted() && rapid.IntRange(0, 3).Draw(t, "closeNow") != 0 {
		m.attempt(t)
		return
	}
	m.doClose(t)
}

func (m *propRouteModel) doClose(t *rapid.T) {
	reason := rapid.SampledFrom([]string{"van broke down", "van broke down", "", " padded", strings.Repeat("c", MaxCloseReason), strings.Repeat("c", MaxCloseReason+1)}).Draw(t, "reason")
	closedAt := rapid.SampledFrom([]time.Time{propDay.Add(15 * time.Hour), propDay.Add(15 * time.Hour), {}}).Draw(t, "closedAt")
	var want []error
	if !shared.ValidTextN(reason, MaxCloseReason) || closedAt.IsZero() {
		want = append(want, shared.ErrValidation)
	}
	if m.state != StateOutForDelivery || m.allAttempted() {
		want = append(want, shared.ErrIllegalTransition)
	}
	var skipped []Attempt
	for _, tn := range m.packages() {
		if _, ok := m.attemptOf(tn); !ok {
			skipped = append(skipped, Attempt{TrackingNumber: tn, Outcome: OutcomeNotAttempted, At: closedAt})
		}
	}
	expect := func(h shared.Header) []shared.Event {
		events := make([]shared.Event, 0, len(skipped))
		for _, a := range skipped {
			events = append(events, PackageNotAttempted{
				Header: h, RouteID: propRouteID, WaveID: "wave-1", TrackingNumber: a.TrackingNumber, StationNodeID: propStationID, ClosedAt: closedAt, Reason: reason,
			})
		}
		return events
	}
	m.step(t, "Close", func(now time.Time) ([]shared.Event, error) { return m.r.Close(reason, closedAt, now) }, want, expect, func() {
		m.state = StateClosed
		m.attempts = append(m.attempts, skipped...)
	})
}

func (m *propRouteModel) release(t *rapid.T) {
	m.gate(t, func(t *rapid.T) {
		reason := rapid.SampledFrom([]ReleaseReason{ReleasePartnerDeactivated, ReleasePartnerDeactivated, "", "OTHER"}).Draw(t, "reason")
		var want []error
		if !reason.Valid() {
			want = append(want, shared.ErrValidation)
		}
		if m.state != StatePlanned {
			want = append(want, shared.ErrIllegalTransition)
		}
		expect := func(h shared.Header) []shared.Event {
			return []shared.Event{RouteReleased{
				Header: h, RouteID: propRouteID, WaveID: "wave-1", DSPID: "dsp-1", StationNodeID: propStationID, TrackingNumbers: m.packages(), Reason: reason,
			}}
		}
		m.step(t, "Release", func(now time.Time) ([]shared.Event, error) { return m.r.Release(reason, now) }, want, expect, func() { m.state = StateReleased })
	})
}

// stopOutcome is the derived outcome of stop no: none until every package has an
// attempt (a NOT_ATTEMPTED one never counts), then FAILED when any failed.
func (m *propRouteModel) stopOutcome(no int) (Outcome, bool) {
	out := OutcomeDelivered
	for _, tn := range m.world.stops[no-1].TrackingNumbers {
		a, ok := m.attemptOf(tn)
		if !ok || a.Outcome == OutcomeNotAttempted {
			return "", false
		}
		if a.Outcome == OutcomeFailed {
			out = OutcomeFailed
		}
	}
	return out, true
}

// check holds after every action: the route agrees with the model (identity,
// stops and attempts as whole values), every derived read (stop outcome, not
// attempted, all attempted, has package) follows from the attempts, and the
// route restores from its own snapshot unchanged, also when every persisted
// instant comes back in another zone.
func (m *propRouteModel) check(t *rapid.T) {
	r := m.r
	want := Snapshot{
		ID: propRouteID, WaveID: "wave-1", DSPID: "dsp-1", StationNodeID: propStationID, State: m.state,
		Stops: m.world.stops, Attempts: m.attempts, Version: m.version,
	}
	got := Snapshot{ID: r.ID(), WaveID: r.WaveID(), DSPID: r.DSPID(), StationNodeID: r.StationNodeID(), State: r.State(), Stops: r.Stops(), Attempts: r.Attempts(), Version: r.Version()}
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(r.Snapshot(), want) || r.AllAttempted() != m.allAttempted() {
		t.Fatalf("route %+v, model %+v", got, want)
	}
	m.checkStops(t)
	m.checkReads(t)
	snap := r.Snapshot()
	back, err := Restore(snap)
	if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("snapshot does not restore unchanged: %v", err)
	}
	zoned := snap
	zoned.Attempts = slices.Clone(snap.Attempts)
	for i := range zoned.Attempts {
		zoned.Attempts[i].At = zoned.Attempts[i].At.In(time.FixedZone("BRT", -3*3600))
	}
	back, err = Restore(zoned)
	if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("a snapshot read back in another zone does not restore to the UTC one: %v", err)
	}
}

// checkReads: HasPackage, AttemptOf and NotAttempted agree with the model, and
// the slices a getter hands out are copies.
func (m *propRouteModel) checkReads(t *rapid.T) {
	r := m.r
	var skipped []string
	for _, tn := range m.packages() {
		a, ok := r.AttemptOf(tn)
		wa, wok := m.attemptOf(tn)
		if !r.HasPackage(tn) || ok != wok || a != wa {
			t.Fatalf("package %s: HasPackage %v, AttemptOf %+v/%v, model %+v/%v", tn, r.HasPackage(tn), a, ok, wa, wok)
		}
		if wok && wa.Outcome == OutcomeNotAttempted {
			skipped = append(skipped, tn)
		}
	}
	if r.HasPackage("TRK-X") || !slices.Equal(r.NotAttempted(), skipped) {
		t.Fatalf("HasPackage(TRK-X) %v, NotAttempted %v, model %v", r.HasPackage("TRK-X"), r.NotAttempted(), skipped)
	}
	stops := r.Stops()
	stops[0].TrackingNumbers[0] = "TRK-ALIAS"
	if r.Stops()[0].TrackingNumbers[0] == "TRK-ALIAS" {
		t.Fatalf("Stops returns the route's own slices")
	}
}

func (m *propRouteModel) checkStops(t *rapid.T) {
	r := m.r
	for _, s := range m.world.stops {
		got, ok := r.StopOutcome(s.No)
		want, wantOK := m.stopOutcome(s.No)
		if got != want || ok != wantOK {
			t.Fatalf("stop %d outcome %q/%v, model %q/%v", s.No, got, ok, want, wantOK)
		}
	}
	for _, no := range []int{0, len(m.world.stops) + 1} {
		if got, ok := r.StopOutcome(no); ok || got != "" {
			t.Fatalf("stop %d of a %d-stop route answers %q", no, len(m.world.stops), got)
		}
	}
}

func (m *propRouteModel) states() []string {
	out := []string{string(m.state)}
	if m.state == StateOutForDelivery && len(m.attempts) > 0 && !m.allAttempted() {
		out = append(out, "partly-attempted")
	}
	return out
}

func runRouteModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		world := propDrawWorld(t)
		r, events, err := Plan(propRouteID, world.stops, world.planning(), propDay)
		wantEvents := []shared.Event{RoutePlanned{Header: shared.Header{Version: 1, At: propDay}, RouteID: propRouteID, WaveID: "wave-1", DSPID: "dsp-1", StopCount: len(world.stops)}}
		if err != nil || !reflect.DeepEqual(events, wantEvents) {
			t.Fatalf("plan: %v, %+v, %v", r, events, err)
		}
		m := &propRouteModel{r: r, cov: cov, world: world, state: StatePlanned, version: 1, now: propDay}
		cov.repeat(t, map[string]func(*rapid.T){
			"start": m.start, "attempt": m.attempt, "attempt2": m.attempt, "attempt3": m.attempt, "complete": m.complete, "close": m.closeRoute, "release": m.release,
		}, m.check, m.states)
	})
}

// TestRouteModelProp plans a route over generated inductions and drives it
// through random start / attempt / complete / close / release commands, valid
// and invalid, and checks every outcome against the documented rules: attempts
// only on an OUT_FOR_DELIVERY route, one per package, a delivery at most once,
// COLLECTED only for a PICKUP package, a route completes only when every package
// has an attempt and otherwise closes with NOT_ATTEMPTED for exactly the rest, a
// planned route can be released, accepted commands raise exactly the events the
// model predicts (whole values), refused commands change nothing, and the route
// always restores from its own snapshot.
func TestRouteModelProp(t *testing.T) { runRouteModel(t, nil) }

// TestRouteModelPropCoverage: at rapid's default 100 checks the generator
// reaches every state (and a partly attempted route), accepts every driver
// outcome, and accepts and refuses every command. Two runs are pooled: a
// single one missed CLOSED about once in 400 (the route most often completes
// or is released first).
func TestRouteModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 2 {
		runRouteModel(t, cov)
	}
	for _, c := range []string{"Start", "RecordAttempt", "Complete", "Close", "Release"} {
		cov.declare("ok:" + c)
		cov.declare("refused:" + c)
	}
	for _, c := range []string{"ok:RecordAttempt:DELIVERED", "ok:RecordAttempt:FAILED", "ok:RecordAttempt:COLLECTED", "refused:RecordAttempt:" + ErrAlreadyDelivered.Error(), "refused:RecordAttempt:" + ErrAttemptAlreadyRecorded.Error(), "refused:Complete:" + ErrRouteIncomplete.Error()} {
		cov.declare(c)
	}
	cov.require(t, string(StatePlanned), string(StateOutForDelivery), string(StateCompleted), string(StateClosed), string(StateReleased), "partly-attempted")
}

// propPlanFault breaks one rule of Plan.
type propPlanFault struct {
	name   string
	mutate func(*propWorld, *Planning, *[]Stop)
	want   error
}

var propPlanFaults = []propPlanFault{
	{"none", func(*propWorld, *Planning, *[]Stop) {}, nil},
	{"no-stops", func(_ *propWorld, _ *Planning, s *[]Stop) { *s = nil }, shared.ErrValidation},
	{"stop-number-gap", func(_ *propWorld, _ *Planning, s *[]Stop) { (*s)[0].No = 7 }, shared.ErrValidation},
	{"empty-stop", func(_ *propWorld, _ *Planning, s *[]Stop) { (*s)[0].TrackingNumbers = nil }, shared.ErrValidation},
	{"bad-tracking-number", func(_ *propWorld, _ *Planning, s *[]Stop) { (*s)[0].TrackingNumbers = []string{"has space"} }, shared.ErrValidation},
	{"tracking-number-twice", func(_ *propWorld, _ *Planning, s *[]Stop) {
		*s = append(*s, Stop{No: len(*s) + 1, TrackingNumbers: slices.Clone((*s)[0].TrackingNumbers)})
	}, shared.ErrValidation},
	{"wave-not-closed", func(w *propWorld, pl *Planning, _ *[]Stop) {
		open, _, _ := wave.Schedule(wave.NewWave{ID: "wave-2", StationNodeID: "node-ds-01", ServiceDate: "2026-10-24",
			InductCutoffAt: propDay.Add(2 * time.Hour), WindowStart: propDay.Add(6 * time.Hour), WindowEnd: propDay.Add(14 * time.Hour), StopCapacity: 3}, propDay)
		pl.Wave = open
	}, shared.ErrIllegalTransition},
	{"partner-inactive", func(w *propWorld, _ *Planning, _ *[]Stop) { _ = w.dsp.Deactivate() }, ErrPartnerInactive},
	{"partner-other-station", func(w *propWorld, pl *Planning, _ *[]Stop) {
		pl.Partner, _ = partner.Contract(partner.NewPartner{ID: "dsp-2", StationNodeID: "node-ds-02", VanCapacity: 10})
	}, ErrPartnerStationMismatch},
	{"over-van-capacity", func(w *propWorld, pl *Planning, _ *[]Stop) {
		pl.Partner, _ = partner.Contract(partner.NewPartner{ID: "dsp-2", StationNodeID: "node-ds-01", VanCapacity: len(w.stops) - 1})
	}, ErrRouteOverCapacity},
	{"package-not-inducted", func(_ *propWorld, _ *Planning, s *[]Stop) { (*s)[0].TrackingNumbers = []string{"TRK-GHOST"} }, ErrPackageNotInducted},
	{"package-already-routed", func(_ *propWorld, pl *Planning, s *[]Stop) {
		pl.Routed = map[string]bool{(*s)[0].TrackingNumbers[0]: true}
	}, ErrPackageAlreadyRouted},
	{"mixed-stop-keys", func(w *propWorld, _ *Planning, s *[]Stop) {
		(*s)[0].TrackingNumbers = append(slices.Clone((*s)[0].TrackingNumbers), w.otherKeyPackage(*s, (*s)[0].TrackingNumbers[0]))
	}, ErrStopKeyMismatch},
}

// otherKeyPackage is an inducted package that is on none of the stops and whose
// stop key differs from that of tn ("" when there is none).
func (w *propWorld) otherKeyPackage(stops []Stop, tn string) string {
	for _, in := range w.wv.Inductions() {
		onRoute := slices.ContainsFunc(stops, func(s Stop) bool { return slices.Contains(s.TrackingNumbers, in.TrackingNumber) })
		if !onRoute && in.StopKey != w.keys[tn] {
			return in.TrackingNumber
		}
	}
	return ""
}

// propPlanOptions are the faults that can be injected into this world's plan: a
// mixed stop key needs an inducted package left off the route, an over-capacity
// van needs at least two stops.
func propPlanOptions(world *propWorld, stops []Stop) []propPlanFault {
	var options []propPlanFault
	for _, f := range propPlanFaults {
		if f.name == "mixed-stop-keys" && world.otherKeyPackage(stops, stops[0].TrackingNumbers[0]) == "" {
			continue
		}
		if f.name == "over-van-capacity" && len(stops) < 2 {
			continue
		}
		options = append(options, f)
	}
	return options
}

// TestPlanRefusesEachBrokenRuleProp: Plan over a valid world succeeds as a
// PLANNED version 1 route raising RoutePlanned; the same plan with exactly one
// rule broken is refused with that rule's sentinel, returns no route and no event.
func TestPlanRefusesEachBrokenRuleProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		world := propDrawWorld(t)
		pl, stops := world.planning(), slices.Clone(world.stops)
		for i := range stops {
			stops[i].TrackingNumbers = slices.Clone(stops[i].TrackingNumbers)
		}
		fault := rapid.SampledFrom(propPlanOptions(world, stops)).Draw(t, "fault")
		fault.mutate(world, &pl, &stops)
		r, events, err := Plan("route-1", stops, pl, propDay)
		if fault.want == nil {
			if err != nil || r == nil || r.State() != StatePlanned || r.Version() != 1 || len(events) != 1 || r.StationNodeID() != "node-ds-01" || len(r.Stops()) != len(stops) {
				t.Fatalf("Plan = %+v, %v, %v", r, events, err)
			}
			return
		}
		if !errors.Is(err, fault.want) || r != nil || len(events) != 0 {
			t.Fatalf("%s: Plan = %+v, %v, %v, want %v", fault.name, r, events, err, fault.want)
		}
	})
}

// propRouteCorruption breaks one invariant of a persisted route row.
type propRouteCorruption struct {
	name    string
	applies func(Snapshot) bool
	mutate  func(*Snapshot)
}

func propAnyRoute(Snapshot) bool { return true }

func propWithAttempts(s Snapshot) bool { return len(s.Attempts) > 0 }

var propRouteCorruptions = []propRouteCorruption{
	{"version-zero", propAnyRoute, func(s *Snapshot) { s.Version = 0 }},
	{"unknown-state", propAnyRoute, func(s *Snapshot) { s.State = "LOST" }},
	{"bad-route-id", propAnyRoute, func(s *Snapshot) { s.ID = "has space" }},
	{"bad-station", propAnyRoute, func(s *Snapshot) { s.StationNodeID = "" }},
	{"no-stops", propAnyRoute, func(s *Snapshot) { s.Stops = nil }},
	{"stop-number-gap", propAnyRoute, func(s *Snapshot) { s.Stops[0].No = 9 }},
	{"attempts-while-planned", func(s Snapshot) bool { return s.State == StatePlanned }, func(s *Snapshot) {
		s.Attempts = []Attempt{{TrackingNumber: s.Stops[0].TrackingNumbers[0], Outcome: OutcomeDelivered, At: propDay}}
	}},
	{"attempts-while-released", func(s Snapshot) bool { return s.State == StateReleased }, func(s *Snapshot) {
		s.Attempts = []Attempt{{TrackingNumber: s.Stops[0].TrackingNumbers[0], Outcome: OutcomeDelivered, At: propDay}}
	}},
	{"attempt-twice", propWithAttempts, func(s *Snapshot) { s.Attempts = append(s.Attempts, s.Attempts[0]) }},
	{"attempt-off-route", propWithAttempts, func(s *Snapshot) { s.Attempts[0].TrackingNumber = "TRK-GHOST" }},
	{"attempt-without-instant", propWithAttempts, func(s *Snapshot) { s.Attempts[0].At = time.Time{} }},
	{"attempt-unknown-outcome", propWithAttempts, func(s *Snapshot) { s.Attempts[0].Outcome = "LOST" }},
	{"completed-with-a-missing-attempt", func(s Snapshot) bool { return s.State == StateCompleted }, func(s *Snapshot) { s.Attempts = s.Attempts[1:] }},
	{"closed-without-not-attempted", func(s Snapshot) bool { return s.State == StateClosed }, func(s *Snapshot) {
		for i := range s.Attempts {
			if s.Attempts[i].Outcome == OutcomeNotAttempted {
				s.Attempts[i] = Attempt{TrackingNumber: s.Attempts[i].TrackingNumber, Outcome: OutcomeDelivered, At: propDay}
			}
		}
	}},
	{"closed-with-a-missing-attempt", func(s Snapshot) bool { return s.State == StateClosed }, func(s *Snapshot) { s.Attempts = s.Attempts[:len(s.Attempts)-1] }},
	{"not-attempted-on-a-live-route", func(s Snapshot) bool { return s.State == StateOutForDelivery }, func(s *Snapshot) {
		s.Attempts = append(s.Attempts, Attempt{TrackingNumber: s.Stops[len(s.Stops)-1].TrackingNumbers[0], Outcome: OutcomeNotAttempted, At: propDay})
	}},
}

// TestRouteRestoreRefusesCorruptRowsProp: a snapshot a route produced (in any
// state it can reach) always restores; the same row with exactly one invariant
// broken never does, and the refusal is ErrInvalidSnapshot.
func TestRouteRestoreRefusesCorruptRowsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		world := propDrawWorld(t)
		r, _, err := Plan("route-1", world.stops, world.planning(), propDay)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		m := &propRouteModel{r: r, world: world, state: StatePlanned, version: 1, now: propDay}
		for range rapid.IntRange(0, 10).Draw(t, "commands") {
			rapid.SampledFrom([]func(*rapid.T){m.start, m.start, m.attempt, m.attempt, m.attempt, m.complete, m.closeRoute, m.release}).Draw(t, "command")(t)
		}
		snap := r.Snapshot()
		if _, err := Restore(snap); err != nil {
			t.Fatalf("a route's own snapshot is refused: %v", err)
		}
		var options []propRouteCorruption
		for _, c := range propRouteCorruptions {
			if c.applies(snap) && (len(snap.Attempts) > 0 || !strings.HasPrefix(c.name, "closed-with")) {
				options = append(options, c)
			}
		}
		c := rapid.SampledFrom(options).Draw(t, "corruption")
		snap.Stops, snap.Attempts = cloneStops(snap.Stops), slices.Clone(snap.Attempts)
		c.mutate(&snap)
		if got, err := Restore(snap); err == nil || !errors.Is(err, shared.ErrInvalidSnapshot) {
			t.Fatalf("%s: restored %+v (error %v)", c.name, got, err)
		}
	})
}

// TestEtaWindowsProp: EtaWindows answers nothing for no stops or less than
// MinEtaSpan left, otherwise one window per stop, in stop order, each exactly
// min(EtaWindowWidth, span) wide (to the minute), on the minute grid, inside
// what is left of the delivery window, never starting before an earlier stop,
// and the same input always gives the same answer.
func TestEtaWindowsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		stops := make([]StopRef, rapid.IntRange(0, 12).Draw(t, "stops"))
		for i := range stops {
			stops[i] = StopRef{No: i + 1, StopKey: fmt.Sprintf("k-%d", i), TrackingNumbers: []string{fmt.Sprintf("TRK-%d", i)}}
		}
		in := EtaInput{
			Now:         propDay.Add(time.Duration(rapid.IntRange(0, 1000*60).Draw(t, "nowSeconds")) * time.Second),
			WindowStart: propDay.Add(time.Duration(rapid.IntRange(0, 600*60).Draw(t, "startSeconds")) * time.Second),
			WindowEnd:   propDay.Add(time.Duration(rapid.IntRange(0, 1400*60).Draw(t, "endSeconds")) * time.Second),
			Stops:       stops,
		}
		out := EtaWindows(in)
		from := propMaxTime(in.Now, in.WindowStart)
		span := in.WindowEnd.Sub(from)
		if len(stops) == 0 || span < MinEtaSpan {
			if out != nil {
				t.Fatalf("%d stops over %s left gave %d windows, want none", len(stops), span, len(out))
			}
			return
		}
		if len(out) != len(stops) || !reflect.DeepEqual(out, EtaWindows(in)) {
			t.Fatalf("%d stops gave %d windows (or a different answer the second time)", len(stops), len(out))
		}
		width := min(EtaWindowWidth, span).Truncate(EtaGrain)
		prev := time.Time{}
		for i, e := range out {
			if e.No != stops[i].No || e.StopKey != stops[i].StopKey || e.End.Sub(e.Start) != width || e.Start != e.Start.Truncate(EtaGrain) ||
				e.Start.Before(from.Truncate(EtaGrain)) || e.End.After(in.WindowEnd) || e.Start.Before(prev) {
				t.Fatalf("stop %d: window %v..%v for width %s inside %v..%v (previous start %v)", e.No, e.Start, e.End, width, from, in.WindowEnd, prev)
			}
			prev = e.Start
		}
	})
}

// TestDetailValidProp: an outcome detail is allowed exactly where the contract
// says: none is always allowed, NOT_HOME / ACCESS_PROBLEM / OTHER only for a
// FAILED attempt, SAFE_PLACE_USED only for a DELIVERED one, nothing for COLLECTED
// or an unknown outcome.
func TestDetailValidProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		o := rapid.SampledFrom([]Outcome{OutcomeDelivered, OutcomeFailed, OutcomeCollected, OutcomeNotAttempted, "LOST", ""}).Draw(t, "outcome")
		d := rapid.SampledFrom([]Detail{"", DetailNotHome, DetailAccessProblem, DetailOther, DetailSafePlaceUsed, "not_home", "BOGUS"}).Draw(t, "detail")
		want := d == "" ||
			(o == OutcomeFailed && (d == DetailNotHome || d == DetailAccessProblem || d == DetailOther)) ||
			(o == OutcomeDelivered && d == DetailSafePlaceUsed)
		if got := d.Valid(o); got != want {
			t.Fatalf("Detail(%q).Valid(%q) = %v, want %v", d, o, got, want)
		}
	})
}

// propAcceptedRouteHolds are the invariants of every route Restore accepts.
func propAcceptedRouteHolds(t *testing.T, r *Route) {
	t.Helper()
	if (r.State() == StatePlanned || r.State() == StateReleased) && len(r.Attempts()) != 0 || (r.State() == StateClosed) != (len(r.NotAttempted()) > 0) ||
		(r.State() == StateCompleted || r.State() == StateClosed) && !r.AllAttempted() {
		t.Fatalf("accepted a %s route with %d attempts and %d unattempted", r.State(), len(r.Attempts()), len(r.NotAttempted()))
	}
	for i, st := range r.Stops() {
		if st.No != i+1 || len(st.TrackingNumbers) == 0 {
			t.Fatalf("accepted stop %d numbered %d with %d packages", i+1, st.No, len(st.TrackingNumbers))
		}
	}
}

// FuzzRestoreSnapshotJSON: a persisted route, however corrupt, never panics
// Restore; a refusal is an invalid-snapshot error; an accepted row has numbered
// stops, a first attempt per package at most, no attempts while PLANNED or
// RELEASED, NOT_ATTEMPTED exactly on a CLOSED route, and snapshots back to
// itself and restores again.
func FuzzRestoreSnapshotJSON(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `null`,
		`{"ID":"route-1","WaveID":"wave-1","DSPID":"dsp-1","StationNodeID":"node-ds-01","State":"PLANNED","Stops":[{"No":1,"TrackingNumbers":["TRK-1"]}],"Version":1}`,
		`{"ID":"route-1","WaveID":"wave-1","DSPID":"dsp-1","StationNodeID":"node-ds-01","State":"OUT_FOR_DELIVERY","Stops":[{"No":1,"TrackingNumbers":["TRK-1","TRK-2"]}],"Attempts":[{"TrackingNumber":"TRK-1","Outcome":"FAILED","Detail":"NOT_HOME","FailureReason":"nobody home","At":"2026-10-24T09:00:00Z"}],"Version":3}`,
		`{"ID":"route-1","WaveID":"wave-1","DSPID":"dsp-1","StationNodeID":"node-ds-01","State":"CLOSED","Stops":[{"No":1,"TrackingNumbers":["TRK-1"]}],"Attempts":[{"TrackingNumber":"TRK-1","Outcome":"NOT_ATTEMPTED","At":"2026-10-24T15:00:00Z"}],"Version":4}`,
		`{"ID":"route-1","WaveID":"wave-1","DSPID":"dsp-1","StationNodeID":"node-ds-01","State":"COMPLETED","Stops":[{"No":1,"TrackingNumbers":["TRK-1"]}],"Attempts":[{"TrackingNumber":"TRK-1","Outcome":"DELIVERED","At":"2026-10-24T09:00:00Z"},{"TrackingNumber":"TRK-1","Outcome":"DELIVERED","At":"2026-10-24T09:00:00Z"}],"Version":4}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var s Snapshot
		if json.Unmarshal(raw, &s) != nil {
			t.Skip()
		}
		r, err := Restore(s)
		if err != nil {
			if !errors.Is(err, shared.ErrInvalidSnapshot) {
				t.Fatalf("a refusal is %v, want ErrInvalidSnapshot", err)
			}
			return
		}
		propAcceptedRouteHolds(t, r)
		snap := r.Snapshot()
		back, err := Restore(snap)
		if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
			t.Fatalf("an accepted row does not restore from its own snapshot: %v", err)
		}
	})
}
