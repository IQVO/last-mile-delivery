package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/last-mile-delivery/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/kafka"
	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/memory"
	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/history"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// The service model drives the induction side of the use-case layer over the
// in-memory adapters (one atomic unit of work): ScheduleWave (with the sweep of
// waiting packages, A19), the LabelIssued and LoadArrived consumers
// (InductOnArrival, A6/A18; the CloudEvents id is the idempotency key, so a
// redelivery claims nothing and publishes nothing), CloseInduction,
// DispatchWave (leftovers re-inducted, A11; no route, so the wave completes,
// A9) and CancelWave (packages moved to the next wave or deferred, G17). The
// model is maps of waves and packages; it predicts every published event as a
// whole value, the CloudEvents type and subject on the wire, and the stored
// waves and histories.

const smStation = "node-ds-01"

var smT0 = time.Date(2026, 10, 24, 4, 0, 0, 0, time.UTC)

type smInduction struct {
	tn, key string
	at      time.Time
}

type smWave struct {
	id       wave.ID
	cutoff   time.Time
	capacity int
	state    wave.State
	reason   string
	inds     []smInduction
	version  int64
}

func (w *smWave) stops() int {
	keys := map[string]bool{}
	for _, in := range w.inds {
		keys[in.key] = true
	}
	return len(keys)
}

func (w *smWave) holds(tn string) bool {
	return slices.ContainsFunc(w.inds, func(in smInduction) bool { return in.tn == tn })
}

func (w *smWave) hasKey(key string) bool {
	return slices.ContainsFunc(w.inds, func(in smInduction) bool { return in.key == key })
}

type smPackage struct {
	status     history.Status
	assignment string
	arrived    time.Time
	version    int64
}

type smLabel struct{ key, assignment string }

// smModel is the whole predicted state. clone gives a copy a refused command
// can be predicted on and dropped.
type smModel struct {
	waves  []*smWave
	pkgs   map[string]*smPackage
	labels map[string]smLabel
	seen   map[string]bool
}

func (m *smModel) clone() *smModel {
	c := &smModel{pkgs: map[string]*smPackage{}, labels: map[string]smLabel{}, seen: map[string]bool{}}
	for _, w := range m.waves {
		cw := *w
		cw.inds = slices.Clone(w.inds)
		c.waves = append(c.waves, &cw)
	}
	for k, v := range m.pkgs {
		cv := *v
		c.pkgs[k] = &cv
	}
	for k, v := range m.labels {
		c.labels[k] = v
	}
	for k := range m.seen {
		c.seen[k] = true
	}
	return c
}

func (m *smModel) wave(id wave.ID) *smWave {
	for _, w := range m.waves {
		if w.id == id {
			return w
		}
	}
	return nil
}

// smRun is one predicted command: the events it publishes, in order.
type smRun struct {
	m      *smModel
	now    time.Time
	events []shared.Event
	cov    *modelCoverage
}

func (r *smRun) emit(e shared.Event) { r.events = append(r.events, e) }

// eligible are the OPEN waves of the station whose cutoff is after at, by
// cutoff then id (A6).
func (r *smRun) eligible(at time.Time) []*smWave {
	var out []*smWave
	for _, w := range r.m.waves {
		if w.state == wave.StateOpen && w.cutoff.After(at) {
			out = append(out, w)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].cutoff.Equal(out[j].cutoff) {
			return out[i].cutoff.Before(out[j].cutoff)
		}
		return out[i].id < out[j].id
	})
	return out
}

