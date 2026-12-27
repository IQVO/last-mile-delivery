package usecases

import (
	"context"

	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// DeliveryChangeRequestedCommand is the input of HoldDelivery: the fields of
// customer-ordering's DeliveryChangeRequested that this service relies on.
type DeliveryChangeRequestedCommand struct {
	EventID   string
	EventType string
	hold.Request
}

// HoldDelivery answers a requested delivery change (ADR 0026).
type HoldDelivery struct{ writer }

// NewHoldDelivery builds the use case.
func NewHoldDelivery(d Deps) *HoldDelivery { return &HoldDelivery{writer{d}} }

// Execute claims the event and publishes DeliveryHoldAccepted or
// DeliveryHoldRefused. A request that can not be answered, and a change already
// accepted, publish nothing.
func (uc *HoldDelivery) Execute(ctx context.Context, cmd DeliveryChangeRequestedCommand) error {
	_, err := transact(ctx, uc.UoW, func(ctx context.Context) (struct{}, error) {
		ok, err := uc.claimed(ctx, cmd.EventID, cmd.EventType)
		if err != nil || !ok {
			return struct{}{}, err
		}
		req, ok := hold.Normalize(cmd.Request)
		if !ok {
			return struct{}{}, nil
		}
		return struct{}{}, uc.answer(ctx, req)
	})
	return err
}

func (uc *HoldDelivery) answer(ctx context.Context, req hold.Request) error {
	if err := uc.Holds.LockRequest(ctx); err != nil {
		return err
	}
	stored, err := uc.Holds.Get(ctx, req.AssignmentID)
	hit, err := found(err)
	// The same change under a new event id keeps its first answer, even when
	// the package has arrived (and is held) since.
	if err != nil || hit && stored.ChangeID == req.ChangeID {
		return err
	}
	arrived, err := uc.Histories.AnyArrived(ctx, req.AssignmentID, req.TrackingNumbers)
	if err != nil {
		return err
	}
	zone, err := uc.requestZone(ctx, req.TrackingNumbers)
	if err != nil {
		return err
	}
	accepted, answer := hold.Decide(req, arrived, hold.LocalDate(uc.now(), zone), uc.now())
	if accepted != nil {
		if err := uc.Holds.Save(ctx, *accepted); err != nil {
			return err
		}
	}
	return uc.publish(ctx, []shared.Event{answer})
}

// requestZone is the time zone of the station that serves the first labelled
// package of the request, "" when it can not be told before arrival.
func (w writer) requestZone(ctx context.Context, trackingNumbers []string) (string, error) {
	for _, tn := range trackingNumbers {
		ps, err := w.PackageStops.Get(ctx, tn)
		ok, err := found(err)
		if err != nil {
			return "", err
		}
		if !ok || ps.DestinationPostalPrefix == "" {
			continue
		}
		area, err := w.ServiceAreas.Get(ctx, ps.DestinationPostalPrefix)
		ok, err = found(err)
		if err != nil {
			return "", err
		}
		if ok {
			return w.stationZone(ctx, area.StationNodeID)
		}
	}
	return "", nil
}
