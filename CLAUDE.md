# last-mile-delivery

harness-template: v4

Retail network, bounded context Last-Mile Delivery (Supporting, logistics tier). Owns DeliveryWave, Route, DeliveryServicePartner and the PackageAttemptHistory read-side counter; publishes waves, routes and attempts; consumes LoadArrived (linehaul-transportation), NodeRegistered + ServiceAreaAssigned (node-topology), LabelIssued (shipping-and-tracking) and DeliveryChangeRequested (customer-ordering, answered with DeliveryHoldAccepted/Refused, ADR 0026); calls no sibling.
Design source of truth: IQVO/warehouse-docs `network/model/model.yaml` (context last-mile-delivery), superseded where docs/adr and the cross-context contract decisions say so. This service belongs to the retail network, not the warehouse-systems fleet.
This project is a domain-driven design study, not associated with any company: never name a real company, brand or product in code, comments, ADRs, specs, tests or fixtures (README `## Disclaimer`).

Agent authority: every MCP tool and A2A skill declares a level (`com.warehouse/authority` _meta / `authority:L<n>` skill tag; L1 read, L2 recommend, L3 write - ADR 0020).

## Commands
`make check` (fmt, vet, build, lint, unit + handler + BDD + architecture tests; the pre-push gate), `make coverage` (>= 90% over internal/domain + internal/application), `make mutation` (gremlins per internal/domain/<pkg>, thresholds below measurement),
`make arch-test`, `make integration` (testcontainers Postgres + Kafka, needs Docker; build tag `integration`), `make vuln`. Lint: `golangci-lint run --allow-parallel-runners ./...`.
Guides: `python3 scripts/harness/repo_lint.py`, `python3 scripts/harness/guide_lint.py` must stay clean. Never gate a commit on a piped command.

## Layout (hexagonal)
`internal/domain/{shared,wave,route,partner,history,hold,deliverypoint}` pure Go; `internal/application/{ports (interfaces only),repository (filters),views,usecases,outbox}`;
`internal/adapters/inbound/{http (chi),kafka (consumers, inbox, DLQ)}`; `internal/adapters/outbound/{postgres,kafka,outbox,system,memory,repocontract}`; `internal/adapters/kafka/cloudevents` (the ONLY envelope builder);
`internal/testing/{pgtest,kafkatest}` (testcontainers helpers); `cmd/api` (composition root, `run(ctx)`), `cmd/mcp` and `cmd/a2a` (read-only composition roots); `docs/` (Docusaurus site: pages in `docs/docs/`, ADRs in `docs/adr/`); `features/` (godog, never a .go file at the repo root). Migrations are embedded in `internal/adapters/outbound/postgres/migrations`.

