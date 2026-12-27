//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/history"
	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
)

// A hold request that runs while an arrival is in flight waits for it and then
// sees the package (ADR 0026).
func TestHoldRequestWaitsForAnInFlightArrival(t *testing.T) {
	d := lockGraphDeps(t)
	ctx := context.Background()
	arrived, release := make(chan struct{}), make(chan struct{})
	arrival := make(chan error, 1)
	go func() {
		arrival <- d.UoW.Do(ctx, func(ctx context.Context) error {
			if err := d.Holds.LockArrival(ctx); err != nil {
				return err
			}
			now := time.Now().UTC()
			h, _, err := history.Arrive("TRK-1", "node-ds-01", "", false, now, now)
			if err != nil {
				return err
			}
			if err := d.Histories.Save(ctx, h); err != nil {
				return err
			}
			close(arrived)
			<-release
			return nil
		})
	}()
	<-arrived
	// A second arrival shares the lock.
	must(t, d.UoW.Do(ctx, d.Holds.LockArrival))
	request := make(chan error, 1)
	go func() {
		request <- usecases.NewHoldDelivery(d).Execute(ctx, usecases.DeliveryChangeRequestedCommand{
			EventID: "ev-1", EventType: "DeliveryChangeRequested",
			Request: hold.Request{ChangeID: "c-1", OrderID: "o-1", GroupNo: 1, AssignmentID: "a-1", NotBeforeDate: "2999-01-01", TrackingNumbers: []string{"TRK-1"}},
		})
	}()
	select {
	case err := <-request:
		t.Fatalf("the request did not wait for the arrival: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	must(t, <-arrival)
	must(t, <-request)
	if _, err := d.Holds.Get(ctx, "a-1"); err == nil {
		t.Fatal("a hold was stored for a package that had arrived")
	}
}
