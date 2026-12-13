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
- **No lock cycle.** The batch takes each route row with `FOR UPDATE SKIP LOCKED`
  (`RouteRepository.TryLock`; the in-memory twin always gets it, its store serialises
  every unit of work). A row another writer holds (a StartRoute in flight) is skipped,
  never waited for, so the deactivation can not deadlock with a single-route writer.
- **Heal pass.** A skipped row, or a route beyond the batch, is picked up by
  `ReleaseRoutesOfInactivePartners`, an always-on loop in `cmd/api` that every minute
  releases at most `ReleaseBatch` PLANNED routes whose partner is INACTIVE, one unit of
  work per route. It walks the routes by id from a cursor and wraps on a short page, so a
  route that keeps failing can not starve the others; a second pass over the same state
  releases nothing (a RELEASED route is no longer PLANNED). If the skipped row was a
  StartRoute that committed, the route is OUT_FOR_DELIVERY and stays untouched. The
  interval and the batch are fixed, like the idempotency retention: housekeeping, not
  configuration, so no environment variable and no chart change.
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