## Runtime rule
Real PostgreSQL and Kafka only. `DATABASE_URL`, `KAFKA_BROKERS`, `LINEHAUL_CONSUMER_GROUP`, `NODE_TOPOLOGY_CONSUMER_GROUP`, `SHIPPING_CONSUMER_GROUP`, `CUSTOMER_ORDERING_CONSUMER_GROUP` are mandatory (boot error naming the variable, before the listener binds; `MIGRATIONS_DATABASE_URL` optional).
The outbox relay is always on (`OUTBOX_MAX_ATTEMPTS` default 20, 0 = unlimited; `OUTBOX_RELAY_INTERVAL` 1s); the process exits non-zero when the relay or a consumer ends on its own.
`/healthz` = liveness; `/readyz` = drain gate + Postgres ping + Kafka metadata request with an EMPTY non-nil topic list on a FRESH connection per check (kafka-go's Client.Metadata is cached and stays "ready" after the broker is gone).
Shutdown: /readyz 503, `SHUTDOWN_DRAIN_DELAY` (5s), drain HTTP, stop consumers and relay. cmd/** never imports internal/adapters/outbound/memory or repocontract. No authentication on REST. See docs/adr/0005.

## REST
chi router implementing every operation of apis/openapi.yaml (including route offers, ADR 0025) plus /healthz, /readyz. Every POST takes `Idempotency-Key` (table `idempotency_keys`, key GLOBAL — looked up alone, fingerprint = method + path + body hash, 24h, replays the stored answer; same key + other request = 409 `idempotency-key-reused`; replay carries `Idempotency-Replayed: true`; fleet REST guideline, ADR 0010). List GETs page with `limit` + keyset `cursor`, body `{items,nextCursor}`.
NUL: 404 in the path, 422 `validation-failed` in query/body. Errors are RFC 9457 problem+json, `type` = slug: not-found, illegal-transition, concurrent-update, validation-failed + one kebab-case slug per model Err (internal/adapters/inbound/http/errors.go).

## Events: CloudEvents 1.0 is MANDATORY
type `com.retailnetwork.logistics.last-mile-delivery.<entity>.<Event>` (entity: wave, route, packageattempthistory, deliveryhold, deliverypointprofile); source `/retailnetwork/last-mile-delivery`; dataschema `urn:retailnetwork:last-mile-delivery:<stream>:<Event>:v1`;
21 events on `retailnetwork.last-mile-delivery.events`, `RoutePlanned` ONLY on `.analytics`; subject and Kafka key = aggregate id (tracking number for the history events); header `content-type: application/cloudevents+json; charset=UTF-8`.
Use internal/adapters/kafka/cloudevents only. Transactional outbox: aggregates + outbox rows in ONE Postgres transaction. Consumers: full-type dispatch, tolerant decoding, inbox `processed_events` in the same transaction as the effect, retry then `<topic>.dlq`.
A new event: domain struct + apis/asyncapi.yaml + ADR 0004 `type:` line in the SAME commit + encoder payload + golden test (.claude/skills/how-to-add-an-integration-event).

## Domain
Aggregates, invariants and assumptions A1-A29 are in docs/adr/0002; consumed contracts and read models in 0003; envelope catalogue in 0004; runtime in 0005. Gap decisions: G5 (DeliveryWaveCancelled is an integration event), G11 (stops grouped by stopKey), G16 (deferral + third failure return), G17 (cancel re-inducts), G34 (partner deactivation, route only from INDUCTION_CLOSED, wave completes with its last route).

## Workflow
GitFlow: feature/* -> PR into develop, CI green before merge, never push develop or main. lefthook: pre-commit fmt/vet/lint, pre-push `make check`. Commit and push after each step.
Chart: charts/last-mile-delivery (api only; renders exactly the env cmd/api reads; refuses empty database, brokers or `*_CONSUMER_GROUP`, any `*_MODE`, and a grace period below `config.shutdownDrainDelay` + 50s). Tests: charts/last-mile-delivery/tests; docs/docs/operations/before-first-release.md rows 5-9 are done, row 11 (registry secrets) is for the repo admin.

A2A: `cmd/a2a` (port 8093) is this context's read-only Agent2Agent agent, skills `list_waves` (read), `get_route` (read), decided in `docs/adr/0009-a2a-inbound-adapter.md`; delegation only (facts stay CloudEvents on Kafka), unauthenticated like REST and MCP; rules in `.claude/rules/fleet/a2a.md`.

<!-- harness:system-assets:start (generated by tools/migrate_v4.py in warehouse-harness-template; do not hand-edit) -->
## System assets: every contract change produces a new asset

A change to a REST API, an event (channel, type, payload), an MCP tool, an A2A skill, or a call this context makes or an event it consumes is only done when the release that carries it has its folder `system/<version>/` on develop. Order: merge the change, release, deploy, then build the folder with the `system-assets-release` skill and PR it. Update `system/interactions.overlay.yaml` in the SAME PR as the integration change. The fleet `harness-health` report flags a release without its folder.
<!-- harness:system-assets:end -->

<!-- harness:scoped-rules:start (generated by tools/migrate_v3.py in warehouse-harness-template; do not hand-edit) -->
## Scoped rules and harness

Claude Code loads each rule below automatically when you touch the matching paths. OpenCode and Codex do NOT: read the rule BEFORE editing matching files.

| When touching | Read |
|---|---|
| `cmd/lm-projector/**`, `cmd/lm-reports/**`, `analytics/**` ... | `.claude/rules/analytics.md` |
| `internal/adapters/**/kafka/**`, `internal/adapters/outbound/outbox/**`, `apis/asyncapi*` | `.claude/rules/integration-events.md` |
| `internal/adapters/inbound/http/**`, `apis/openapi*.yaml`, `apis/openapi/**` | `.claude/rules/rest-api.md` |

Hooks (`scripts/harness/hook.py`, wired for Claude Code, Codex and OpenCode) block pushes to develop/main, `--no-verify`, bare `rm -rf`, and edits to generated files, and feed gofmt/vet findings back after each edit. Before saying "done" run `make check-fast`; the full gate is `make check-all`. `HARNESS_OFF=1` disables the hooks when debugging the harness itself.
<!-- harness:scoped-rules:end -->
