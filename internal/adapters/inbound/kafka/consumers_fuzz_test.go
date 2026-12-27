package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/last-mile-delivery/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/memory"
	"github.com/claudioed/last-mile-delivery/internal/analytics/report"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/application/views"
)

// The consumers below run REAL use cases over the in-memory store (never-failing
// fakes). With them every outcome of HandleMessage is deterministic: a message
// that is not a CloudEvent, an event whose payload can never be applied, an
// unknown type or a success. The contract of the consumer is that the poison
// ones are classified (errPoison, dead-lettered by the loop without a retry and
// without a stored side effect) and everything else is nil: any other error
// makes Run retry the same message until the attempts run out, a panic kills
// the process.

var fzNow = time.Date(2026, 10, 24, 6, 0, 0, 0, time.UTC)

// fzTypes are the CloudEvents types the domain consumers dispatch on plus one
// they must ignore; the fuzzer picks one by index so a mutated payload reaches
// every decode path, not only the "unknown type" early return.
var fzTypes = []string{TypeLoadArrived, TypeNodeRegistered, TypeServiceAreaAssigned, TypeLabelIssued, TypeDeliveryChangeRequested, "com.retailnetwork.logistics.somebody.else.Unrelated"}

type fzService struct {
	store *memory.Store
	deps  usecases.Deps
}

// fzNewService is a fresh in-memory service with one delivery station, so a
// valid LoadArrived reaches the induction path.
func fzNewService(tb testing.TB) *fzService {
	tb.Helper()
	store := memory.NewStore()
	deps := usecases.Deps{
		Waves: store.Waves(), Routes: store.Routes(), Partners: store.Partners(), Histories: store.Histories(), Stations: store.Stations(),
		ServiceAreas: store.ServiceAreas(), PackageStops: store.PackageStops(), DeliveryPoints: store.DeliveryPoints(), Inbound: store.Inbound(), Holds: store.Holds(), Inbox: store.Inbox(),
		Outbox: store.Outbox(), UoW: store.UnitOfWork(), Clock: memory.NewClock(fzNow), IDs: &memory.SequentialIDs{},
	}
	if err := deps.Stations.Save(context.Background(), views.Station{NodeID: "node-ds-01", NodeType: views.DeliveryStation, RegionID: "region-se"}); err != nil {
		tb.Fatal(err)
	}
	return &fzService{store: store, deps: deps}
}

func (s *fzService) consumers() []*Consumer {
	brokers := []string{"127.0.0.1:1"} // never dialled: HandleMessage opens no connection
	return []*Consumer{
		NewLinehaulConsumer(brokers, "g", usecases.NewInductOnArrival(s.deps), quietLogger()),
		NewTopologyConsumer(brokers, "g", usecases.NewApplyNodeRegistered(s.deps), usecases.NewApplyServiceAreaAssigned(s.deps), quietLogger()),
		NewShippingConsumer(brokers, "g", usecases.NewApplyLabelIssued(s.deps), quietLogger()),
		NewOrderingConsumer(brokers, "g", usecases.NewHoldDelivery(s.deps), quietLogger()),
	}
}