// place puts a package into the first eligible wave that has room for its
// stop; a wave that already holds it takes it without a change.
func (r *smRun) place(tn, key string, at time.Time) bool {
	for _, w := range r.eligible(at) {
		if w.holds(tn) {
			r.cov.ran("place:already-inducted")
			return true
		}
		newStop := !w.hasKey(key)
		if newStop && w.stops() >= w.capacity {
			r.cov.ran("place:skip-full")
			continue
		}
		w.inds = append(w.inds, smInduction{tn: tn, key: key, at: r.now})
		w.version++
		if newStop {
			r.emit(wave.DeliveryWaveCapacityChanged{
				Header: shared.Header{Version: w.version, At: r.now}, WaveID: w.id, StopCapacity: w.capacity,
				AssignedStops: w.stops(), RemainingStops: w.capacity - w.stops(),
			})
		} else {
			r.cov.ran("place:shared-stop")
		}
		return true
	}
	return false
}

func (r *smRun) stopOf(tn string) (key, assignment string) {
	if l, ok := r.m.labels[tn]; ok {
		return l.key, l.assignment
	}
	return "pkg:" + tn, ""
}

func (r *smRun) deferred(tn string, p *smPackage) {
	r.emit(history.PackageInductionDeferred{Header: shared.Header{Version: p.version, At: r.now}, TrackingNumber: tn, AssignmentID: p.assignment})
}

// arrive is InductOnArrival for one package (A18).
func (r *smRun) arrive(tn string, at time.Time) {
	p, ok := r.m.pkgs[tn]
	switch {
	case !ok:
		key, assignment := r.stopOf(tn)
		placed := r.place(tn, key, at)
		p = &smPackage{status: history.StatusInducted, assignment: assignment, arrived: at, version: 1}
		r.m.pkgs[tn] = p
		if !placed {
			p.status = history.StatusAtStation
			r.deferred(tn, p)
			r.cov.ran("arrive:deferred")
			return
		}
		r.cov.ran("arrive:placed")
	case p.status == history.StatusAtStation:
		r.retry(tn, p, at)
	default:
		r.cov.ran("arrive:ignored")
	}
}

// retry places a waiting package; nothing is raised when no wave takes it.
func (r *smRun) retry(tn string, p *smPackage, at time.Time) {
	key, _ := r.stopOf(tn)
	if !r.place(tn, key, at) {
		r.cov.ran("retry:still-waiting")
		return
	}
	p.status = history.StatusInducted
	p.version++
	r.cov.ran("retry:placed")
}

// reinduct moves an inducted package of a wave that will not run it onto the
// next eligible wave, else unplaces it with PackageInductionDeferred.
func (r *smRun) reinduct(tn, key, why string) {
	if r.place(tn, key, r.now) {
		r.cov.ran(why + ":moved")
		return
	}
	p := r.m.pkgs[tn]
	p.status = history.StatusAtStation
	p.version++
	r.deferred(tn, p)
	r.cov.ran(why + ":unplaced")
}

// sweep is InductDeferredOnSchedule: waiting packages, oldest first.
func (r *smRun) sweep() {
	var waiting []string
	for tn, p := range r.m.pkgs {
		if p.status == history.StatusAtStation {
			waiting = append(waiting, tn)
		}
	}
	sort.Slice(waiting, func(i, j int) bool {
		a, b := r.m.pkgs[waiting[i]], r.m.pkgs[waiting[j]]
		if !a.arrived.Equal(b.arrived) {
			return a.arrived.Before(b.arrived)
		}
		return waiting[i] < waiting[j]
	})
	for _, tn := range waiting {
		r.retry(tn, r.m.pkgs[tn], r.now)
	}
}

// smHarness owns the service under test and the model.
type smHarness struct {
	cov      *modelCoverage
	store    *memory.Store
	clock    *memory.Clock
	deps     usecases.Deps
	model    *smModel
	outbox   int
	eventSeq int
	last     func(*rapid.T) // the previous consumer command, for a redelivery
}

