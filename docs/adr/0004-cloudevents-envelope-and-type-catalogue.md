# ADR 0004: CloudEvents envelope and type catalogue

## Status

Accepted (2026-10-23).

## Context

Every Kafka message in the retail network is a CloudEvents 1.0 event in structured
mode (retail-network-docs `model/model.yaml` `conventions.cloudevents`; the repo
rule `.claude/rules/fleet/cloudevents.md`). This ADR is the catalogue of every
type last-mile-delivery publishes. `TestEventCatalogueMatchesContract` checks it
against `apis/asyncapi.yaml`. The consumed types are listed in ADR 0003.

## Decision

### Envelope

- `specversion` `1.0`; `id` a UUID persisted with the outbox row (stable across
  relay retries; consumers dedupe on it); `source`
  `/retailnetwork/last-mile-delivery`; `subject` the aggregate root id (`waveId`,
  `routeId` or, for the per-package history, the `trackingNumber`); `time` the
  instant of the change, in UTC; `datacontenttype` `application/json`;
  `dataschema` `urn:retailnetwork:last-mile-delivery:<stream>:<EventName>:v1`
  with stream `events` or `analytics`.
- Kafka value = the JSON event format; header
  `content-type: application/cloudevents+json; charset=UTF-8`; Kafka key = the
  subject, so all events of one aggregate stay ordered on one partition.
- `data` is camelCase; optional fields are omitted when unset; timestamps are
  RFC 3339 UTC; the service date is `YYYY-MM-DD`.
- Built and decoded only through `internal/adapters/kafka/cloudevents`.
- `<entity>` is the raising aggregate, lowercase, no separators: `wave`,
  `route`, `packageattempthistory`, `deliverypointprofile`. Tier is `logistics`.

### Published types

Fourteen types go ONLY to the integration topic `retailnetwork.last-mile-delivery.events`
(`stream: events`); `RoutePlanned` is analytics-only and goes ONLY to
`retailnetwork.last-mile-delivery.analytics` (`stream: analytics`).
`DeliveryWaveCancelled` is an integration event (Gap Register G5, contracts-delta
E5), no longer analytics-only. `PackageInductionDeferred` and
`PackageReturnInitiated` are the Gap Register G16 additions (contracts-delta E15).
`WaveCostDeclared` is the roadmap F7 provider-B addition (ADR 0011).
`WaveEmissionDeclared` is the roadmap C9 provider addition (ADR 0016).
`StopEtaWindowAssigned` is the roadmap E3 addition (ADR 0013).
`DeliveryPointFlagged` is the roadmap C5 addition (ADR 0014); its entity is
`deliverypointprofile` and its subject and key are the opaque `stopKey`.
`PackagePickupOut` is the roadmap C8-LM addition (ADR 0017); its entity is
`route` and it shares topic, subject and key with `PackageOutForDelivery`.

```text
type: com.retailnetwork.logistics.last-mile-delivery.wave.DeliveryWaveScheduled stream: events
type: com.retailnetwork.logistics.last-mile-delivery.wave.DeliveryWaveCapacityChanged stream: events
type: com.retailnetwork.logistics.last-mile-delivery.wave.DeliveryWaveCancelled stream: events
type: com.retailnetwork.logistics.last-mile-delivery.wave.WaveCostDeclared stream: events
type: com.retailnetwork.logistics.last-mile-delivery.wave.WaveEmissionDeclared stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.RoutePlanned stream: analytics
type: com.retailnetwork.logistics.last-mile-delivery.route.PackageOutForDelivery stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.PackagePickupOut stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.DeliveryAttempted stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.StopEtaWindowAssigned stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.PackageNotAttempted stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.RouteReleased stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.RouteOffered stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.RouteOfferAccepted stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.RouteOfferDeclined stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.RouteOfferExpired stream: events
type: com.retailnetwork.logistics.last-mile-delivery.route.RouteUncovered stream: events
type: com.retailnetwork.logistics.last-mile-delivery.deliveryhold.DeliveryHoldAccepted stream: events
type: com.retailnetwork.logistics.last-mile-delivery.deliveryhold.DeliveryHoldRefused stream: events
type: com.retailnetwork.logistics.last-mile-delivery.packageattempthistory.PackageInductionDeferred stream: events
type: com.retailnetwork.logistics.last-mile-delivery.packageattempthistory.PackageReturnInitiated stream: events
type: com.retailnetwork.logistics.last-mile-delivery.deliverypointprofile.DeliveryPointFlagged stream: events
```

