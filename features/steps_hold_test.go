package features_test

import (
	"time"

	"github.com/cucumber/godog"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
)

func registerHoldSteps(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a delivery change "([^"]*)" holds assignment "([^"]*)" with package "([^"]*)" until "([^"]*)"$`, func(change, assignment, tn, date string) error {
		return usecases.NewHoldDelivery(w.deps).Execute(w.ctx(), usecases.DeliveryChangeRequestedCommand{
			EventID: "change-" + change, EventType: "DeliveryChangeRequested",
			Request: hold.Request{ChangeID: change, OrderID: "o-1", GroupNo: 1, AssignmentID: assignment, NotBeforeDate: date, TrackingNumbers: []string{tn}},
		})
	})
	sc.Step(`^the planner schedules a wave "([^"]*)" dated "([^"]*)" with its cutoff in (\d+) hours$`, func(_, date string, hours int) error {
		cutoff := t0.Add(time.Duration(hours) * time.Hour)
		_, err := usecases.NewScheduleWave(w.deps).Execute(w.ctx(), usecases.ScheduleWaveCommand{
			StationNodeID: "node-ds-01", ServiceDate: date, InductCutoffAt: cutoff,
			WindowStart: cutoff.Add(time.Hour), WindowEnd: cutoff.Add(3 * time.Hour), StopCapacity: 5,
		})
		return err
	})
}