func newSMHarness(cov *modelCoverage) *smHarness {
	store := memory.NewStore()
	clock := memory.NewClock(smT0)
	h := &smHarness{cov: cov, store: store, clock: clock, model: &smModel{pkgs: map[string]*smPackage{}, labels: map[string]smLabel{}, seen: map[string]bool{}}}
	h.deps = usecases.Deps{
		Waves: store.Waves(), Routes: store.Routes(), Partners: store.Partners(), Histories: store.Histories(),
		Stations: store.Stations(), ServiceAreas: store.ServiceAreas(), PackageStops: store.PackageStops(), DeliveryPoints: store.DeliveryPoints(), Inbound: store.Inbound(), Holds: store.Holds(),
		Inbox: store.Inbox(), Outbox: store.Outbox(), UoW: store.UnitOfWork(), Clock: clock, IDs: &memory.SequentialIDs{},
	}
	if err := h.deps.Stations.Save(context.Background(), views.Station{NodeID: smStation, NodeType: views.DeliveryStation, RegionID: "region-se", Timezone: "America/Sao_Paulo"}); err != nil {
		panic(err)
	}
	return h
}

// tick moves the clock before a command: none, a minute, half an hour or two
// hours, so cutoffs pass while packages wait.
func (h *smHarness) tick(t *rapid.T) time.Time {
	h.clock.Advance(rapid.SampledFrom([]time.Duration{0, 0, time.Minute, 30 * time.Minute, 2 * time.Hour}).Draw(t, "tick"))
	return h.clock.Now().UTC()
}

// exec runs one command against the service and the prediction: want is the
// predicted refusal (nil = accepted). A refusal must change nothing and
// publish nothing; an acceptance publishes exactly r.events, which also encode
// to CloudEvents of the right type and subject.
func (h *smHarness) exec(t *rapid.T, name string, r *smRun, want error, run func() error) {
	before := h.store.Counts()
	err := run()
	switch {
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s: error %v, want %v", name, err, want)
	case want == nil && err != nil:
		t.Fatalf("%s: %v", name, err)
	case want != nil:
		if after := h.store.Counts(); after != before {
			t.Fatalf("%s: a refused command changed the store %+v -> %+v", name, before, after)
		}
		h.cov.ran("refused:" + name + ":" + want.Error())
		return
	}
	h.checkPublished(t, name, r.events)
	h.model = r.m
	h.cov.ran("ok:" + name)
}

func (h *smHarness) checkPublished(t *rapid.T, name string, want []shared.Event) {
	all := h.store.Outbox().Events()
	got := all[h.outbox:]
	h.outbox = len(all)
	if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
		t.Fatalf("%s: published %+v, model %+v", name, got, want)
	}
	msgs, err := kafka.NewEncoder().Encode(got...)
	if err != nil {
		t.Fatalf("%s: encode: %v", name, err)
	}
	for i, msg := range msgs {
		ev, err := cloudevents.Decode(msg.Value)
		wantType := "com.retailnetwork.logistics.last-mile-delivery." + smEntity[want[i].EventName()] + "." + want[i].EventName()
		if err != nil || ev.Type() != wantType || ev.Subject() != want[i].SubjectID() || ev.SpecVersion() != "1.0" {
			t.Fatalf("%s: event %d on the wire is %v (%v), want type %s subject %s", name, i, ev, err, wantType, want[i].SubjectID())
		}
	}
	if len(got) > 0 {
		h.cov.ran("published")
	}
}

var smEntity = map[string]string{
	"DeliveryWaveScheduled": "wave", "DeliveryWaveCapacityChanged": "wave", "DeliveryWaveCancelled": "wave",
	"PackageInductionDeferred": "packageattempthistory",
}

func (h *smHarness) predict() *smRun {
	return &smRun{m: h.model.clone(), now: h.clock.Now().UTC(), cov: h.cov}
}

func (h *smHarness) schedule(t *rapid.T) {
	now := h.tick(t)
	station := rapid.SampledFrom([]string{smStation, smStation, smStation, "node-zz-09"}).Draw(t, "station")
	cutoff := now.Add(rapid.SampledFrom([]time.Duration{-time.Hour, 30 * time.Minute, time.Hour, 3 * time.Hour, 3 * time.Hour, 6 * time.Hour}).Draw(t, "cutoff"))
	capacity := rapid.SampledFrom([]int{0, 1, 2, 3, 3, -1}).Draw(t, "capacity")
	h.scheduleWave(t, now, station, cutoff, capacity)
}

