# ADR 0021: CloseRoute ends a route whose driver will not attempt every package

## Status

Accepted (2026-12-12). Supersedes the last sentence of [ADR 0002](./0002-aggregates-and-invariants.md)
A16 ("A route whose driver never records every package stays OUT_FOR_DELIVERY"); the
rest of A16 (CompleteRouteOnLastAttempt, no REST operation for CompleteRoute) stands.
ADR 0002's body is not edited.

## Context

A route completes only when every package has an attempt. A driver who ends the day
with packages still in the van (van breakdown, end of shift, a stop unreachable) left
the route OUT_FOR_DELIVERY forever: the wave never completed, the packages were never
re-inducted, and the only way out was to record a FAILED attempt per package, which
counts toward the three-failure return and strikes the delivery point for a visit that
never happened.

## Decision

- **CloseRoute** (`POST /routes/{routeId}/closures`, body `{closedAt, reason}`, reason
  free text of 1 to 200 characters, Idempotency-Key required) moves an OUT_FOR_DELIVERY
  route to the terminal state **CLOSED**. A route whose every package already has an
  attempt completes instead, so CloseRoute refuses it (409 `illegal-transition`).
- Every package without an attempt gets the **internal** outcome NOT_ATTEMPTED at
  `closedAt`. It is not a reportable outcome: RecordAttempt refuses it,
  `DeliveryAttempted.outcome` is not widened, and the REST route view leaves those
  attempts out (the CLOSED state and the stops without an outcome tell it).
- Each such package raises **PackageNotAttempted** `{routeId, waveId, trackingNumber,
  stationNodeId, closedAt, reason}`, key routeId, type
  `com.retailnetwork.logistics.last-mile-delivery.route.PackageNotAttempted`. It has no
  consumer yet (`x-no-consumer-reason` on the AsyncAPI message).
- In the same transaction each package is **re-inducted** the way a cancelled wave's
  package is (Unplace from the closed wave, then place onto the next eligible wave of
  the station, or PackageInductionDeferred). No failed attempt is counted on its
  PackageAttemptHistory and its delivery point gets no strike.
- The wave completes when its last route is COMPLETED **or CLOSED**: CountUncompleted
  treats CLOSED as done.
- **Analytics:** CLOSED is not COMPLETED. The projector acknowledges PackageNotAttempted
  without projecting it, so a closed route keeps packages without an attempt and the
  completion rule of ADR 0012 never counts it.
- Replay classes (ADR 0019): the refusals are the shared problems only:
  `validation-failed` FINAL; `illegal-transition`, `not-found`, `concurrent-update`
  RETRYABLE.
- CloseRoute is REST only; it is not exposed over MCP or A2A (ADR 0020 unchanged).

## Consequences

- A route can no longer be stuck OUT_FOR_DELIVERY by an incomplete day; the wave and the
  packages move on.
- The skipped packages appear on a later route of a later wave; their history shows no
  failure for the closed route.
- A future consumer (for example a returned-to-station scan) declares
  PackageNotAttempted and the producer then removes the `x-no-consumer-reason`.
