package route_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

func closedWaveWith(t *testing.T, closed bool) *wave.DeliveryWave {
	t.Helper()
	now := time.Date(2026, 10, 24, 6, 0, 0, 0, time.UTC)
	w, _, err := wave.Schedule(wave.NewWave{
		ID: "wave-1", StationNodeID: "node-ds-01", ServiceDate: "2026-10-24", InductCutoffAt: now.Add(time.Hour),
		WindowStart: now.Add(2 * time.Hour), WindowEnd: now.Add(10 * time.Hour), StopCapacity: 5,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Induct("TRK-1", "k-a", wave.KindDelivery, now, now); err != nil {
		t.Fatal(err)
	}
	if closed {
		if err := w.CloseInduction(); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func oneStop(tn string) []route.Stop {
	return []route.Stop{{No: 1, TrackingNumbers: []string{tn}}}
}

func TestPlanUnassigned(t *testing.T) {
	w := closedWaveWith(t, true)
	r, err := route.PlanUnassigned("route-1", oneStop("TRK-1"), route.Planning{Wave: w})
	if err != nil {
		t.Fatal(err)
	}
	if r.State() != route.StateUnassigned || r.DSPID() != "" || r.Version() != 1 || r.WaveID() != "wave-1" || r.StationNodeID() != "node-ds-01" {
		t.Fatalf("snapshot = %+v", r.Snapshot())
	}
	if _, err := r.Start(time.Now(), w); !errors.Is(err, shared.ErrIllegalTransition) {
		t.Fatalf("start = %v, want illegal transition", err)
	}
}

func TestPlanUnassignedRefusals(t *testing.T) {
	closed, open := closedWaveWith(t, true), closedWaveWith(t, false)
	cases := []struct {
		name  string
		id    route.ID
		stops []route.Stop
		pl    route.Planning
		want  error
	}{
		{"no id", "", oneStop("TRK-1"), route.Planning{Wave: closed}, shared.ErrValidation},
		{"no wave", "route-1", oneStop("TRK-1"), route.Planning{}, shared.ErrValidation},
		{"no stops", "route-1", nil, route.Planning{Wave: closed}, shared.ErrValidation},
		{"open wave", "route-1", oneStop("TRK-1"), route.Planning{Wave: open}, shared.ErrIllegalTransition},
		{"not inducted", "route-1", oneStop("TRK-9"), route.Planning{Wave: closed}, route.ErrPackageNotInducted},
		{"already routed", "route-1", oneStop("TRK-1"), route.Planning{Wave: closed, Routed: map[string]bool{"TRK-1": true}}, route.ErrPackageAlreadyRouted},
	}
	for _, c := range cases {
		if _, err := route.PlanUnassigned(c.id, c.stops, c.pl); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

func TestRestoreTiesTheDSPIDToTheState(t *testing.T) {
	base := route.Snapshot{ID: "route-1", WaveID: "wave-1", StationNodeID: "node-ds-01", Stops: oneStop("TRK-1"), Version: 1}
	cases := []struct {
		name  string
		state route.State
		dsp   string
		ok    bool
	}{
		{"unassigned without", route.StateUnassigned, "", true},
		{"unassigned with", route.StateUnassigned, "dsp-1", false},
		{"planned without", route.StatePlanned, "", false},
	}
	for _, c := range cases {
		s := base
		s.State = c.state
		if c.dsp != "" {
			s.DSPID = "dsp-1"
		}
		if _, err := route.Restore(s); (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
	s := base
	s.State = route.StateUnassigned
	s.Attempts = []route.Attempt{{TrackingNumber: "TRK-1", Outcome: route.OutcomeDelivered, At: time.Now()}}
	if _, err := route.Restore(s); err == nil {
		t.Error("an UNASSIGNED route with an attempt must be corrupt")
	}
}

// The planning instant is kept, to the microsecond the store holds, and round-trips.
func TestPlanUnassignedKeepsThePlanningInstant(t *testing.T) {
	w := closedWaveWith(t, true)
	at := time.Date(2026, 10, 24, 6, 0, 0, 1500, time.UTC)
	r, err := route.PlanUnassigned("route-1", oneStop("TRK-1"), route.Planning{Wave: w, At: at})
	if err != nil {
		t.Fatal(err)
	}
	again, err := route.Restore(r.Snapshot())
	if err != nil || !again.PlannedAt().Equal(at.Truncate(time.Microsecond)) {
		t.Fatalf("plannedAt = %v, %v", again.PlannedAt(), err)
	}
}