func (h *smHarness) scheduleWave(t *rapid.T, now time.Time, station string, cutoff time.Time, capacity int) {
	cmd := usecases.ScheduleWaveCommand{
		StationNodeID: station, ServiceDate: "2026-10-24", InductCutoffAt: cutoff,
		WindowStart: cutoff.Add(4 * time.Hour), WindowEnd: cutoff.Add(12 * time.Hour), StopCapacity: capacity,
	}
	r := h.predict()
	var want error
	switch {
	case station != smStation:
		want = usecases.ErrUnknownStation
	case capacity < 0:
		want = shared.ErrValidation
	}
	var got views.Wave
	h.exec(t, "ScheduleWave", r, want, func() error {
		var err error
		got, err = usecases.NewScheduleWave(h.deps).Execute(context.Background(), cmd)
		if err != nil {
			return err
		}
		// the id is minted by the service: it must be fresh; the rest is predicted
		if got.WaveID == "" || r.m.wave(wave.ID(got.WaveID)) != nil {
			t.Fatalf("ScheduleWave returned id %q, which is empty or already used", got.WaveID)
		}
		w := &smWave{id: wave.ID(got.WaveID), cutoff: cutoff, capacity: capacity, state: wave.StateOpen, version: 1}
		r.m.waves = append(r.m.waves, w)
		r.emit(wave.DeliveryWaveScheduled{
			Header: shared.Header{Version: 1, At: now}, WaveID: w.id, StationNodeID: smStation, ServiceDate: "2026-10-24",
			InductCutoffAt: cutoff, WindowStart: cmd.WindowStart, WindowEnd: cmd.WindowEnd, StopCapacity: capacity,
		})
		r.sweep()
		if wantView := smView(w, cmd); got != wantView {
			t.Fatalf("ScheduleWave returned %+v, model %+v", got, wantView)
		}
		return nil
	})
}

func smView(w *smWave, cmd usecases.ScheduleWaveCommand) views.Wave {
	return views.Wave{
		WaveID: string(w.id), StationNodeID: smStation, ServiceDate: cmd.ServiceDate, InductCutoffAt: w.cutoff,
		WindowStart: cmd.WindowStart, WindowEnd: cmd.WindowEnd, StopCapacity: w.capacity, AssignedStops: w.stops(),
		RemainingStops: w.capacity - w.stops(), State: string(w.state), CancelReason: w.reason,
	}
}

var smPool = []string{"TRK-1", "TRK-2", "TRK-3", "TRK-4", "TRK-5", "TRK-6"}

func (h *smHarness) newEventID() string {
	h.eventSeq++
	return fmt.Sprintf("evt-%d", h.eventSeq)
}

// label is the LabelIssued consumer: a usable label stores the package's
// stop key and assignment for the arrivals that follow.
func (h *smHarness) label(t *rapid.T) {
	cmd := usecases.LabelIssuedCommand{
		EventID: h.newEventID(), EventType: "LabelIssued", TrackingNumber: rapid.SampledFrom(smPool).Draw(t, "labelTN"),
		StopKey: rapid.SampledFrom([]string{"addr-A", "addr-A", "addr-B", "addr-C", ""}).Draw(t, "stopKey"), DestinationPostalPrefix: "01310",
	}
	cmd.AssignmentID = "asg-" + cmd.TrackingNumber
	h.sendLabel(t, cmd)
	h.last = func(t *rapid.T) { h.sendLabel(t, cmd) }
}

