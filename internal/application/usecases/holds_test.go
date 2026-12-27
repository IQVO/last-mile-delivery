package usecases_test

import (
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// t0 is 2026-10-24 06:00 UTC; the station is in America/Sao_Paulo.
func (e *env) holdRequest(t *testing.T, eventID, changeID, assignment, date string, numbers ...string) {
	t.Helper()
	noErr(t, usecases.NewHoldDelivery(e.deps).Execute(t.Context(), usecases.DeliveryChangeRequestedCommand{
		EventID: eventID, EventType: "DeliveryChangeRequested",
		Request: hold.Request{ChangeID: changeID, OrderID: "o-1", GroupNo: 1, AssignmentID: assignment, NotBeforeDate: date, TrackingNumbers: numbers},
	}))
}

func (e *env) holdLabel(t *testing.T, tn, assignment string) {
	t.Helper()
	noErr(t, e.store.PackageStops().Save(t.Context(), views.PackageStop{TrackingNumber: tn, StopKey: "k-" + tn, AssignmentID: assignment, DestinationPostalPrefix: "01"}))
}

func (e *env) arriveAt(t *testing.T, eventID string, numbers ...string) {
	t.Helper()
	noErr(t, usecases.NewInductOnArrival(e.deps).Execute(t.Context(), usecases.LoadArrivedCommand{
		EventID: eventID, EventType: "LoadArrived", LoadID: "load-" + eventID, DestinationNodeID: "node-ds-01", NodeType: views.DeliveryStation,
		TrackingNumbers: numbers, ArrivedAt: e.clock.Now(),
	}))
}

func (e *env) holdWave(t *testing.T, date string, cutoffHours int) string {
	t.Helper()
	cutoff := t0.Add(time.Duration(cutoffHours) * time.Hour)
	v, err := usecases.NewScheduleWave(e.deps).Execute(t.Context(), usecases.ScheduleWaveCommand{
		StationNodeID: "node-ds-01", ServiceDate: date, InductCutoffAt: cutoff, WindowStart: cutoff.Add(time.Hour), WindowEnd: cutoff.Add(3 * time.Hour), StopCapacity: 5,
	})
	noErr(t, err)
	return v.WaveID
}

func holdEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	noErr(t, e.store.Stations().Save(t.Context(), views.Station{NodeID: "node-ds-01", NodeType: views.DeliveryStation, Timezone: "America/Sao_Paulo"}))
	_, err := e.store.ServiceAreas().Save(t.Context(), views.ServiceArea{PostalPrefix: "01", StationNodeID: "node-ds-01", AssignmentVersion: 1})
	noErr(t, err)
	return e
}

func (e *env) lastHoldAnswer(t *testing.T) (string, string) {
	t.Helper()
	events := e.store.Outbox().Events()
	switch ev := events[len(events)-1].(type) {
	case hold.DeliveryHoldAccepted:
		return ev.EventName(), ""
	case hold.DeliveryHoldRefused:
		return ev.EventName(), ev.Reason
	default:
		t.Fatalf("last event is %s", ev.EventName())
		return "", ""
	}
}

func TestHeldPackageWaitsSilentlyAndJoinsTheLaterWave(t *testing.T) {
	for _, c := range []struct {
		name  string
		label func(e *env)
	}{
		{"matched by tracking number without label data", func(*env) {}},
		{"matched by the label's assignment", func(e *env) { e.holdLabel(t, "TRK-9", "a-1") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := holdEnv(t)
			c.label(e)
			e.holdWave(t, "2026-10-24", 2)
			// The request names no number when the label carries the assignment.
			numbers, tn := []string{"TRK-1"}, "TRK-1"
			if _, err := e.store.PackageStops().Get(t.Context(), "TRK-9"); err == nil {
				numbers, tn = nil, "TRK-9"
			}
			e.holdRequest(t, "ev-h", "c-1", "a-1", "2026-10-26", numbers...)
			before := len(e.eventNames())
			e.arriveAt(t, "ev-a", tn)
			if got := e.eventNames()[before:]; len(got) != 0 {
				t.Fatalf("a held package raised %v", got)
			}
			e.holdWave(t, "2026-10-25", 26) // still too early
			h, err := e.store.Histories().Get(t.Context(), tn)
			noErr(t, err)
			if h.Status() != "AT_STATION" {
				t.Fatalf("status = %s", h.Status())
			}
			e.holdWave(t, "2026-10-26", 50)
			h, err = e.store.Histories().Get(t.Context(), tn)
			noErr(t, err)
			if h.Status() != "INDUCTED" {
				t.Fatalf("status = %s", h.Status())
			}
		})
	}
}

