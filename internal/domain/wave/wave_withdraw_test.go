package wave_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

var withdrawNow = time.Date(2026, 10, 24, 6, 0, 0, 0, time.UTC)

// sharedStopWave is an OPEN wave with two packages of one stop.
func sharedStopWave(t *testing.T) *wave.DeliveryWave {
	t.Helper()
	now := withdrawNow
	w, _, err := wave.Schedule(wave.NewWave{
		ID: "w-1", StationNodeID: "node-1", ServiceDate: "2026-10-24", InductCutoffAt: now.Add(time.Hour),
		WindowStart: now.Add(2 * time.Hour), WindowEnd: now.Add(3 * time.Hour), StopCapacity: 2,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, tn := range []string{"TRK-1", "TRK-2"} {
		if _, err := w.Induct(tn, "k-a", wave.KindDelivery, now, now); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func TestWithdrawFromASharedStopKeepsIt(t *testing.T) {
	w := sharedStopWave(t)
	version := w.Snapshot().Version
	events, err := w.Withdraw("TRK-1", withdrawNow)
	if err != nil || len(events) != 0 || w.Has("TRK-1") || !w.Has("TRK-2") {
		t.Fatalf("events = %v, err = %v", events, err)
	}
	if s := w.Snapshot(); s.AssignedStops != 1 || s.Version != version+1 {
		t.Fatalf("snapshot = %+v", s)
	}
}

func TestWithdrawOfTheLastPackageFreesTheStop(t *testing.T) {
	w := sharedStopWave(t)
	if _, err := w.Withdraw("TRK-1", withdrawNow); err != nil {
		t.Fatal(err)
	}
	events, err := w.Withdraw("TRK-2", withdrawNow)
	if err != nil || len(events) != 1 {
		t.Fatalf("events = %v, err = %v", events, err)
	}
	if ev, ok := events[0].(wave.DeliveryWaveCapacityChanged); !ok || ev.AssignedStops != 0 || ev.RemainingStops != 2 {
		t.Fatalf("event = %+v", events[0])
	}
}

func TestWithdrawRefusals(t *testing.T) {
	w := sharedStopWave(t)
	if _, err := w.Withdraw("TRK-9", withdrawNow); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("unknown package: %v", err)
	}
	if err := w.CloseInduction(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Withdraw("TRK-1", withdrawNow); !errors.Is(err, wave.ErrInductionClosed) {
		t.Fatalf("closed wave: %v", err)
	}
}