func (h *smHarness) sendLabel(t *rapid.T, cmd usecases.LabelIssuedCommand) {
	h.tick(t)
	r := h.predict()
	_, labelled := r.m.labels[cmd.TrackingNumber]
	switch {
	case r.m.seen[cmd.EventID]:
		h.cov.ran("redelivered:label")
	case labelled:
		// ADR 0003: LabelIssued keeps the first values per tracking number
		r.m.seen[cmd.EventID] = true
		h.cov.ran("label:first-kept")
	default:
		r.m.seen[cmd.EventID] = true
		if cmd.StopKey != "" {
			r.m.labels[cmd.TrackingNumber] = smLabel{key: cmd.StopKey, assignment: cmd.AssignmentID}
		}
	}
	h.exec(t, "LabelIssued", r, nil, func() error { return usecases.NewApplyLabelIssued(h.deps).Execute(context.Background(), cmd) })
}

// arrive is the LoadArrived consumer: 1 to 3 packages (and an invalid id the
// service skips) reach the station, or a load reaches another node type.
func (h *smHarness) arrive(t *rapid.T) {
	tns := rapid.SliceOfNDistinct(rapid.SampledFrom(append(slices.Clone(smPool), "has space")), 1, 3, func(s string) string { return s }).Draw(t, "tns")
	cmd := usecases.LoadArrivedCommand{
		EventID: h.newEventID(), EventType: "LoadArrived", LoadID: "load-1", DepartureID: "dep-1", DestinationNodeID: smStation,
		NodeType:        rapid.SampledFrom([]string{views.DeliveryStation, views.DeliveryStation, views.DeliveryStation, "CROSS_DOCK"}).Draw(t, "nodeType"),
		TrackingNumbers: tns,
	}
	h.sendArrival(t, cmd)
	h.last = func(t *rapid.T) { h.sendArrival(t, cmd) }
}

func (h *smHarness) sendArrival(t *rapid.T, cmd usecases.LoadArrivedCommand) {
	now := h.tick(t)
	if cmd.ArrivedAt.IsZero() {
		cmd.ArrivedAt = now
	}
	r := h.predict()
	switch {
	case r.m.seen[cmd.EventID]:
		h.cov.ran("redelivered:arrival")
	case cmd.NodeType != views.DeliveryStation:
		r.m.seen[cmd.EventID] = true
		h.cov.ran("arrival:not-a-station")
	default:
		r.m.seen[cmd.EventID] = true
		for _, tn := range cmd.TrackingNumbers {
			if shared.ValidID(tn) {
				r.arrive(tn, cmd.ArrivedAt)
			}
		}
	}
	h.exec(t, "LoadArrived", r, nil, func() error { return usecases.NewInductOnArrival(h.deps).Execute(context.Background(), cmd) })
}

// redeliver sends the previous consumer command again with the same
// CloudEvents id: it must claim nothing, change nothing and publish nothing,
// even when the same content would now have an effect.
func (h *smHarness) redeliver(t *rapid.T) {
	if h.last == nil {
		h.arrive(t)
		return
	}
	h.last(t)
}

// pickWave is a known wave (most draws) or an unknown id.
func (h *smHarness) pickWave(t *rapid.T) (wave.ID, *smWave) {
	if len(h.model.waves) == 0 || rapid.IntRange(0, 9).Draw(t, "unknownWave") == 0 {
		return "wave-999", nil
	}
	w := rapid.SampledFrom(h.model.waves).Draw(t, "wave")
	return w.id, w
}

func (h *smHarness) closeInduction(t *rapid.T) {
	h.tick(t)
	id, _ := h.pickWave(t)
	r := h.predict()
	w := r.m.wave(id)
	var want error
	switch {
	case w == nil:
		want = ports.ErrNotFound
	case w.state != wave.StateOpen:
		want = shared.ErrIllegalTransition
	default:
		w.state, w.version = wave.StateInductionClosed, w.version+1
	}
	h.exec(t, "CloseInduction", r, want, func() error {
		_, err := usecases.NewCloseInduction(h.deps).Execute(context.Background(), id)
		return err
	})
}

func (h *smHarness) dispatch(t *rapid.T) {
	h.tick(t)
	id, _ := h.pickWave(t)
	h.dispatchWave(t, id)
}

