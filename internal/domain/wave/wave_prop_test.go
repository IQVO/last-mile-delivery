package wave

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

var (
	propBase   = time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC)
	propCutoff = propBase.Add(2 * time.Hour)
)

// propInduction is one package of the model: what the wave must hold for it.
type propInduction struct {
	tn, key string
	kind    Kind
}

// propWaveModel is the oracle of one DeliveryWave: the state, the inductions in
// order, the declared values and the version the documented rules say it holds.
type propWaveModel struct {
	w        *DeliveryWave
	state    State
	capacity int
	inds     []propInduction
	cost     int64
	emission int64
	reason   string
	version  int64
	now      time.Time
}

func (m *propWaveModel) stops() map[string]bool {
	keys := map[string]bool{}
	for _, in := range m.inds {
		keys[in.key] = true
	}
	return keys
}

func (m *propWaveModel) holds(tn string) bool {
	return slices.ContainsFunc(m.inds, func(in propInduction) bool { return in.tn == tn })
}

func propIsAny(err error, want []error) bool {
	return err != nil && slices.ContainsFunc(want, func(w error) bool { return errors.Is(err, w) })
}

// step runs one command and compares it with the model: want lists the
// sentinels the command breaks (any one of them is an acceptable refusal, which
// must change nothing and raise nothing); empty means it must succeed at
// version+1 with exactly the wanted events.
func (m *propWaveModel) step(t *rapid.T, name string, run func(time.Time) ([]shared.Event, error), want []error, events []string, accept func()) {
	m.now = m.now.Add(time.Minute)
	before := m.w.Snapshot()
	got, err := run(m.now)
	if len(want) > 0 {
		if !propIsAny(err, want) {
			t.Fatalf("%s: got %v, want one of %v", name, err, want)
		}
		if len(got) != 0 || !reflect.DeepEqual(before, m.w.Snapshot()) {
			t.Fatalf("%s: a refused command raised %d events or changed the wave", name, len(got))
		}
		return
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	m.version++
	names := make([]string, 0, len(got))
	for _, e := range got {
		names = append(names, e.EventName())
		if e.AggregateVersion() != m.version || !e.OccurredAt().Equal(m.now) || e.SubjectID() != string(m.w.ID()) {
			t.Fatalf("%s: event %+v does not carry version %d, instant %v and the wave id", name, e, m.version, m.now)
		}
	}
	if !slices.Equal(names, events) || m.w.Version() != m.version {
		t.Fatalf("%s: raised %v at version %d, want %v at %d", name, names, m.w.Version(), events, m.version)
	}
	accept()
}

func (m *propWaveModel) move(t *rapid.T, name string, from, to State, run func() error) {
	var want []error
	if m.state != from {
		want = append(want, shared.ErrIllegalTransition)
	}
	m.step(t, name, func(time.Time) ([]shared.Event, error) { return nil, run() }, want, nil, func() { m.state = to })
}

func (m *propWaveModel) closeInduction(t *rapid.T) {
	m.move(t, "CloseInduction", StateOpen, StateInductionClosed, m.w.CloseInduction)
}

func (m *propWaveModel) dispatch(t *rapid.T) {
	m.move(t, "Dispatch", StateInductionClosed, StateDispatched, m.w.Dispatch)
}

func (m *propWaveModel) complete(t *rapid.T) {
	m.move(t, "Complete", StateDispatched, StateCompleted, m.w.Complete)
}

func (m *propWaveModel) cancel(t *rapid.T) {
	reason := rapid.OneOf(
		rapid.StringMatching(`[A-Za-z][A-Za-z ]{0,30}[A-Za-z]`),
		rapid.SampledFrom([]string{"", " ", " lead", "trail ", "tab\there", "nul\x00", strings.Repeat("x", MaxReason), strings.Repeat("x", MaxReason+1), "é"}),
	).Draw(t, "reason")
	var want []error
	if !shared.ValidTextN(reason, MaxReason) {
		want = append(want, shared.ErrValidation)
	}
	if m.state != StateOpen {
		want = append(want, shared.ErrIllegalTransition)
	}
	m.step(t, "Cancel", func(now time.Time) ([]shared.Event, error) { return m.w.Cancel(reason, now) }, want, []string{"DeliveryWaveCancelled"}, func() {
		m.state, m.reason = StateCancelled, reason
	})
}

func (m *propWaveModel) induct(t *rapid.T) {
	tn := rapid.SampledFrom([]string{"TRK-0", "TRK-1", "TRK-2", "TRK-3", "TRK-4", "TRK-5", "", "has space", "-lead"}).Draw(t, "tn")
	key := rapid.SampledFrom([]string{"stop-0", "stop-1", "stop-2", "stop-3", "pkg:" + tn, "", " padded ", strings.Repeat("k", shared.MaxStopKey+1)}).Draw(t, "stopKey")
	kind := rapid.SampledFrom([]Kind{KindDelivery, KindDelivery, KindPickup, "", "COURIER"}).Draw(t, "kind")
	at := propCutoff.Add(time.Duration(rapid.IntRange(-90, 30).Draw(t, "atMinutes")) * time.Minute)
	if rapid.IntRange(0, 15).Draw(t, "zeroAt") == 0 {
		at = time.Time{}
	}
	newStop := !m.stops()[key]
	var want []error
	if !shared.ValidID(tn) || !shared.ValidStopKey(key) || at.IsZero() || !kind.Valid() {
		want = append(want, shared.ErrValidation)
	}
	if m.state != StateOpen || !at.Before(propCutoff) {
		want = append(want, ErrInductionClosed)
	}
	if m.holds(tn) {
		want = append(want, ErrAlreadyInducted)
	}
	if newStop && len(m.stops()) >= m.capacity {
		want = append(want, ErrWaveFull)
	}
	var events []string
	if newStop {
		events = []string{"DeliveryWaveCapacityChanged"}
	}
	m.step(t, "Induct", func(now time.Time) ([]shared.Event, error) { return m.w.Induct(tn, key, kind, at, now) }, want, events, func() {
		m.inds = append(m.inds, propInduction{tn: tn, key: key, kind: kind})
	})
}

func (m *propWaveModel) declare(t *rapid.T) {
	value := int64(rapid.SampledFrom([]int{0, 1, 850, MaxCostPerStopCents, MaxCostPerStopCents + 1, -1}).Draw(t, "value"))
	cost := rapid.Bool().Draw(t, "cost")
	limit, name := int64(MaxEmissionPerStopG), "DeclareEmission"
	event := "WaveEmissionDeclared"
	run := func(now time.Time) ([]shared.Event, error) { return m.w.DeclareEmission(value, now) }
	if cost {
		limit, name, event = MaxCostPerStopCents, "DeclareCost", "WaveCostDeclared"
		run = func(now time.Time) ([]shared.Event, error) { return m.w.DeclareCost(value, now) }
	}
	var want []error
	if value < 0 || value > limit {
		want = append(want, shared.ErrValidation)
	}
	if m.state == StateCancelled || m.state == StateCompleted {
		want = append(want, shared.ErrIllegalTransition)
	}
	m.step(t, name, run, want, []string{event}, func() {
		if cost {
			m.cost = value
		} else {
			m.emission = value
		}
	})
}

// check holds after every action: the wave agrees with the model field by
// field, the stop accounting is the number of distinct stop keys within the
// capacity, and the wave restores from its own snapshot unchanged.
func (m *propWaveModel) check(t *rapid.T) {
	w := m.w
	stops := len(m.stops())
	if w.State() != m.state || w.Version() != m.version || w.CostPerStopCents() != m.cost || w.EmissionPerStopG() != m.emission || w.CancelReason() != m.reason {
		t.Fatalf("wave %s v%d cost %d emission %d reason %q, model %s v%d %d %d %q",
			w.State(), w.Version(), w.CostPerStopCents(), w.EmissionPerStopG(), w.CancelReason(), m.state, m.version, m.cost, m.emission, m.reason)
	}
	if w.AssignedStops() != stops || w.StopCapacity() != m.capacity || w.RemainingStops() != m.capacity-stops || stops > m.capacity {
		t.Fatalf("assigned %d, capacity %d, remaining %d; the model holds %d distinct stops", w.AssignedStops(), w.StopCapacity(), w.RemainingStops(), stops)
	}
	m.checkInductions(t)
	snap := w.Snapshot()
	back, err := Restore(snap)
	if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("snapshot does not restore unchanged: %v", err)
	}
}