// fzCloudEvent wraps data (any bytes) in a well-formed CloudEvents 1.0
// envelope. Valid JSON is embedded as the data object, anything else as a string.
func fzCloudEvent(id, typ, subject string, data []byte) []byte {
	env := map[string]any{
		"specversion": "1.0", "id": id, "source": "/fuzz", "type": typ,
		"time": "2026-10-24T06:00:00Z", "datacontenttype": "application/json",
	}
	if subject != "" {
		env["subject"] = subject
	}
	if json.Valid(data) {
		env["data"] = json.RawMessage(data)
	} else {
		env["data"] = string(data)
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	return b
}

// fzCheckOutcome is the shared oracle: nil, or a classified poison message; a
// poison message stores nothing; a second delivery of the same bytes stores
// nothing either (the inbox claim makes a redelivery a no-op).
func fzCheckOutcome(t *testing.T, name string, c *Consumer, store *memory.Store, raw []byte) {
	t.Helper()
	before := store.Counts()
	err := c.HandleMessage(context.Background(), raw)
	if err != nil && !errors.Is(err, errPoison) {
		t.Fatalf("%s consumer returned %v, want nil or a classified poison message (raw %q)", name, err, raw)
	}
	after := store.Counts()
	if err != nil && after != before {
		t.Fatalf("%s consumer dead-lettered %q (%v) but changed the store: %+v -> %+v", name, raw, err, before, after)
	}
	if err2 := c.HandleMessage(context.Background(), raw); err == nil && err2 != nil {
		t.Fatalf("%s consumer applied %q once and then returned %v on the redelivery", name, raw, err2)
	}
	if store.Counts() != after {
		t.Fatalf("%s consumer: a redelivery of %q changed the store: %+v -> %+v", name, raw, after, store.Counts())
	}
}

// FuzzConsumersHandleEventData: a well-formed CloudEvent envelope around ANY
// data payload, id and subject never panics a consumer; the outcome is nil or a
// classified poison message, a poison message changes nothing, and a redelivery
// changes nothing.
func FuzzConsumersHandleEventData(f *testing.F) {
	f.Add(uint8(0), "ev-1", "load-1", []byte(`{"loadId":"load-1","departureId":"dep-1","destinationNodeId":"node-ds-01","nodeType":"DELIVERY_STATION","trackingNumbers":["TRK-1","TRK-2"],"arrivedAt":"2026-10-24T05:00:00Z"}`))
	f.Add(uint8(0), "ev-2", "", []byte(`{"destinationNodeId":"node-ds-01","trackingNumbers":["TRK-1"]}`))
	f.Add(uint8(0), "ev-3", "", []byte(`{"destinationNodeId":"node-ds-01","trackingNumbers":"TRK-1"}`))
	f.Add(uint8(1), "ev-4", "node-ds-02", []byte(`{"nodeId":"node-ds-02","nodeType":"DELIVERY_STATION","regionId":"region-se","timezone":"America/Sao_Paulo"}`))
	f.Add(uint8(1), "ev-5", "", []byte(`{"nodeId":"a b","nodeType":"DELIVERY_STATION"}`))
	f.Add(uint8(2), "ev-6", "013", []byte(`{"postalPrefix":"013","deliveryStationNodeId":"node-ds-01","regionId":"r","assignmentVersion":2,"deliveryMode":"CARRIER_HANDOFF"}`))
	f.Add(uint8(2), "ev-7", "", []byte(`{"postalPrefix":"013","deliveryStationNodeId":"node-ds-01","assignmentVersion":"2"}`))
	f.Add(uint8(3), "ev-8", "TRK-1", []byte(`{"trackingNumber":"TRK-1","assignmentId":"asg-1","stopKey":"stop-1","destinationPostalPrefix":"013"}`))
	f.Add(uint8(3), "ev-9", "", []byte(`{"trackingNumber":"TRK-1","stopKey":""}`))
	f.Add(uint8(3), "", "", []byte(`null`))
	f.Add(uint8(4), "ev-10", "", []byte(`[]`))
	f.Fuzz(func(t *testing.T, typeIdx uint8, id, subject string, data []byte) {
		typ := fzTypes[int(typeIdx)%len(fzTypes)]
		raw := fzCloudEvent(id, typ, subject, data)
		if raw == nil {
			t.Skip()
		}
		s := fzNewService(t)
		for _, c := range s.consumers() {
			fzCheckOutcome(t, c.Name, c, s.store, raw)
		}
	})
}

// FuzzConsumersHandleRawMessage: any bytes on a topic never panic a consumer;
// what is not a CloudEvent is a classified poison message that stores nothing.
func FuzzConsumersHandleRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Add([]byte(`{"specversion":"1.0","id":"1","source":"/s","type":"` + TypeLabelIssued + `"}`))
	f.Add([]byte(`{"specversion":"0.3","id":"1","source":"/s","type":"` + TypeLoadArrived + `","data":{}}`))
	f.Add([]byte(`{"event_id":"1","event_type":"x","occurred_at":"2026-09-01T00:00:00Z","source":"legacy","data":{}}`))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, raw []byte) {
		s := fzNewService(t)
		for _, c := range s.consumers() {
			fzCheckOutcome(t, c.Name, c, s.store, raw)
		}
	})
}

// fzAnalyticsTypes are the types the projector projects, acknowledges, plus one
// it has never heard of.
func fzAnalyticsTypes() []string {
	var types []string
	for typ := range projectedKinds() {
		types = append(types, typ)
	}
	for typ := range acknowledgedTypes() {
		types = append(types, typ)
	}
	types = append(types, cloudevents.Type(entityWave, "SomethingElse"))
	// map order is random: sort so the index picks the same type in every run
	for i := 1; i < len(types); i++ {
		for j := i; j > 0 && types[j] < types[j-1]; j-- {
			types[j], types[j-1] = types[j-1], types[j]
		}
	}
	return types
}