// relay is the deep path a uniform draw seldom takes: a closed wave holding
// packages is dispatched while a later OPEN wave has room, so its leftovers
// move (A11). It schedules that later wave first when there is none, through
// the same checked commands.
func (h *smHarness) relay(t *rapid.T) {
	now := h.tick(t)
	from, cancel := wave.StateInductionClosed, rapid.Bool().Draw(t, "relayCancel")
	if cancel {
		from = wave.StateOpen
	}
	var source *smWave
	for _, w := range h.model.waves {
		if w.state == from && len(w.inds) > 0 {
			source = w
			break
		}
	}
	if source == nil {
		h.arrive(t)
		return
	}
	others := slices.DeleteFunc(h.predict().eligible(now), func(w *smWave) bool { return w.id == source.id })
	if len(others) == 0 {
		h.scheduleWave(t, now, smStation, now.Add(6*time.Hour), 3)
	}
	if cancel {
		h.cancelWave(t, h.clock.Now().UTC(), source.id, "dock closed")
		return
	}
	h.dispatchWave(t, source.id)
}

func (h *smHarness) dispatchWave(t *rapid.T, id wave.ID) {
	r := h.predict()
	w := r.m.wave(id)
	var want error
	switch {
	case w == nil:
		want = ports.ErrNotFound
	case w.state != wave.StateInductionClosed:
		want = shared.ErrIllegalTransition
	default:
		w.state, w.version = wave.StateDispatched, w.version+1
		for _, in := range w.inds {
			r.reinduct(in.tn, in.key, "dispatch")
		}
		// no route holds anything, so the wave has no route left to run (A9)
		w.state, w.version = wave.StateCompleted, w.version+1
	}
	h.exec(t, "DispatchWave", r, want, func() error {
		_, err := usecases.NewDispatchWave(h.deps).Execute(context.Background(), id)
		return err
	})
}

func (h *smHarness) cancel(t *rapid.T) {
	now := h.tick(t)
	id, _ := h.pickWave(t)
	reason := rapid.SampledFrom([]string{"dock closed", "dock closed", ""}).Draw(t, "reason")
	h.cancelWave(t, now, id, reason)
}

func (h *smHarness) cancelWave(t *rapid.T, now time.Time, id wave.ID, reason string) {
	r := h.predict()
	w := r.m.wave(id)
	var want error
	switch {
	case w == nil:
		want = ports.ErrNotFound
	case reason == "":
		want = shared.ErrValidation
	case w.state != wave.StateOpen:
		want = shared.ErrIllegalTransition
	default:
		w.state, w.reason, w.version = wave.StateCancelled, reason, w.version+1
		r.emit(wave.DeliveryWaveCancelled{Header: shared.Header{Version: w.version, At: now}, WaveID: w.id, Reason: reason})
		for _, in := range w.inds {
			r.reinduct(in.tn, in.key, "cancel")
		}
	}
	h.exec(t, "CancelWave", r, want, func() error {
		_, err := usecases.NewCancelWave(h.deps).Execute(context.Background(), usecases.CancelWaveCommand{WaveID: id, Reason: reason})
		return err
	})
}

// check compares every stored wave and history with the model.
func (h *smHarness) check(t *rapid.T) {
	h.checkWaves(t)
	h.checkHistories(t)
}

func (h *smHarness) checkWaves(t *rapid.T) {
	ctx := context.Background()
	for _, w := range h.model.waves {
		got, err := h.deps.Waves.Get(ctx, w.id)
		if err != nil {
			t.Fatalf("wave %s: %v", w.id, err)
		}
		want := make([]wave.Induction, 0, len(w.inds))
		for _, in := range w.inds {
			want = append(want, wave.Induction{TrackingNumber: in.tn, StopKey: in.key, Kind: wave.KindDelivery, At: in.at})
		}
		if got.State() != w.state || got.Version() != w.version || got.AssignedStops() != w.stops() || got.CancelReason() != w.reason ||
			!reflect.DeepEqual(append([]wave.Induction{}, got.Inductions()...), want) {
			t.Fatalf("stored wave %s is %+v, model %+v", w.id, got.Snapshot(), *w)
		}
	}
}