func (m *propWaveModel) checkInductions(t *rapid.T) {
	got := m.w.Inductions()
	if len(got) != len(m.inds) {
		t.Fatalf("wave holds %d inductions, model %d", len(got), len(m.inds))
	}
	for i, in := range got {
		if in.TrackingNumber != m.inds[i].tn || in.StopKey != m.inds[i].key || in.Kind != m.inds[i].kind {
			t.Fatalf("induction %d is %+v, model %+v", i, in, m.inds[i])
		}
	}
}

// TestWaveModelProp drives a wave through random induct / close / dispatch /
// complete / cancel / declare commands, valid and invalid, and checks every
// outcome against the documented rules: capacity is counted in distinct stops
// (a package joining a stop already in the wave takes none and raises nothing),
// no package joins after the cutoff or once induction closes, refused commands
// change nothing and raise nothing, accepted ones bump the version by one, and
// the wave always restores from its own snapshot.
func TestWaveModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		capacity := rapid.IntRange(0, 4).Draw(t, "capacity")
		w, events, err := Schedule(NewWave{
			ID: "wave-1", StationNodeID: "node-ds-01", ServiceDate: "2026-10-24",
			InductCutoffAt: propCutoff, WindowStart: propBase.Add(6 * time.Hour), WindowEnd: propBase.Add(14 * time.Hour), StopCapacity: capacity,
		}, propBase)
		if err != nil || len(events) != 1 || events[0].EventName() != "DeliveryWaveScheduled" || w.State() != StateOpen || w.Version() != 1 {
			t.Fatalf("schedule: %v, %+v, %v", w, events, err)
		}
		m := &propWaveModel{w: w, state: StateOpen, capacity: capacity, version: 1, now: propBase}
		t.Repeat(map[string]func(*rapid.T){
			"induct": m.induct, "induct2": m.induct, "close": m.closeInduction, "dispatch": m.dispatch, "complete": m.complete,
			"cancel": m.cancel, "declare": m.declare, "": m.check,
		})
	})
}

