package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"pgregory.net/rapid"

	handler "github.com/claudioed/last-mile-delivery/internal/adapters/inbound/http"
	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// The Idempotency-Key model drives the real router (RequireIdempotencyKey over
// the in-memory store and the in-memory service) with wave commands, retries
// of the previous request under the same key, and reuses of that key for
// another request. The model predicts each fresh answer (status and slug) from
// its own map of waves, whether the answer is stored (2xx, or a problem whose
// declared replay class is FINAL or OUTCOME, ADR 0019), and the outbox: a
// stored answer replays byte for byte with Idempotency-Replayed: true and adds
// no event; a key reused for another request is 409 idempotency-key-reused; an
// answer that is not stored lets a retry execute again on the current state.

type imStored struct {
	request string // method, path and body the key was first used with
	status  int
	body    string
}

type imModel struct {
	waves   map[string]wave.State
	order   []string
	zz      bool // node-zz-09 registered as a delivery station
	stored  map[string]imStored
	events  int
	classes map[string]string // problem slug -> declared replay class
}

// imOutcome is the predicted fresh answer of one request.
type imOutcome struct {
	status int
	slug   string // empty for a 2xx
	events int
	apply  func(id string) // runs on acceptance; id is the created wave's id
}

type imRequest struct {
	key, path, body string
	predict         func() imOutcome
}

type imHarness struct {
	cov  *modelCoverage
	app  *app
	m    *imModel
	n    int
	last *imRequest
}

func (h *imHarness) freshKey() string {
	h.n++
	return fmt.Sprintf("key-%d", h.n)
}

// send runs one request against the router and the model.
func (h *imHarness) send(t *rapid.T, req *imRequest) {
	h.last = req
	request := http.MethodPost + " " + req.path + " " + req.body
	prev, stored := h.m.stored[req.key]
	r := h.app.do(http.MethodPost, req.path, req.body, map[string]string{handler.IdempotencyKeyHeader: req.key})
	switch {
	case stored && prev.request == request:
		if r.Code != prev.status || r.Body != prev.body || r.Header.Get(handler.ReplayedHeader) != "true" {
			t.Fatalf("retry of %s = %d %s (replayed %q), want the stored %d %s", request, r.Code, r.Body, r.Header.Get(handler.ReplayedHeader), prev.status, prev.body)
		}
		h.cov.ran("replayed")
	case stored:
		if r.Code != http.StatusConflict || imSlug(r) != "idempotency-key-reused" {
			t.Fatalf("key %s reused for %s = %d %s, want 409 idempotency-key-reused", req.key, request, r.Code, r.Body)
		}
		h.cov.ran("reused-refused")
	default:
		h.fresh(t, req, request, r)
	}
}

func imSlug(r reply) string {
	var p struct {
		Type string `json:"type"`
	}
	if r.Header.Get("Content-Type") != "application/problem+json" || json.Unmarshal([]byte(r.Body), &p) != nil {
		return ""
	}
	return p.Type
}

// fresh checks an answer the store did not hold: the predicted status and
// slug, the outbox growth, and whether the store keeps it.
func (h *imHarness) fresh(t *rapid.T, req *imRequest, request string, r reply) {
	want := req.predict()
	if r.Code != want.status || imSlug(r) != want.slug || r.Header.Get(handler.ReplayedHeader) != "" {
		t.Fatalf("%s = %d %s, model %d %q", request, r.Code, r.Body, want.status, want.slug)
	}
	if want.slug == "" {
		var v struct {
			WaveID string `json:"waveId"`
		}
		if json.Unmarshal([]byte(r.Body), &v) != nil || v.WaveID == "" {
			t.Fatalf("%s answered %s without a waveId", request, r.Body)
		}
		if want.apply != nil {
			want.apply(v.WaveID)
		}
		h.m.events += want.events
	}
	class := h.m.classes[want.slug]
	if want.slug == "" || class == "FINAL" || class == "OUTCOME" {
		h.m.stored[req.key] = imStored{request: request, status: r.Code, body: r.Body}
		h.cov.ran("stored:" + fmt.Sprint(want.status))
	} else {
		h.cov.ran("not-stored:" + want.slug)
	}
}

func (h *imHarness) schedule(t *rapid.T) {
	station := rapid.SampledFrom([]string{"node-ds-01", "node-ds-01", "node-zz-09"}).Draw(t, "station")
	capacity := rapid.SampledFrom([]int{3, 3, -1}).Draw(t, "capacity")
	h.send(t, h.scheduleRequest(h.freshKey(), station, capacity))
}

func (h *imHarness) scheduleRequest(key, station string, capacity int) *imRequest {
	body := fmt.Sprintf(`{"stationNodeId":%q,"serviceDate":"2026-10-24","inductCutoffAt":"2026-10-24T08:00:00Z","windowStart":"2026-10-24T12:00:00Z","windowEnd":"2026-10-24T20:00:00Z","stopCapacity":%d}`, station, capacity)
	return &imRequest{key: key, path: "/waves", body: body, predict: func() imOutcome {
		switch {
		case station != "node-ds-01" && !h.m.zz:
			return imOutcome{status: http.StatusUnprocessableEntity, slug: "unknown-station"}
		case capacity < 0:
			return imOutcome{status: http.StatusUnprocessableEntity, slug: "validation-failed"}
		}
		return imOutcome{status: http.StatusCreated, events: 1, apply: func(id string) {
			if _, dup := h.m.waves[id]; dup {
				panic("a created wave reused id " + id)
			}
			h.m.waves[id] = wave.StateOpen
			h.m.order = append(h.m.order, id)
		}}
	}}
}