// fzAnalyticsOutcome runs one message through the projector's consumer over a
// projection and a DLQ that never fail, and checks the contract: nil always;
// the message is projected, dead-lettered or skipped, never two of them and a
// message of a projected type is never silently dropped; only a projected kind
// is ever applied, and what is applied passes report's own validation.
func fzAnalyticsOutcome(t *testing.T, raw []byte) {
	t.Helper()
	p, dlq := &fakeProjection{}, &analyticsDLQ{}
	c := analyticsConsumer(p, dlq, nil)
	if err := c.HandleMessage(context.Background(), kafkago.Message{Topic: OwnEventsTopic, Value: raw}); err != nil {
		t.Fatalf("analytics consumer returned %v for a never-failing projection and DLQ (raw %q)", err, raw)
	}
	if len(p.events) > 1 || len(p.events) == 1 && len(dlq.msgs) != 0 || len(dlq.msgs) > 1 {
		t.Fatalf("analytics consumer applied %d events and dead-lettered %d messages for one message (raw %q)", len(p.events), len(dlq.msgs), raw)
	}
	if typ := fzTypeOf(raw); typ != "" {
		if _, projected := projectedKinds()[typ]; projected && len(p.events)+len(dlq.msgs) != 1 {
			t.Fatalf("a projected %s was applied %d times and dead-lettered %d times, want exactly one of them (raw %q)", typ, len(p.events), len(dlq.msgs), raw)
		}
	}
	for _, e := range p.events {
		if err := e.Validate(); err != nil {
			t.Fatalf("analytics consumer applied an invalid event %+v: %v", e, err)
		}
		if !fzProjectedKind(e.Kind) {
			t.Fatalf("analytics consumer applied %s, which is not a projected kind", e.Kind)
		}
	}
	for _, m := range dlq.msgs {
		if string(m.Value) != string(raw) {
			t.Fatalf("the dead letter carries %q, want the original bytes %q", m.Value, raw)
		}
	}
}

// fzTypeOf is the CloudEvents type of raw, "" when raw is not a CloudEvent.
func fzTypeOf(raw []byte) string {
	e, err := cloudevents.Decode(raw)
	if err != nil {
		return ""
	}
	return e.Type()
}

// fzProjectedKind reports whether k is one of the kinds the projector projects.
func fzProjectedKind(k report.Kind) bool {
	for _, projected := range projectedKinds() {
		if projected == k {
			return true
		}
	}
	return false
}

// FuzzAnalyticsConsumerEventData: a well-formed CloudEvent of any of this
// context's types around ANY data and subject never panics the projector and is
// answered with nil: projected, dead-lettered with its original bytes, or
// skipped.
func FuzzAnalyticsConsumerEventData(f *testing.F) {
	f.Add(uint8(0), "ev-1", "wave-1", []byte(`{"waveId":"wave-1","stationNodeId":"node-ds-01","serviceDate":"2026-10-24","stopCapacity":5}`))
	f.Add(uint8(1), "ev-2", "wave-1", []byte(`{"waveId":"wave-2"}`))
	f.Add(uint8(2), "ev-3", "route-1", []byte(`{"routeId":"route-1","dspId":"dsp-1","stopCount":2}`))
	f.Add(uint8(3), "ev-4", "route-1", []byte(`{"routeId":"route-1","trackingNumber":"TRK-1","outcome":"FAILED","at":"2026-10-24T09:00:00Z"}`))
	f.Add(uint8(4), "ev-5", "TRK-1", []byte(`{"trackingNumber":"TRK-1"}`))
	f.Add(uint8(5), "ev-6", "", []byte(`{"stopCapacity":"x"}`))
	f.Add(uint8(6), "", "", []byte(`null`))
	f.Fuzz(func(t *testing.T, typeIdx uint8, id, subject string, data []byte) {
		types := fzAnalyticsTypes()
		raw := fzCloudEvent(id, types[int(typeIdx)%len(types)], subject, data)
		if raw == nil {
			t.Skip()
		}
		fzAnalyticsOutcome(t, raw)
	})
}

// FuzzAnalyticsConsumerRawMessage: any bytes never panic the projector and are
// answered with nil.
func FuzzAnalyticsConsumerRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`garbage`))
	f.Add([]byte{0xff, 0x00})
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, raw []byte) {
		fzAnalyticsOutcome(t, raw)
	})
}
