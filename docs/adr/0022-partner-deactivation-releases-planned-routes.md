# ADR 0022: Deactivating a partner releases its routes not yet on the road

## Status

Accepted (2026-12-13). Supersedes the reading of Gap Register G34 in
[ADR 0002](./0002-aggregates-and-invariants.md) that only a new route needs an ACTIVE
partner and a planned route is never re-checked. ADR 0002's body is not edited.

## Context

`DeactivatePartner` moved the partner ACTIVE to INACTIVE and touched nothing else.
A route already PLANNED for that partner kept holding its packages: the van operator
was gone, the route could still be started, and no other partner could take the
packages (a package is on at most one route of a wave). The planner had no way out.

## Decision

- **Release is a Route command.** `Route.Release(reason)` moves **PLANNED** to the new
  terminal state **RELEASED**; any other state is `illegal-transition`. The reason is a
  closed vocabulary with one value, `PARTNER_DEACTIVATED`. A RELEASED route keeps its
  stops for the record, has no attempts and holds no package: `PackagesInWave` leaves it
  out and `CountUncompleted` counts it as done (like COMPLETED and CLOSED).
- **One event.** Release raises **RouteReleased** `{routeId, waveId, dspId,
  stationNodeId, trackingNumbers, reason, releasedAt}` on the events topic, key routeId,
  type `com.retailnetwork.logistics.last-mile-delivery.route.RouteReleased`. No existing
  event fits (no route-cancel event exists; PackageNotAttempted is about a driver's run),
  so it is new and carries `x-no-consumer-reason`. The analytics projector acknowledges
  it without projecting it.
- **Same unit of work as the deactivation.** DeactivatePartner releases every PLANNED
  route of the partner, at most `ReleaseBatch` (100), in the transaction that
  deactivates it. Where the packages go depends on the wave:
  - wave INDUCTION_CLOSED: they return to the wave's planning pool; an ACTIVE partner
    can plan them again, and at dispatch the ones still unplanned move on as today (A11);
  - wave DISPATCHED (no route can be planned any more): each package is re-inducted onto
    the next eligible wave of the station or deferred (PackageInductionDeferred), the
    way DispatchWave treats an unplanned package; the wave then completes when no route
    is left.
- **Routes on the road are untouched.** OUT_FOR_DELIVERY (and the terminal states) are
  never released. The REST adapter logs at INFO the released, skipped and untouched
  route ids of the deactivation; the REST response is still the partner.
- **No lock cycle, and a fixed lock order.** The batch takes each route row with `FOR
  UPDATE SKIP LOCKED` (`RouteRepository.TryLock`; the in-memory twin always gets it, its
  store serialises every unit of work), then the route's **wave row** the same way
  (`WaveRepository.TryLock`), and only then reads the wave state. A held route row (a
  StartRoute in flight) or a held wave row (a DispatchWave, CancelWave or wave completion
  in flight) makes the route skipped, never waited for; the heal pass retries it. Without
  the wave lock a release and a DispatchWave of the same wave could each act on the
  other's uncommitted state: the release saw INDUCTION_CLOSED and did not re-induct,
  Dispatch saw the route still PLANNED and kept its packages as routed, and the wave
  completed over packages no route held.
- **Lock order of every wave writer**: the route's (or the wave's) own wave row first,
  then the next waves a re-induction writes. DispatchWave and CancelWave take the wave row
  with their version-checked update before they read the routed packages; wave completion
  (`completeWaveIfDone`) takes the wave row (`WaveRepository.Lock`, waiting) before it
  counts the open routes; CloseRoute, and RecordAttempt for a FAILED attempt, lock the
  route's wave before re-inducting. A release never waits on its own wave; the only rows
  any of these writers waits for after its own wave are next waves, which have a later
  cutoff, so every writer locks waves in cutoff order and no cycle can form.
- **Heal pass.** A skipped row, a route beyond the batch, or a route a PlanRoute
  committed while the deactivation ran (PlanRoute reads the partner without a lock, so
  the deactivation's listing can not see that route) is picked up by
  `ReleaseRoutesOfInactivePartners`, an always-on loop in `cmd/api` that every minute
  releases at most `ReleaseBatch` PLANNED routes whose partner is INACTIVE, one unit of
  work per route. It walks the routes by id from a cursor and wraps on a short page, so a
  route that keeps failing can not starve the others; a second pass over the same state
  releases nothing (a RELEASED route is no longer PLANNED). If the skipped row was a
  StartRoute that committed, the route is OUT_FOR_DELIVERY and stays untouched. The
  interval and the batch are fixed, like the idempotency retention: housekeeping, not
  configuration, so no environment variable and no chart change.
- **A deactivated partner starts no route.** Until the heal pass releases such a route,
  StartRoute refuses a route whose partner is INACTIVE with the existing
  `route.ErrPartnerInactive` (409 `partner-inactive`), the refusal PlanRoute already uses.
- Migration 0010 admits RELEASED in the route state check and indexes routes by
  partner and state.

## Consequences

- A deactivated partner no longer strands packages; the planner re-plans them in the
  same wave, or they move to the next wave on their own.
- The REST route state, the MCP `get_route` tool and the A2A `get_route` skill gain the
  value RELEASED; a client that switches on the route state must tolerate it.
- A RELEASED route stays readable (GET /routes/{routeId}) with its stops.
- A future consumer (dispatch planning, partner performance) declares RouteReleased and
  the producer then removes the `x-no-consumer-reason`.