| Event | Subject / key | Raised when | `data` |
|---|---|---|---|
| `DeliveryWaveScheduled` | `waveId` | ScheduleWave is saved (state OPEN) | `{waveId, stationNodeId, serviceDate, inductCutoffAt, windowStart, windowEnd, stopCapacity}` |
| `DeliveryWaveCapacityChanged` | `waveId` | an induction adds a new stop to a wave | `{waveId, stopCapacity, assignedStops, remainingStops}` |
| `DeliveryWaveCancelled` | `waveId` | CancelWave is saved | `{waveId, reason}` |
| `WaveCostDeclared` | `waveId` | DeclareCost is saved (planner's stop-cost declaration, ADR 0011) | `{waveId, costPerStopCents, declaredAt}` |
| `WaveEmissionDeclared` | `waveId` | DeclareEmission is saved (planner's stop-emission declaration, ADR 0016) | `{waveId, gCo2ePerStop, declaredAt}` |
| `RoutePlanned` | `routeId` | PlanRoute is saved | `{routeId, waveId, dspId, stopCount}` |
| `PackageOutForDelivery` | `routeId` | StartRoute is saved, one per tracking number | `{routeId, trackingNumber, stationNodeId, at}` |
| `PackagePickupOut` | `routeId` | StartRoute is saved, one per PICKUP tracking number (ADR 0017, activation-gated) | `{routeId, trackingNumber, stopKey, stationNodeId, at}` |
| `DeliveryAttempted` | `routeId` | RecordAttempt is saved, one per package | `{routeId, trackingNumber, outcome, outcomeDetail?, failureReason?, at}` |
| `StopEtaWindowAssigned` | `routeId` | StartRoute is saved, one per stop, after every `PackageOutForDelivery` (ADR 0013) | `{routeId, stopNo, stopKey, trackingNumbers, etaStart, etaEnd}` |
| `PackageNotAttempted` | `routeId` | CloseRoute is saved, one per package without an attempt (ADR 0021) | `{routeId, waveId, trackingNumber, stationNodeId, closedAt, reason}` |
| `RouteReleased` | `routeId` | a PLANNED route of a deactivated partner is released (ADR 0022) | `{routeId, waveId, dspId, stationNodeId, trackingNumbers, reason, releasedAt}` |
| `RouteOffered` | `routeId` | an offer is opened: OfferRoute, or a decline or expiry that moves on (ADR 0025) | `{routeId, waveId, offerId, dspId, stationNodeId, rank, stopCount, expiresAt}` |
| `RouteOfferAccepted` | `routeId` | AcceptOffer is saved, with `RoutePlanned` (ADR 0025) | `{routeId, offerId, dspId, at}` |
| `RouteOfferDeclined` | `routeId` | DeclineOffer is saved (ADR 0025) | `{routeId, offerId, dspId, at}` |
| `RouteOfferExpired` | `routeId` | the offer sweep lapses the open offer (ADR 0025) | `{routeId, offerId, dspId, at}` |
| `RouteUncovered` | `routeId` | no candidate is left or the delivery window ended (ADR 0025) | `{routeId, waveId, stationNodeId, trackingNumbers, reason, uncoveredAt}` |
| `DeliveryHoldAccepted` | `assignmentId` | a requested hold is accepted (ADR 0026) | `{changeId, orderId, groupNo, assignmentId, notBeforeDate}` |
| `DeliveryHoldRefused` | `assignmentId` | a requested hold is refused (ADR 0026) | `{changeId, orderId, groupNo, assignmentId, notBeforeDate, reason}` |
| `PackageInductionDeferred` | `trackingNumber` | no wave accepts a package that is at the station | `{trackingNumber, assignmentId?}` |
| `PackageReturnInitiated` | `trackingNumber` | the third failed attempt of a package | `{trackingNumber}` |
| `DeliveryPointFlagged` | `stopKey` | RecordAttempt leaves a delivery point with two open counted failures and packages not told yet (ADR 0014) | `{stopKey, reason, failures, trackingNumbers, flaggedAt}` |

Payload rules:

- The `data` field lists are exactly the model's `publishes[].data` lists plus the
  two Gap Register G16 events. Wire types are recorded in `apis/asyncapi.yaml`
  (ADR 0002, assumption A24).
- `outcomeDetail` is optional and present only when the driver client reported one (ADR 0014); `failureReason` is present only when `outcome` is `FAILED`; `assignmentId` is
  omitted only when no `LabelIssued` was received for the package.
- `CloseInduction`, `DispatchWave`, `CompleteWave`, `StartRoute` (other than its
  per-package events), `CompleteRoute`, `ContractPartner` and `DeactivatePartner`
  raise no wave, route or partner event.
- A breaking payload change is a new `.v2` type and dataschema, never a mutation
  of v1.

## Consequences

- Consumers need nothing but this catalogue and `apis/asyncapi.yaml`; there is
  no shared Go code.
- Adding a published type requires a line here in the same commit as its
  asyncapi message, or the architecture fitness test fails.

## Addendum 2026-11-13: current state

The count in "Published types" was stale; it is current again (ADR 0022). The catalogue above lists fifteen types: fourteen go to `retailnetwork.last-mile-delivery.events` (`stream: events`) and `RoutePlanned` goes to `retailnetwork.last-mile-delivery.analytics` (`stream: analytics`). `apis/asyncapi.yaml` declares the same fifteen messages, and `TestEventCatalogueMatchesContract` checks that every declared type is listed in this ADR.

## Addendum 2026-12-26: route offers (ADR 0025)

Three offer types were added: the catalogue lists eighteen types, seventeen on the events topic and `RoutePlanned` on the analytics topic.
