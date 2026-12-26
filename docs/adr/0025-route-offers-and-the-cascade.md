# ADR 0025: Route offers and the cascade

## Status

Proposed (2026-12-25). Extends ADR 0002 (a route may be planned without a partner) and ADR 0022.
Delivered in steps; steps 1 and 2 are implemented (see Delivery).

## Context

A route names one partner when it is planned. If that partner cannot take it, a planner must notice
and act. This context has no partner scorecard, and its cost declarations are per wave stop
(ADR 0011), not per partner, so neither can rank partners.

## Decision

1. Offering is opt-in per route: `POST /routes` without `dspId` yields an `UNASSIGNED` route. Planning
   with `dspId` is unchanged. A `dspId` that is sent blank or null is not an omitted one.
2. The planner supplies the ranked candidates in the request. We do not compute a ranking, store none
   and carry no amounts.
3. One offer is open at a time. It expires after a per-request TTL (default 900 s), capped by the
   wave's delivery window end.
4. Acceptance makes the route `PLANNED` and raises `RouteOfferAccepted` and `RoutePlanned`.
5. Decline or expiry advances the cascade. Exhaustion or window end makes the route `UNCOVERED`
   (terminal), frees its packages as a release does (ADR 0022) and raises `RouteUncovered`.
6. An open offer to a deactivated partner counts as expired.
7. Offers are not made on an already `PLANNED` route.
8. The lock order of ADR 0022 applies: wave, route, histories, next waves. The sweep never waits.
9. There is no authentication: the service cannot prove who answers, so whoever holds the offer id can
   answer it.

## Delivery

| Step | Content | State |
| --- | --- | --- |
| 1 | `UNASSIGNED` routes; migration 0011 (nullable `dsp_id`, `route_offers`, the two new states) | implemented |
| 2 | offer, accept, decline; migration 0012 (candidates, TTL, offer order) | implemented |
| 3 | expiry, `UNCOVERED`, sweep | not implemented |

Until step 3 nothing expires: an unanswered offer past its deadline can be neither accepted nor
declined (`offer-expired`) and blocks a new cascade. A route whose candidates all declined, or whose
declined offer had no eligible successor, stays `UNASSIGNED` and may be offered again. It holds its packages and keeps its wave open
for ever once dispatched: **do not release this context before step 3 is merged.**

## Consequences

- `Route.dspId` is absent on an `UNASSIGNED` route (and later on an `UNCOVERED` one), so readers must
  tolerate its absence and the new states.
- An `UNASSIGNED` route publishes nothing; `RoutePlanned` waits for a partner.
- During a rolling update an old pod cannot read an `UNASSIGNED` row: do not use the feature until the
  rollout has finished. The down migration refuses to run while such a row is stored.
- An uncovered route is not retried: the planner plans a new one. A computed ranking can be added
  later behind the same request field.