func (h *imHarness) pickWave(t *rapid.T) string {
	if len(h.m.order) == 0 || rapid.IntRange(0, 7).Draw(t, "unknownWave") == 0 {
		return "wave-999"
	}
	return rapid.SampledFrom(h.m.order).Draw(t, "wave")
}

// move is a wave command that is legal only from OPEN: induction closure (no
// event) or cancellation (DeliveryWaveCancelled; the waves hold no package).
func (h *imHarness) move(t *rapid.T, kind string) {
	h.send(t, h.moveRequest(h.freshKey(), h.pickWave(t), kind))
}

func (h *imHarness) moveRequest(key, id, kind string) *imRequest {
	to, body, events := wave.StateInductionClosed, "", 0
	if kind == "cancellations" {
		to, body, events = wave.StateCancelled, `{"reason":"dock closed"}`, 1
	}
	return &imRequest{key: key, path: "/waves/" + id + "/" + kind, body: body, predict: func() imOutcome {
		state, ok := h.m.waves[id]
		switch {
		case !ok:
			return imOutcome{status: http.StatusNotFound, slug: "not-found"}
		case state != wave.StateOpen:
			return imOutcome{status: http.StatusConflict, slug: "illegal-transition"}
		}
		return imOutcome{status: http.StatusOK, events: events, apply: func(string) { h.m.waves[id] = to }}
	}}
}

func (h *imHarness) closeInduction(t *rapid.T) { h.move(t, "induction-closures") }

func (h *imHarness) cancel(t *rapid.T) { h.move(t, "cancellations") }

// retry re-sends the previous request with the same key and body.
func (h *imHarness) retry(t *rapid.T) {
	if h.last == nil {
		h.schedule(t)
		return
	}
	h.send(t, h.last)
}

// reuse sends another request under the previous key: a valid schedule (another
// body), or an induction closure of another wave (the same empty body, another
// path), so the fingerprint must cover the path as well as the body.
func (h *imHarness) reuse(t *rapid.T) {
	if h.last == nil {
		h.schedule(t)
		return
	}
	if rapid.Bool().Draw(t, "reuseOnPath") {
		other := "wave-998"
		if id := h.pickWave(t); h.last.path != "/waves/"+id+"/induction-closures" {
			other = id
		}
		h.send(t, h.moveRequest(h.last.key, other, "induction-closures"))
		return
	}
	h.send(t, h.scheduleRequest(h.last.key, "node-ds-01", 2))
}

// register makes node-zz-09 a known delivery station (the NodeRegistered
// consumer's effect), so a retry of a refused unknown-station schedule, which
// was not stored, now executes and succeeds.
func (h *imHarness) register(t *rapid.T) {
	if h.m.zz {
		h.schedule(t)
		return
	}
	if err := h.app.deps.Stations.Save(context.Background(), views.Station{NodeID: "node-zz-09", NodeType: views.DeliveryStation, RegionID: "region-se"}); err != nil {
		t.Fatalf("register station: %v", err)
	}
	h.m.zz = true
}

func (h *imHarness) check(t *rapid.T) {
	c := h.app.store.Counts()
	if c.OutboxEvents != h.m.events || c.Waves != len(h.m.waves) || h.app.idem.Stored() != len(h.m.stored) {
		t.Fatalf("outbox %d waves %d stored keys %d, model %d %d %d", c.OutboxEvents, c.Waves, h.app.idem.Stored(), h.m.events, len(h.m.waves), len(h.m.stored))
	}
	for id, state := range h.m.waves {
		w, err := h.app.deps.Waves.Get(context.Background(), wave.ID(id))
		if err != nil || w.State() != state {
			t.Fatalf("wave %s is %v (%v), model %s", id, w, err, state)
		}
	}
}

func (h *imHarness) states() []string {
	var out []string
	for _, s := range h.m.waves {
		out = append(out, "wave:"+string(s))
	}
	return out
}

func imClasses() map[string]string {
	out := map[string]string{}
	for _, e := range handler.ReplayCatalogue() {
		out[e.Slug] = e.Class
	}
	return out
}

func runIdempotencyModel(t *testing.T, cov *modelCoverage) {
	classes := imClasses()
	rapid.Check(t, func(rt *rapid.T) {
		h := &imHarness{cov: cov, app: newApp(t), m: &imModel{waves: map[string]wave.State{}, stored: map[string]imStored{}, classes: classes}}
		cov.repeat(rt, map[string]func(*rapid.T){
			"schedule": h.schedule, "close": h.closeInduction, "cancel": h.cancel, "retry": h.retry, "retry2": h.retry, "reuse": h.reuse, "register": h.register,
		}, h.check, h.states)
	})
}

// TestIdempotencyKeyModelProp: over random wave commands, retries and key
// reuses, the router answers every request as the model predicts: a stored
// answer replays byte for byte and adds no event, a reused key is 409, an
// answer the replay class does not store is executed again on retry, and the
// outbox, the waves and the stored keys match the model after every request.
func TestIdempotencyKeyModelProp(t *testing.T) { runIdempotencyModel(t, nil) }

// TestIdempotencyKeyModelPropCoverage: at rapid's default 100 checks the
// generator replays a stored 201, a stored 200 and a stored 422, re-executes a
// not-stored refusal (unknown station, illegal transition, not found), refuses
// a reused key, and reaches every wave state the commands can produce.
func TestIdempotencyKeyModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runIdempotencyModel(t, cov)
	for _, c := range []string{"replayed", "reused-refused", "stored:201", "stored:200", "stored:422", "not-stored:unknown-station", "not-stored:illegal-transition", "not-stored:not-found"} {
		cov.declare(c)
	}
	cov.require(t, "wave:OPEN", "wave:INDUCTION_CLOSED", "wave:CANCELLED")
}
