# ADR 0023: the consumers wait for their topics before joining their group

## Status

Accepted (2026-12-14). Narrows nothing and changes no contract: the topics, the groups, the CloudEvents envelope, the
dead-letter topics and the environment contract are as they were. No earlier ADR in this repository recorded the limit
below, so there is no status note on an older record. (`runbook.md`, `troubleshooting.md` and `ecosystem/integration.md`
said a consumed topic that its producer has not written yet only produces consumer retry logs, or that topics are "auto-created
by the first writer"; that is true only on a broker with auto-creation on, and they are corrected in the same change.)

## Context

Four Kafka group consumers run in two processes (ADR 0003, ADR 0012):

| Consumer | Process | Topics (one reader each) | Group (env) |
| --- | --- | --- | --- |
| linehaul consumer (`NewLinehaulConsumer`) | `cmd/api` | `retailnetwork.linehaul-transportation.events` | `LINEHAUL_CONSUMER_GROUP` |
| node-topology consumer (`NewTopologyConsumer`) | `cmd/api` | `retailnetwork.node-topology.events` | `NODE_TOPOLOGY_CONSUMER_GROUP` |
| shipping consumer (`NewShippingConsumer`) | `cmd/api` | `retailnetwork.shipping-and-tracking.events` | `SHIPPING_CONSUMER_GROUP` |
| analytics consumer (`NewAnalyticsConsumer`) | `cmd/lm-projector` | this context's own `.events` and `.analytics` (`GroupTopics`) | `ANALYTICS_CONSUMER_GROUP` |

Fleet convention: the producing writer creates its topic, this service never does. On a fresh cluster with
`auto.create.topics.enable=false` a consumer can therefore start before its topic exists (the producing context has not
published its first event; for the analytics consumer, this service's own relay has not).

Verified for this decision on kafka-go v0.4.51 and `confluentinc/confluent-local:7.6.1` with
`auto.create.topics.enable=false`:

- `kafkago.NewReader` starts the consumer-group join at **construction**, not at the first fetch. (The comment on
  `readerConfig` said construction "never blocks process startup", which is true and beside the point: the join is what
  matters, and it starts there.)
- kafka-go's group leader tolerates a missing topic and returns a generation with **empty assignments** for it.
- `WatchPartitionChanges` is off by default (and on these readers), so nothing triggers a rebalance when the topic later
  appears: the heartbeat keeps the generation alive and the consumer stays silent on that topic until the process
  restarts. Stations, service areas, package stops and wave facts never reach the local copy although the topic fills up.

The red-first test, `TestConsumersPickUpTopicsCreatedAfterStart` (`cmd/api/topic_wait_integration_test.go`, it needs
`consumerSpecs`, the production wiring of the three domain consumers, which lives in `package main`), covers all four
consumers at once and reproduces it on unmodified `develop`: they start before any topic exists, the topics are created
and one valid event published to each 3 s later, and none applies its event.

The failure on `develop` (event ids are random UUIDs; one line per consumer topic, 60 s shared budget):

```text
topic_wait_integration_test.go:139: linehaul consumer, retailnetwork.linehaul-transportation.events: <id> picked its topic up after it appeared: not processed within 60s
topic_wait_integration_test.go:139: node-topology consumer, retailnetwork.node-topology.events: <id> picked its topic up after it appeared: not processed within 60s
topic_wait_integration_test.go:139: shipping consumer, retailnetwork.shipping-and-tracking.events: <id> picked its topic up after it appeared: not processed within 60s
topic_wait_integration_test.go:139: analytics consumer, retailnetwork.last-mile-delivery.events: <id> picked its topic up after it appeared: not processed within 60s
topic_wait_integration_test.go:139: analytics consumer, retailnetwork.last-mile-delivery.analytics: <id> picked its topic up after it appeared: not processed within 60s
```

Two near-misses hide the defect on other setups:

- On a broker with `auto.create.topics.enable=true` (the shared `kafkatest` broker of the other integration tests) the
  consumer's own offset/metadata round trips create the topic, so the missing-topic window never exists.
- On a fresh cluster the FIRST group join fails for several seconds with `Group Coordinator Not Available` while the
  internal offsets topic bootstraps; a topic appearing inside that window beats the first successful join. The test
  therefore uses its own broker with auto-creation off and bootstraps the group coordinator with a throwaway group first.

### Which `NewReader` sites are sites

| Site | Joins a group? | Decision |
| --- | --- | --- |
| `internal/adapters/inbound/kafka/consumer.go` `newConsumer` (called by the three domain constructors and their `...ForTopic` variants) | yes (`GroupID`) | wait + lazy reader: one site, three consumers |
| `internal/adapters/inbound/kafka/analytics_consumer.go` `NewAnalyticsConsumer` | yes (`GroupID`, `GroupTopics`) | wait + lazy reader |
| `internal/testing/kafkatest/kafkatest.go` `ReadN` | no: `Partition: 0`, no `GroupID` | test helper, not a site |
| `features/analytics_e2e_integration_test.go` DLQ reader | no: `Partition: 0`, no `GroupID` | test reader, not a site |

`analyticsstore.NewReader` hits are Postgres report readers, unrelated to Kafka. A unit test
(`TestNoConstructorJoinsBeforeRun`) builds every production constructor and asserts none builds a reader before `Run`.

## Decision

1. `Consumer.Run` and `AnalyticsConsumer.Run` wait before their group joins: a `topicWait` polls the broker metadata
   (`kafkago.Client.Metadata` with the explicit topics) until every topic the consumer reads exists with a leader. The
   analytics consumer joins ONCE for both its topics, so it waits for both. The consumers run in separate goroutines
   (and the analytics one in another process), so one missing topic never holds back another consumer.
2. The reader is built **after** the wait (`lazyReader`), once, from the same `readerConfig` as before. Neither
   constructor calls `kafkago.NewReader` any more. A `Reader` injected on the struct (unit tests, which build the consumer
   through its constructor and then replace the reader) is used as-is, with no wait. `Close` before `Run`, or during the
   wait, releases no reader and returns nil.
3. Wait semantics: capped exponential backoff (250 ms doubling to 5 s), **no upper bound**, one INFO log per ~10 s naming
   the missing topics, and a cancelled context ends the wait. `Run` then returns the context error, the same answer the
   consume loop gives when it is cancelled (the composition roots' worker supervision already treats that as the stop). A
   probe error (broker down at boot) is retried exactly like a missing topic.
4. Topics stay **out of `/readyz`**: readiness is unchanged. The wait lives in the consumer startup path only.
5. The probe never creates a topic. Each poll uses a FRESH `kafkago.Transport` (a shared transport serves metadata from
   its cached cluster layout and keeps answering "does not exist" after the topic appeared); the transport's cache is
   populated only by its own all-topics discovery request, so the probe observes the cluster without creating anything.
6. No new environment variable, no chart change, no contract change.

## Consequences

- A fresh cluster converges on its own: each producer's first event creates its topic, the wait ends, the group joins and
  the local copy fills. No pod restart.
- The analytics consumer reads two topics through ONE reader, so it joins when BOTH exist; until this context's first
  `.analytics` event is relayed it applies nothing from `.events` either. Before this change it consumed the existing
  topic at once but could never pick up the late one without a restart. Splitting it into one reader per topic was not
  done: it would change the group layout and the committed offsets.
- A Kafka outage at boot no longer ends a consumer with `failed to dial`: the wait retries (logging at most every ~10 s)
  while `/readyz` reports the broker down. A broker going away AFTER a successful start is unchanged: the loop's own
  transient-fetch handling applies.
- The same gap exists on every other kafka-go group consumer in the fleet; each repository carries its own local copy of
  this wait (no shared module).

## Out of scope

- Any `/readyz` change.
- kafka-go's `WatchPartitionChanges` as the alternative: it triggers rebalances for every partition event, a broader
  behavioural change than waiting once at startup, and it was not verified against this defect.
- Topic creation by the service.
