package partner

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// TestContractAcceptsExactlyValidPartnersProp: Contract succeeds exactly when
// the partner and station ids are valid and the van capacity is 1..MaxVanCapacity;
// a success is an ACTIVE version 1 partner that restores from its own snapshot,
// a refusal is ErrValidation (ids) or ErrInvalidVanCapacity and returns no partner.
func TestContractAcceptsExactlyValidPartnersProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := NewPartner{
			ID:            ID(rapid.SampledFrom([]string{"dsp-1", "dsp-1", "", "has space", strings.Repeat("d", shared.MaxID+1)}).Draw(t, "id")),
			StationNodeID: rapid.SampledFrom([]string{"node-ds-01", "node-ds-01", "", "a/b"}).Draw(t, "station"),
			VanCapacity:   rapid.SampledFrom([]int{1, 2, 40, MaxVanCapacity, MaxVanCapacity + 1, 0, -1}).Draw(t, "capacity"),
		}
		propCheckContract(t, in)
	})
}

func propCheckContract(t *rapid.T, in NewPartner) {
	t.Helper()
	idsOK := shared.ValidID(string(in.ID)) && shared.ValidID(in.StationNodeID)
	capOK := in.VanCapacity >= 1 && in.VanCapacity <= MaxVanCapacity
	p, err := Contract(in)
	switch {
	case !idsOK:
		if p != nil || !errors.Is(err, shared.ErrValidation) {
			t.Fatalf("Contract(%+v) = %v, %v, want a validation refusal", in, p, err)
		}
	case !capOK:
		if p != nil || !errors.Is(err, ErrInvalidVanCapacity) {
			t.Fatalf("Contract(%+v) = %v, %v, want ErrInvalidVanCapacity", in, p, err)
		}
	default:
		propAcceptedPartner(t, in, p, err)
	}
}

func propAcceptedPartner(t *rapid.T, in NewPartner, p *DeliveryServicePartner, err error) {
	t.Helper()
	if err != nil || !p.Active() || p.Version() != 1 || p.VanCapacity() != in.VanCapacity {
		t.Fatalf("Contract(%+v) = %v, %v", in, p, err)
	}
	back, err := Restore(p.Snapshot())
	if err != nil || !reflect.DeepEqual(back.Snapshot(), p.Snapshot()) {
		t.Fatalf("snapshot does not restore unchanged: %v", err)
	}
}

// TestDeactivateIsOneWayProp: an ACTIVE partner deactivates once (version+1,
// INACTIVE); every later deactivation is an illegal transition that changes
// nothing; the partner restores from its snapshot in either state.
func TestDeactivateIsOneWayProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p, err := Contract(NewPartner{ID: "dsp-1", StationNodeID: "node-ds-01", VanCapacity: rapid.IntRange(1, 50).Draw(t, "capacity")})
		if err != nil {
			t.Fatalf("contract: %v", err)
		}
		first := true
		for range rapid.IntRange(1, 4).Draw(t, "deactivations") {
			before := p.Snapshot()
			err := p.Deactivate()
			if first {
				if err != nil || p.Active() || p.State() != StateInactive || p.Version() != before.Version+1 {
					t.Fatalf("first deactivation: %v, state %s, version %d", err, p.State(), p.Version())
				}
				first = false
			} else if !errors.Is(err, shared.ErrIllegalTransition) || !reflect.DeepEqual(before, p.Snapshot()) {
				t.Fatalf("repeated deactivation: %v, snapshot changed: %v", err, !reflect.DeepEqual(before, p.Snapshot()))
			}
			if back, err := Restore(p.Snapshot()); err != nil || !reflect.DeepEqual(back.Snapshot(), p.Snapshot()) {
				t.Fatalf("snapshot does not restore unchanged: %v", err)
			}
		}
	})
}

// FuzzRestoreSnapshotJSON: a persisted partner, however corrupt, never panics
// Restore; a refusal is an invalid-snapshot error; an accepted row has a van
// capacity in 1..MaxVanCapacity and a known state, and snapshots back to itself.
func FuzzRestoreSnapshotJSON(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `null`,
		`{"ID":"dsp-1","StationNodeID":"node-ds-01","VanCapacity":5,"State":"ACTIVE","Version":1}`,
		`{"ID":"dsp-1","StationNodeID":"node-ds-01","VanCapacity":0,"State":"ACTIVE","Version":1}`,
		`{"ID":"dsp-1","StationNodeID":"node-ds-01","VanCapacity":2147483648,"State":"INACTIVE","Version":2}`,
		`{"ID":"dsp-1","StationNodeID":"node-ds-01","VanCapacity":5,"State":"PAUSED","Version":1}`,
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
		if p.VanCapacity() < 1 || p.VanCapacity() > MaxVanCapacity || (p.State() != StateActive && p.State() != StateInactive) || p.Version() < 1 {
			t.Fatalf("accepted a partner with capacity %d, state %s, version %d", p.VanCapacity(), p.State(), p.Version())
		}
		back, err := Restore(p.Snapshot())
		if err != nil || !reflect.DeepEqual(back.Snapshot(), p.Snapshot()) {
			t.Fatalf("an accepted row does not restore from its own snapshot: %v", err)
		}
	})
}
