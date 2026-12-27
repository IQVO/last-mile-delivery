package usecases_test

import (
	"slices"
	"testing"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

func (e *env) consumeLabel(t *testing.T, eventID, tn, assignment string) {
	t.Helper()
	noErr(t, usecases.NewApplyLabelIssued(e.deps).Execute(t.Context(), usecases.LabelIssuedCommand{
		EventID: eventID, EventType: "LabelIssued", TrackingNumber: tn, AssignmentID: assignment, StopKey: "k-shared", DestinationPostalPrefix: "01",
	}))
}

func (e *env) inducted(t *testing.T, waveID string) []string {
	t.Helper()
	w, err := e.store.Waves().Get(t.Context(), wave.ID(waveID))
	noErr(t, err)
	out := []string{}
	for _, in := range w.Inductions() {
		out = append(out, in.TrackingNumber)
	}
	return out
}

func (e *env) status(t *testing.T, tn string) string {
	t.Helper()
	h, err := e.store.Histories().Get(t.Context(), tn)
	noErr(t, err)
	return string(h.Status())
}

// The package arrives before its LabelIssued, and the accepted request names no
// tracking number: the hold is applied when the label names the assignment.
func TestLateLabelAppliesTheHold(t *testing.T) {
	for _, c := range []struct {
		name         string
		requestFirst bool
	}{{"request before arrival", true}, {"request after arrival", false}} {
		t.Run(c.name, func(t *testing.T) {
			e := holdEnv(t)
			early := e.holdWave(t, "2026-10-24", 2)
			if c.requestFirst {
				e.holdRequest(t, "ev-h", "c-1", "a-1", "2026-10-26")
			}
			e.arriveAt(t, "ev-a", "TRK-1")
			if !c.requestFirst {
				e.holdRequest(t, "ev-h", "c-1", "a-1", "2026-10-26")
			}
			before := len(e.eventNames())
			e.consumeLabel(t, "ev-l", "TRK-1", "a-1")
			if got := e.inducted(t, early); len(got) != 0 || e.status(t, "TRK-1") != "AT_STATION" {
				t.Fatalf("inducted = %v, status = %s", got, e.status(t, "TRK-1"))
			}
			if got, want := e.eventNames()[before:], []string{"DeliveryWaveCapacityChanged:" + early}; !slices.Equal(got, want) {
				t.Fatalf("events = %v, want %v", got, want)
			}
			late := e.holdWave(t, "2026-10-26", 50)
			if got := e.inducted(t, late); !slices.Equal(got, []string{"TRK-1"}) || e.status(t, "TRK-1") != "INDUCTED" {
				t.Fatalf("late wave = %v", got)
			}
		})
	}
}

func TestLateLabelMovesTheHeldPackageToAnExistingLaterWave(t *testing.T) {
	e := holdEnv(t)
	early := e.holdWave(t, "2026-10-24", 2)
	late := e.holdWave(t, "2026-10-26", 50)
	e.holdRequest(t, "ev-h", "c-1", "a-1", "2026-10-26")
	e.arriveAt(t, "ev-a", "TRK-0", "TRK-1")
	e.consumeLabel(t, "ev-l", "TRK-1", "a-1")
	if a, b := e.inducted(t, early), e.inducted(t, late); !slices.Equal(a, []string{"TRK-0"}) || !slices.Equal(b, []string{"TRK-1"}) {
		t.Fatalf("early = %v, late = %v", a, b)
	}
}

func TestLateLabelLeavesOtherPackagesWhereTheyAre(t *testing.T) {
	for _, c := range []struct {
		name       string
		date       string // hold date, "" = no hold
		closeFirst bool
	}{
		{"not held", "", false},
		{"wave already on the hold date", "2026-10-24", false},
		{"induction already closed", "2026-10-26", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := holdEnv(t)
			id := e.holdWave(t, "2026-10-24", 2)
			if c.date != "" {
				e.holdRequest(t, "ev-h", "c-1", "a-1", c.date)
			}
			e.arriveAt(t, "ev-a", "TRK-1")
			if c.closeFirst {
				_, err := usecases.NewCloseInduction(e.deps).Execute(t.Context(), wave.ID(id))
				noErr(t, err)
			}
			before := len(e.eventNames())
			e.consumeLabel(t, "ev-l", "TRK-1", "a-1")
			if got := e.inducted(t, id); !slices.Equal(got, []string{"TRK-1"}) || len(e.eventNames()) != before {
				t.Fatalf("inducted = %v, events = %v", got, e.eventNames()[before:])
			}
		})
	}
}