func TestPackageArrivingOnTheHoldDateIsDeferredAsToday(t *testing.T) {
	e := holdEnv(t)
	e.holdRequest(t, "ev-h", "c-1", "a-1", "2026-10-26", "TRK-1")
	e.clock.Set(time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC))
	e.arriveAt(t, "ev-a", "TRK-1")
	e.wantEvents(t, "DeliveryHoldAccepted:a-1", "PackageInductionDeferred:TRK-1")
}

func TestCancellingTheHeldWaveRaisesNoDeferral(t *testing.T) {
	e := holdEnv(t)
	e.holdRequest(t, "ev-h", "c-1", "a-1", "2026-10-26", "TRK-1")
	id := e.holdWave(t, "2026-10-26", 50)
	e.arriveAt(t, "ev-a", "TRK-1")
	before := len(e.eventNames())
	_, err := usecases.NewCancelWave(e.deps).Execute(t.Context(), usecases.CancelWaveCommand{WaveID: wave.ID(id), Reason: "weather"})
	noErr(t, err)
	for _, name := range e.eventNames()[before:] {
		if name == "PackageInductionDeferred:TRK-1" {
			t.Fatal("a held package was announced as deferred")
		}
	}
}

func TestHoldRefusals(t *testing.T) {
	t.Run("already at station", func(t *testing.T) {
		e := holdEnv(t)
		e.holdLabel(t, "TRK-1", "a-1")
		e.arriveAt(t, "ev-a", "TRK-1")
		e.holdRequest(t, "ev-h", "c-1", "a-1", "2026-10-26")
		if name, reason := e.lastHoldAnswer(t); name != "DeliveryHoldRefused" || reason != hold.ReasonAlreadyAtStation {
			t.Fatal(name, reason)
		}
	})
	t.Run("arrived before its label: the tracking number decides", func(t *testing.T) {
		e := holdEnv(t)
		e.arriveAt(t, "ev-a", "TRK-1")
		e.holdRequest(t, "ev-h", "c-1", "a-1", "2026-10-26", "TRK-1")
		if name, reason := e.lastHoldAnswer(t); name != "DeliveryHoldRefused" || reason != hold.ReasonAlreadyAtStation {
			t.Fatal(name, reason)
		}
	})
	t.Run("date passed in the station's zone", func(t *testing.T) {
		e := holdEnv(t)
		e.holdLabel(t, "TRK-1", "a-1")
		e.clock.Set(time.Date(2026, 10, 25, 2, 0, 0, 0, time.UTC)) // 2026-10-24 in Sao Paulo
		e.holdRequest(t, "ev-h1", "c-1", "a-1", "2026-10-24", "TRK-1")
		if name, _ := e.lastHoldAnswer(t); name != "DeliveryHoldAccepted" {
			t.Fatal(name)
		}
		e.holdRequest(t, "ev-h2", "c-2", "a-1", "2026-10-23", "TRK-1")
		if name, reason := e.lastHoldAnswer(t); name != "DeliveryHoldRefused" || reason != hold.ReasonDatePassed {
			t.Fatal(name, reason)
		}
	})
}

func TestRepeatedAndUnusableRequestsPublishNothing(t *testing.T) {
	e := holdEnv(t)
	e.holdRequest(t, "ev-1", "c-1", "a-1", "2026-10-26", "TRK-1")
	e.holdRequest(t, "ev-1", "c-1", "a-1", "2026-10-26", "TRK-1") // redelivery
	e.arriveAt(t, "ev-a", "TRK-1")
	e.holdRequest(t, "ev-2", "c-1", "a-1", "2026-10-26", "TRK-1") // same change, new id
	e.holdRequest(t, "ev-3", "c-2", "a-1", "not a date")
	e.wantEvents(t, "DeliveryHoldAccepted:a-1")
}
