package kafka_test

import (
	"context"
	"testing"

	kafkaconsumer "github.com/claudioed/last-mile-delivery/internal/adapters/inbound/kafka"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
)

// The data is customer-ordering's golden DeliveryChangeRequested, with a field
// this service does not know.
const deliveryChange = `{"changeId":"c-9001","orderId":"7a1e6c52-0d2b-4f0e-9d6a-5c6f1b8e2a10","groupNo":1,"promiseId":"p-1001",` +
	`"assignmentId":"a-5001","kind":"HOLD","notBeforeDate":"2026-10-26","trackingNumbers":["TRK-1"],"extra":1}`

func TestDeliveryChangeRequestedIsAnsweredOnce(t *testing.T) {
	s := newService()
	c := kafkaconsumer.NewOrderingConsumer([]string{"127.0.0.1:1"}, "g", usecases.NewHoldDelivery(s.deps), testLogger())
	msg := envelope("ev-1", kafkaconsumer.TypeDeliveryChangeRequested, deliveryChange)
	for range 2 {
		if err := c.HandleMessage(context.Background(), msg); err != nil {
			t.Fatal(err)
		}
	}
	events := s.store.Outbox().Events()
	if len(events) != 1 {
		t.Fatalf("events = %v", events)
	}
	got, ok := events[0].(hold.DeliveryHoldAccepted)
	if !ok || got.ChangeID != "c-9001" || got.AssignmentID != "a-5001" || got.GroupNo != 1 || got.NotBeforeDate != "2026-10-26" {
		t.Fatalf("event = %+v", events[0])
	}
	if err := c.HandleMessage(context.Background(), envelope("ev-2", kafkaconsumer.TypeDeliveryChangeRequested, `{"groupNo":"one"}`)); err == nil {
		t.Fatal("an undecodable payload must be a poison message")
	}
}