// propValidWave is the documented definition of a wave Schedule accepts.
func propValidWave(in NewWave) bool {
	return shared.ValidID(string(in.ID)) && shared.ValidID(in.StationNodeID) && shared.ValidDate(in.ServiceDate) &&
		in.StopCapacity >= 0 && in.StopCapacity <= MaxStopCapacity && !in.WindowStart.IsZero() &&
		in.InductCutoffAt.Before(in.WindowStart) && in.WindowStart.Before(in.WindowEnd)
}

// TestScheduleAcceptsExactlyValidWavesProp: Schedule succeeds exactly when the
// ids, the date, the capacity and the order inductCutoffAt < windowStart <
// windowEnd are valid; a success is an OPEN version 1 wave holding no stop, and
// a refusal returns no wave and no event.
func TestScheduleAcceptsExactlyValidWavesProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := NewWave{
			ID:             ID(rapid.SampledFrom([]string{"wave-1", "", "has space", strings.Repeat("w", shared.MaxID+1)}).Draw(t, "id")),
			StationNodeID:  rapid.SampledFrom([]string{"node-ds-01", "node-ds-01", "", "a/b"}).Draw(t, "station"),
			ServiceDate:    rapid.SampledFrom([]string{"2026-10-24", "2026-10-24", "2026-02-30", "2026-1-4", "", "24/10/2026"}).Draw(t, "date"),
			InductCutoffAt: propBase.Add(time.Duration(rapid.IntRange(0, 600).Draw(t, "cutoff")) * time.Minute),
			WindowStart:    propBase.Add(time.Duration(rapid.IntRange(0, 600).Draw(t, "start")) * time.Minute),
			WindowEnd:      propBase.Add(time.Duration(rapid.IntRange(0, 600).Draw(t, "end")) * time.Minute),
			StopCapacity:   rapid.SampledFrom([]int{0, 1, 5, MaxStopCapacity, MaxStopCapacity + 1, -1}).Draw(t, "capacity"),
		}
		if rapid.IntRange(0, 9).Draw(t, "zero") == 0 {
			in.WindowStart = time.Time{}
		}
		w, events, err := Schedule(in, propBase)
		if !propValidWave(in) {
			if err == nil || w != nil || len(events) != 0 || (!errors.Is(err, shared.ErrValidation) && !errors.Is(err, ErrInvalidWaveTimes)) {
				t.Fatalf("Schedule(%+v) = %v, %v, %v, want a refusal", in, w, events, err)
			}
			return
		}
		if err != nil || w.State() != StateOpen || w.Version() != 1 || w.AssignedStops() != 0 || w.RemainingStops() != in.StopCapacity || len(events) != 1 {
			t.Fatalf("Schedule(%+v) = %v, %v, %v", in, w, events, err)
		}
	})
}

