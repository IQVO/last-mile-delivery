package partner

import (
	"errors"
	"reflect"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// pmEntry is the model of one contracted partner: what the documented rules
// say the aggregate holds. The identity is written from the Contract input,
// never read back from the aggregate.
type pmEntry struct {
	id       ID
	station  string
	capacity int
	active   bool
	version  int64
}

// pmView is everything a partner shows through its getters.
type pmView struct {
	ID       ID
	Station  string
	Capacity int
	State    State
	Active   bool
	Version  int64
}

func pmViewOf(p *DeliveryServicePartner) pmView {
	return pmView{ID: p.ID(), Station: p.StationNodeID(), Capacity: p.VanCapacity(), State: p.State(), Active: p.Active(), Version: p.Version()}
}

func (e pmEntry) view() pmView {
	state := StateInactive
	if e.active {
		state = StateActive
	}
	return pmView{ID: e.id, Station: e.station, Capacity: e.capacity, State: state, Active: e.active, Version: e.version}
}

// pmHarness drives a fleet of partners: Contract (valid and each rule broken)
// and Deactivate (legal on ACTIVE, illegal on INACTIVE).
type pmHarness struct {
	cov      *modelCoverage
	partners []*DeliveryServicePartner
	model    []pmEntry
}

// contract draws a Contract input with boundary capacities and broken ids and
// predicts the outcome in rule order: ids first (ErrValidation), then the van
// capacity (ErrInvalidVanCapacity).
func (h *pmHarness) contract(t *rapid.T) {
	in := NewPartner{
		ID:            ID(rapid.SampledFrom([]string{"dsp-1", "dsp-2", "dsp-1", "", "has space", "-lead"}).Draw(t, "id")),
		StationNodeID: rapid.SampledFrom([]string{"node-ds-01", "node-ds-02", "node-ds-01", "", "a/b"}).Draw(t, "station"),
		VanCapacity:   rapid.SampledFrom([]int{1, 2, 40, MaxVanCapacity, 0, -1, MaxVanCapacity + 1}).Draw(t, "capacity"),
	}
	var want error
	switch {
	case !shared.ValidID(string(in.ID)) || !shared.ValidID(in.StationNodeID):
		want = shared.ErrValidation
	case in.VanCapacity < 1 || in.VanCapacity > MaxVanCapacity:
		want = ErrInvalidVanCapacity
	}
	p, err := Contract(in)
	if want != nil {
		if p != nil || !errors.Is(err, want) {
			t.Fatalf("Contract(%+v) = %v, %v, want %v", in, p, err, want)
		}
		if errors.Is(err, shared.ErrValidation) == errors.Is(err, ErrInvalidVanCapacity) {
			t.Fatalf("Contract(%+v): %v is not exactly one of the two refusals", in, err)
		}
		h.cov.ran("refused:contract")
		return
	}
	if err != nil {
		t.Fatalf("Contract(%+v): %v", in, err)
	}
	h.partners = append(h.partners, p)
	h.model = append(h.model, pmEntry{id: in.ID, station: in.StationNodeID, capacity: in.VanCapacity, active: true, version: 1})
	h.cov.ran("ok:contract")
}

// deactivate picks a contracted partner; ACTIVE moves to INACTIVE at
// version+1, INACTIVE is an illegal transition that changes nothing.
func (h *pmHarness) deactivate(t *rapid.T) {
	if len(h.partners) == 0 {
		t.Skip("no partner contracted yet")
	}
	i := rapid.IntRange(0, len(h.partners)-1).Draw(t, "partner")
	p, m := h.partners[i], &h.model[i]
	before := p.Snapshot()
	err := p.Deactivate()
	if !m.active {
		if !errors.Is(err, shared.ErrIllegalTransition) || !reflect.DeepEqual(p.Snapshot(), before) {
			t.Fatalf("Deactivate of an INACTIVE partner = %v and changed it to %+v", err, p.Snapshot())
		}
		h.cov.ran("refused:deactivate")
		return
	}
	if err != nil {
		t.Fatalf("Deactivate of an ACTIVE partner: %v", err)
	}
	m.active = false
	m.version++
	h.cov.ran("ok:deactivate")
}

// check: every partner shows exactly the model through its getters, its
// snapshot is the model, and Restore(Snapshot) gives the same partner back.
func (h *pmHarness) check(t *rapid.T) {
	for i, p := range h.partners {
		want := h.model[i].view()
		if got := pmViewOf(p); got != want {
			t.Fatalf("partner %d is %+v, model %+v", i, got, want)
		}
		snap := p.Snapshot()
		if wantSnap := (Snapshot{ID: want.ID, StationNodeID: want.Station, VanCapacity: want.Capacity, State: want.State, Version: want.Version}); snap != wantSnap {
			t.Fatalf("snapshot %+v, model %+v", snap, wantSnap)
		}
		back, err := Restore(snap)
		if err != nil || pmViewOf(back) != want {
			t.Fatalf("Restore(Snapshot()) = %v, %v, want %+v", back, err, want)
		}
	}
}

func (h *pmHarness) states() []string {
	var out []string
	for _, m := range h.model {
		out = append(out, string(m.view().State))
	}
	return out
}

func runPartnerModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := &pmHarness{cov: cov}
		cov.repeat(t, map[string]func(*rapid.T){"contract": h.contract, "deactivate": h.deactivate}, h.check, h.states)
	})
}

// TestPartnerModelProp drives a fleet of partners through random Contract and
// Deactivate commands, valid and invalid (broken ids, van capacities 0, -1 and
// one beyond MaxVanCapacity, a second deactivation) and checks every outcome
// against an independent model: a refusal returns the documented sentinel and
// changes nothing, an acceptance is version 1 ACTIVE (Contract) or version+1
// INACTIVE (Deactivate), and every partner restores from its own snapshot.
func TestPartnerModelProp(t *testing.T) { runPartnerModel(t, nil) }

// TestPartnerModelPropCoverage: the generator reaches both states and both
// outcomes of every command at rapid's default 100 checks.
func TestPartnerModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runPartnerModel(t, cov)
	for _, a := range []string{"ok:contract", "refused:contract", "ok:deactivate", "refused:deactivate"} {
		cov.declare(a)
	}
	cov.require(t, string(StateActive), string(StateInactive))
}
