---
id: index
title: Architecture decision records
sidebar_label: ADR index
slug: /
sidebar_position: 0
---

# Architecture decision records

The decisions of `last-mile-delivery`, in the order they were taken. The ADR bodies
are immutable; a changed decision gets a new ADR that supersedes the old one.
The *Status* column is copied from each ADR's own `## Status` section.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](./0001-last-mile-delivery-bounded-context.md) | Last-Mile Delivery is a bounded context of the retail network | Accepted (bootstrap) |
| [0002](./0002-aggregates-and-invariants.md) | the DeliveryWave, Route, DeliveryServicePartner and PackageAttemptHistory aggregates, their invariants and the assumptions the model left open | Accepted (2026-10-23) |
| [0003](./0003-consumed-contracts-and-local-read-models.md) | consumed contracts, local read models and relationships | Accepted (2026-10-23) |
| [0004](./0004-cloudevents-envelope-and-type-catalogue.md) | CloudEvents envelope and type catalogue | Accepted (2026-10-23) |
| [0005](./0005-runtime-outbox-http-and-readiness.md) | runtime, outbox, HTTP and readiness | Accepted (2026-10-23) |
| [0006](./0006-mcp-server-adoption.md) | a read-only MCP server | Accepted (2026-10-24) |
| [0007](./0007-console-remote.md) | a console web remote | Accepted (2026-10-24) |
| [0008](./0008-fleet-observability-standard.md) | the fleet observability standard (logs, metrics, traces) | Accepted (2026-10-26) |
| [0009](./0009-a2a-inbound-adapter.md) | A2A inbound adapter (a read-only agent) | Accepted (2026-10-29) |
| [0010](./0010-adopt-the-fleet-rest-api-guideline.md) | Adopt the fleet REST API guideline | Accepted (2026-11-01) |
| [0011](./0011-wave-stop-cost-declaration.md) | wave stop-cost declaration (cents, planner-declared, per-stop; F7 provider B) | Accepted (2026-11-05) |
| [0012](./0012-analytics-read-side.md) | analytics read side (projector, reports, separate analytical database; roadmap F9) | Accepted (2026-11-09) |
| [0013](./0013-stop-eta-window.md) | the day-of stop ETA window (StopEtaWindowAssigned at StartRoute, E3 KPI read side; roadmap E3 provider) | Accepted (2026-11-11) |
| [0014](./0014-delivery-point-profile.md) | delivery-point profile (outcome detail, DeliveryPointProfile, DeliveryPointFlagged; roadmap C5) | Accepted (2026-11-11) |
| [0015](./0015-carrier-area-exclusion.md) | carrier-area exclusion (delivery mode on the area read model, CARRIER_HANDOFF areas never induct; roadmap C4) | Accepted (2026-11-13) |
| [0016](./0016-wave-stop-emission-declaration.md) | wave stop-emission declaration (gCo2e, planner-declared, per-stop; roadmap C9 provider) | Accepted (2026-11-14) |
| [0017](./0017-return-pickup-inductions.md) | return-pickup inductions (Induction.Kind, the COLLECTED outcome, PackagePickupOut; roadmap C8-LM, activation-gated) | Accepted (2026-11-14) |
| [0018](./0018-delivery-point-flag-names-every-package-of-a-visit.md) | the delivery-point flag names every package of a failed visit (refines ADR 0014) | Accepted (2026-11-18) |
| [0019](./0019-idempotency-replay-classes-a-retryable-refusal-is-not-stored.md) | idempotency replay classes (every problem type is FINAL, OUTCOME or RETRYABLE; a retryable refusal is not stored; supersedes the "4xx is stored" line of ADR 0010) | Accepted (2026-11-20) |
| [0020](./0020-agent-authority-levels.md) | Agent authority levels on every MCP tool and A2A skill (AS-1; all five routes L1) | Accepted (2026-12-06) |
| [0021](./0021-close-route-with-packages-unattempted.md) | CloseRoute ends a route with packages unattempted (CLOSED, PackageNotAttempted, re-induction without a failure; supersedes the last sentence of ADR 0002 A16) | Accepted (2026-12-12) |
| [0022](./0022-partner-deactivation-releases-planned-routes.md) | deactivating a partner releases its PLANNED routes (RELEASED, RouteReleased, re-plan in the wave or re-induction; SKIP LOCKED batch plus a heal pass; supersedes the G34 reading that a planned route is never re-checked) | Accepted (2026-12-13) |
| [0023](./0023-consumers-wait-for-their-topics-before-joining.md) | the Kafka group consumers wait for their topics to exist before building their reader and joining their group (kafka-go joins inside `NewReader`; a topic missing then is never picked up): metadata poll, 250 ms to 5 s backoff, no upper bound, never creates the topic, `/readyz` unchanged; red-first integration test | Accepted (2026-12-14) |
| [0024](./0024-fleet-observability-standard-v2.md) | observability standard v2: one HTTP chain with probes excluded, traced pgx pools, producer spans, MCP tool spans, no payload values in logs or spans | Accepted (2026-12-25) |
| [0025](./0025-route-offers-and-the-cascade.md) | route offers to partners and the cascade (opt-in `UNASSIGNED` routes; offers, expiry, sweep and `UNCOVERED`) | Proposed (2026-12-25) |
| [0026](./0026-delivery-hold-before-induction.md) | a delivery hold before induction (`DeliveryHoldAccepted` / `DeliveryHoldRefused`) | Accepted (2026-12-26) |