func (h *smHarness) checkHistories(t *rapid.T) {
	ctx := context.Background()
	for _, tn := range append(slices.Clone(smPool), "has space") {
		p, ok := h.model.pkgs[tn]
		got, err := h.deps.Histories.Get(ctx, tn)
		if !ok {
			if !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("history of %s exists (%v, %v) but the package never arrived", tn, got, err)
			}
			continue
		}
		if err != nil || got.Status() != p.status || got.Version() != p.version || got.AssignmentID() != p.assignment || !got.ArrivedAt().Equal(p.arrived) {
			t.Fatalf("stored history of %s is %+v (%v), model %+v", tn, got, err, *p)
		}
	}
}

func (h *smHarness) states() []string {
	var out []string
	for _, w := range h.model.waves {
		out = append(out, "wave:"+string(w.state))
	}
	for _, p := range h.model.pkgs {
		out = append(out, "package:"+string(p.status))
	}
	return out
}

func runServiceModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := newSMHarness(cov)
		cov.repeat(t, map[string]func(*rapid.T){
			"schedule": h.schedule, "schedule2": h.schedule, "label": h.label, "arrive": h.arrive, "arrive2": h.arrive, "redeliver": h.redeliver,
			"close": h.closeInduction, "dispatch": h.dispatch, "cancel": h.cancel, "relay": h.relay,
		}, h.check, h.states)
	})
}

// TestInductionServiceModelProp drives the induction use cases over the
// in-memory adapters with random commands and compares every outcome with an
// independent model: which wave takes each package (earliest eligible cutoff
// with room for its stop), which packages wait and when the sweep, a
// dispatch leftover or a cancel moves them, every published event as a whole
// value and its CloudEvents type and subject, and every stored wave and
// history. A refused command changes nothing; a redelivered CloudEvent (same
// id) claims nothing and publishes nothing.
func TestInductionServiceModelProp(t *testing.T) { runServiceModel(t, nil) }

// TestInductionServiceModelPropCoverage: at rapid's default 100 checks (three
// pooled runs: ~30 outcomes) every command is accepted and refused, packages
// are placed, deferred, swept, moved and unplaced, a full wave is skipped and
// a redelivery is ignored.
func TestInductionServiceModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 3 {
		runServiceModel(t, cov)
	}
	t.Logf("outcomes %v", cov.actions)
	for _, c := range []string{
		"ok:ScheduleWave", "refused:ScheduleWave:" + usecases.ErrUnknownStation.Error(), "refused:ScheduleWave:" + shared.ErrValidation.Error(),
		"ok:LabelIssued", "ok:LoadArrived", "ok:CloseInduction", "refused:CloseInduction:" + shared.ErrIllegalTransition.Error(),
		"refused:CloseInduction:" + ports.ErrNotFound.Error(), "ok:DispatchWave", "refused:DispatchWave:" + shared.ErrIllegalTransition.Error(),
		"ok:CancelWave", "refused:CancelWave:" + shared.ErrIllegalTransition.Error(), "refused:CancelWave:" + shared.ErrValidation.Error(),
		"arrive:placed", "arrive:deferred", "arrive:ignored", "retry:placed", "retry:still-waiting", "place:skip-full", "place:shared-stop",
		"dispatch:moved", "dispatch:unplaced", "cancel:moved", "cancel:unplaced", "redelivered:label", "redelivered:arrival", "arrival:not-a-station", "published",
	} {
		cov.declare(c)
	}
	cov.require(t, "wave:OPEN", "wave:INDUCTION_CLOSED", "wave:COMPLETED", "wave:CANCELLED", "package:AT_STATION", "package:INDUCTED")
}
