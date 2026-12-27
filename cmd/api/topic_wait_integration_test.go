//go:build integration

package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	inboundkafka "github.com/claudioed/last-mile-delivery/internal/adapters/inbound/kafka"
	"github.com/claudioed/last-mile-delivery/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/postgres"
	"github.com/claudioed/last-mile-delivery/internal/analytics/report"
	"github.com/claudioed/last-mile-delivery/internal/testing/pgtest"
)

// A consumer group that joins while its topic does not exist yet must pick the
// topic up once it appears, without a restart (ADR 0023). All four consumers of
// the service start BEFORE their topics exist: the three domain consumers of
// cmd/api (built by consumerSpecs, the production wiring: linehaul, node-topology,
// shipping) and the analytics projector's consumer of cmd/lm-projector (one
// reader over both own topics). The topics and one valid event per topic appear
// afterwards; every event must be applied. See the helpers file for why the
// broker has auto-creation off and a bootstrapped coordinator.

// appliedIDs is the analytics projection: it records the applied event ids.
type appliedIDs struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (a *appliedIDs) Apply(_ context.Context, e report.Event) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ids == nil {
		a.ids = map[string]bool{}
	}
	a.ids[e.EventID] = true
	return true, nil
}

func (a *appliedIDs) has(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ids[id]
}

func domainEnvelope(id, typ, subject, data string) []byte {
	return []byte(fmt.Sprintf(`{"specversion":"1.0","id":%q,"source":"/retailnetwork/test","type":%q,"subject":%q,"datacontenttype":"application/json","time":"2026-10-24T05:00:00Z","data":%s}`, id, typ, subject, data))
}

func analyticsEnvelope(t *testing.T, id, name string, data map[string]any) []byte {
	t.Helper()
	b, err := cloudevents.New(cloudevents.Spec{ID: id, Entity: "packageattempthistory", EventName: name, Subject: "TRK-LATE",
		Time: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC), Stream: cloudevents.StreamEvents, Version: 1, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// runUntilCleanup runs run in a goroutine; at cleanup it stops it, then closes it.
func runUntilCleanup(ctx context.Context, t *testing.T, run func(context.Context) error, closeFn func() error) {
	t.Helper()
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = run(runCtx) }()
	t.Cleanup(func() { stop(); <-done; _ = closeFn() })
}

func TestConsumersPickUpTopicsCreatedAfterStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	brokers := startBrokerNoAutoCreate(ctx, t)
	bootstrapGroupCoordinator(ctx, t, brokers)
	pool, err := postgres.NewPool(ctx, pgtest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	logger := slog.New(slog.DiscardHandler)

	// The four domain consumers exactly as cmd/api wires them.
	specs := consumerSpecs(postgresAdapters(pool))
	topics := []string{inboundkafka.LinehaulTopic, inboundkafka.TopologyTopic, inboundkafka.ShippingTopic, inboundkafka.OrderingTopic}
	events := []struct {
		id, topic string
		msg       []byte
	}{
		{uuid.NewString(), topics[0], nil}, {uuid.NewString(), topics[1], nil}, {uuid.NewString(), topics[2], nil}, {uuid.NewString(), topics[3], nil},
	}
	events[0].msg = domainEnvelope(events[0].id, inboundkafka.TypeLoadArrived, "load-late",
		`{"loadId":"load-late","departureId":"dep-late","destinationNodeId":"node-ds-late","nodeType":"DELIVERY_STATION","trackingNumbers":["TRK-LATE"],"arrivedAt":"2026-10-24T06:00:00Z"}`)
	events[1].msg = domainEnvelope(events[1].id, inboundkafka.TypeNodeRegistered, "node-ds-late",
		`{"nodeId":"node-ds-late","nodeType":"DELIVERY_STATION","regionId":"region-se","timezone":"America/Sao_Paulo"}`)
	events[2].msg = domainEnvelope(events[2].id, inboundkafka.TypeLabelIssued, "TRK-LATE",
		`{"trackingNumber":"TRK-LATE","assignmentId":"as-late","stopKey":"sk-late","destinationPostalPrefix":"787"}`)
	events[3].msg = domainEnvelope(events[3].id, inboundkafka.TypeDeliveryChangeRequested, "o-late",
		`{"changeId":"c-late","orderId":"o-late","groupNo":1,"assignmentId":"as-held","notBeforeDate":"2999-01-01","trackingNumbers":[]}`)
	for _, s := range specs {
		c := s.build(brokers, "itest-late-"+s.name+"-"+uuid.NewString(), logger)
		runUntilCleanup(ctx, t, c.Run, c.Close)
	}

	// The analytics projector's consumer over both own topics.
	proj := &appliedIDs{}
	ac := inboundkafka.NewAnalyticsConsumer(brokers, inboundkafka.OwnTopics(), inboundkafka.AnalyticsDLQTopic, "itest-late-analytics-"+uuid.NewString(), proj, logger)
	runUntilCleanup(ctx, t, ac.Run, ac.Close)

	// No createTopic here on purpose: none of the topics may exist when its
	// consumer starts. The group joins succeed (the coordinator is up) and
	// assign nothing.
	time.Sleep(3 * time.Second)

	for _, e := range events {
		createTopic(t, brokers, e.topic)
		publishOne(ctx, t, brokers, e.topic, e.msg)
	}
	analyticsIDs := map[string]string{}
	for _, topic := range inboundkafka.OwnTopics() {
		id := "ev-late-analytics-" + uuid.NewString()
		analyticsIDs[topic] = id
		createTopic(t, brokers, topic)
		publishOne(ctx, t, brokers, topic, analyticsEnvelope(t, id, "PackageReturnInitiated", map[string]any{"trackingNumber": "TRK-LATE"}))
	}

	deadline := time.Now().Add(60 * time.Second)
	waitUntil := func(what string, cond func() bool) {
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		if !cond() {
			t.Errorf("%s picked its topic up after it appeared: not processed within 60s", what)
		}
	}
	for i, e := range events {
		waitUntil(specs[i].name+" consumer, "+e.topic+": "+e.id, func() bool {
			var n int
			if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM processed_events WHERE event_id = $1`, e.id).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n == 1
		})
	}
	for topic, id := range analyticsIDs {
		waitUntil("analytics consumer, "+topic+": "+id, func() bool { return proj.has(id) })
	}
}