// propCorruption breaks one invariant of a persisted wave row.
type propCorruption struct {
	name    string
	applies func(Snapshot) bool
	mutate  func(*Snapshot)
}

func propAlways(Snapshot) bool { return true }

var propCorruptions = []propCorruption{
	{"version-zero", propAlways, func(s *Snapshot) { s.Version = 0 }},
	{"unknown-state", propAlways, func(s *Snapshot) { s.State = "LOST" }},
	{"bad-id", propAlways, func(s *Snapshot) { s.ID = "has space" }},
	{"bad-date", propAlways, func(s *Snapshot) { s.ServiceDate = "2026-02-30" }},
	{"cutoff-after-window", propAlways, func(s *Snapshot) { s.InductCutoffAt = s.WindowStart }},
	{"window-reversed", propAlways, func(s *Snapshot) { s.WindowEnd = s.WindowStart }},
	{"negative-capacity", propAlways, func(s *Snapshot) { s.StopCapacity = -1 }},
	{"cost-over-ceiling", propAlways, func(s *Snapshot) { s.CostPerStopCents = MaxCostPerStopCents + 1 }},
	{"emission-negative", propAlways, func(s *Snapshot) { s.EmissionPerStopG = -1 }},
	{"reason-on-live-wave", func(s Snapshot) bool { return s.State != StateCancelled }, func(s *Snapshot) { s.CancelReason = "left over" }},
	{"cancelled-without-reason", func(s Snapshot) bool { return s.State == StateCancelled }, func(s *Snapshot) { s.CancelReason = "" }},
	{"assigned-off-by-one", propAlways, func(s *Snapshot) { s.AssignedStops++ }},
	{"capacity-below-assigned", func(s Snapshot) bool { return s.AssignedStops > 0 }, func(s *Snapshot) { s.StopCapacity = s.AssignedStops - 1 }},
	{"induction-twice", func(s Snapshot) bool { return len(s.Inductions) > 0 }, func(s *Snapshot) { s.Inductions = append(s.Inductions, s.Inductions[0]) }},
	{"induction-bad-kind", func(s Snapshot) bool { return len(s.Inductions) > 0 }, func(s *Snapshot) { s.Inductions[0].Kind = "COURIER" }},
	{"induction-without-instant", func(s Snapshot) bool { return len(s.Inductions) > 0 }, func(s *Snapshot) { s.Inductions[0].At = time.Time{} }},
	{"induction-bad-tracking-number", func(s Snapshot) bool { return len(s.Inductions) > 0 }, func(s *Snapshot) { s.Inductions[0].TrackingNumber = "" }},
}

// TestRestoreRefusesCorruptRowsProp: a snapshot a wave produced always
// restores; the same row with exactly one invariant broken never does, and the
// refusal is ErrInvalidSnapshot (a corrupt row cannot become a live wave).
func TestRestoreRefusesCorruptRowsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		capacity := rapid.IntRange(1, 4).Draw(t, "capacity")
		w, _, err := Schedule(NewWave{
			ID: "wave-1", StationNodeID: "node-ds-01", ServiceDate: "2026-10-24",
			InductCutoffAt: propCutoff, WindowStart: propBase.Add(6 * time.Hour), WindowEnd: propBase.Add(14 * time.Hour), StopCapacity: capacity,
		}, propBase)
		if err != nil {
			t.Fatalf("schedule: %v", err)
		}
		for i := range rapid.IntRange(0, 6).Draw(t, "inductions") {
			key := rapid.SampledFrom([]string{"stop-0", "stop-1", "stop-2", "stop-3"}).Draw(t, "key")
			if _, err := w.Induct("TRK-"+string(rune('0'+i)), key, KindDelivery, propCutoff.Add(-time.Minute), propBase); err != nil && !errors.Is(err, ErrWaveFull) {
				t.Fatalf("induct: %v", err)
			}
		}
		for _, step := range rapid.SliceOfN(rapid.SampledFrom([]func() error{w.CloseInduction, w.Dispatch, w.Complete}), 0, 3).Draw(t, "moves") {
			_ = step()
		}
		snap := w.Snapshot()
		if _, err := Restore(snap); err != nil {
			t.Fatalf("a wave's own snapshot is refused: %v", err)
		}
		var options []propCorruption
		for _, c := range propCorruptions {
			if c.applies(snap) {
				options = append(options, c)
			}
		}
		c := rapid.SampledFrom(options).Draw(t, "corruption")
		snap.Inductions = slices.Clone(snap.Inductions)
		c.mutate(&snap)
		if got, err := Restore(snap); err == nil || !errors.Is(err, shared.ErrInvalidSnapshot) {
			t.Fatalf("%s: restored %+v (error %v)", c.name, got, err)
		}
	})
}

// FuzzRestoreSnapshotJSON: a persisted wave, however corrupt, never panics
// Restore; a refusal is an invalid-snapshot error; an accepted row has its
// assigned stops equal to the distinct stop keys within the capacity, snapshots
// back to itself and restores again.
func FuzzRestoreSnapshotJSON(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `null`,
		`{"ID":"wave-1","StationNodeID":"node-ds-01","ServiceDate":"2026-10-24","InductCutoffAt":"2026-10-24T02:00:00Z","WindowStart":"2026-10-24T06:00:00Z","WindowEnd":"2026-10-24T14:00:00Z","StopCapacity":2,"AssignedStops":1,"Inductions":[{"TrackingNumber":"TRK-1","StopKey":"k","Kind":"PICKUP","At":"2026-10-24T01:00:00Z"}],"State":"OPEN","Version":2}`,
		`{"ID":"wave-1","StationNodeID":"node-ds-01","ServiceDate":"2026-10-24","InductCutoffAt":"2026-10-24T02:00:00Z","WindowStart":"2026-10-24T06:00:00Z","WindowEnd":"2026-10-24T14:00:00Z","StopCapacity":0,"State":"CANCELLED","CancelReason":"dock closed","Version":3}`,
		`{"ID":"wave-1","StationNodeID":"node-ds-01","ServiceDate":"2026-10-24","InductCutoffAt":"2026-10-24T02:00:00Z","WindowStart":"2026-10-24T06:00:00Z","WindowEnd":"2026-10-24T14:00:00Z","StopCapacity":1,"AssignedStops":1,"Inductions":[{"TrackingNumber":"TRK-1","StopKey":"k","At":"2026-10-24T01:00:00Z"},{"TrackingNumber":"TRK-1","StopKey":"k","At":"2026-10-24T01:00:00Z"}],"State":"OPEN","Version":1}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var s Snapshot
		if json.Unmarshal(raw, &s) != nil {
			t.Skip()
		}
		w, err := Restore(s)
		if err != nil {
			if !errors.Is(err, shared.ErrInvalidSnapshot) {
				t.Fatalf("a refusal is %v, want ErrInvalidSnapshot", err)
			}
			return
		}
		keys := map[string]bool{}
		for _, in := range w.Inductions() {
			keys[in.StopKey] = true
			if !in.Kind.Valid() {
				t.Fatalf("an accepted induction has kind %q", in.Kind)
			}
		}
		if w.AssignedStops() != len(keys) || w.AssignedStops() > w.StopCapacity() || w.Version() < 1 || !w.State().Valid() {
			t.Fatalf("accepted a wave with %d assigned stops, %d distinct keys, capacity %d, version %d", w.AssignedStops(), len(keys), w.StopCapacity(), w.Version())
		}
		snap := w.Snapshot()
		back, err := Restore(snap)
		if err != nil || !reflect.DeepEqual(back.Snapshot(), snap) {
			t.Fatalf("an accepted row does not restore from its own snapshot: %v", err)
		}
	})
}
