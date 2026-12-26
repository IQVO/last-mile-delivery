---
paths:
  - "internal/adapters/inbound/http/**"
  - "apis/openapi*.yaml"
  - "apis/openapi/**"
---

# REST API (inbound adapter)

Route -> use case, kept in sync with `apis/openapi.yaml` (registered in
`internal/adapters/inbound/http/server.go`, handlers in `handlers.go`, wired in
`cmd/api/wiring.go` `buildServer`):

- `POST /waves` -> `ScheduleWave` (201)
- `GET /waves?stationNodeId=&serviceDate=` -> `ListWaves` (`{"items":[...]}`)
- `GET /waves/{waveId}/stops` -> `GetWaveStops` (`{"items":[...]}`)
- `POST /waves/{waveId}/induction-closures` -> `CloseInduction` (keyed)
- `POST /waves/{waveId}/dispatches` -> `DispatchWave` (keyed)
- `POST /waves/{waveId}/cancellations` -> `CancelWave` (keyed; body `{"reason"}`)
- `POST /routes` -> `PlanRoute` (201)
- `GET /routes/{routeId}` -> `GetRoute`
- `POST /routes/{routeId}/starts` -> `StartRoute`
- `POST /routes/{routeId}/attempts` -> `RecordAttempt` (201)
- `POST /routes/{routeId}/offers` -> `OfferRoute` (201, keyed)
- `POST /routes/{routeId}/offers/{offerId}/acceptances` -> `AcceptOffer` (keyed)
- `POST /routes/{routeId}/offers/{offerId}/declines` -> `DeclineOffer` (keyed)
- `POST /partners` -> `ContractPartner` (201)
- `POST /partners/{dspId}/deactivations` -> `DeactivatePartner`
- `GET /healthz` (liveness), `GET /readyz` (readiness): not business operations.
- Not served by `cmd/api`: the read-only `GET /reports/...` routes (tag `reports`, `cmd/lm-reports`, `internal/adapters/inbound/reportshttp`, ADR 0012; rules in `.claude/rules/analytics.md`).

## Conventions

- **Errors** are RFC 9457 `application/problem+json`: `type` is a kebab-case slug
  (`internal/adapters/inbound/http/errors.go`, `problemCatalogue`), plus `title`,
  `status`, `detail`, `instance`. Shared: `not-found` 404, `illegal-transition` 409,
  `concurrent-update` 409, `validation-failed` 422; one slug per model `Err...`
  (`route-over-capacity`, `already-delivered`, `invalid-wave-times`, ...); an
  unmapped error is an opaque 500 `internal-error`. A new `Err` needs a catalogue
  row (with its replay class), a row in `TestProblemMapping` (`handlers_test.go`)
  and a row in the ADR 0019 class table.
- **Idempotency-Key** is required on every POST
  (`idempotency.go`, store `postgres/idempotency.go`, table `idempotency_keys`,
  24 h, `idempotency.TTL`; rows older than it are deleted hourly by the retention
  loop `cmd/api/retention.go` via `Store.PurgeExpired`, ADR 0019 addendum): same
  key + same request replays the stored answer with
  `Idempotency-Replayed: true`, same key + other request is 409
  `idempotency-key-reused`, a missing key 400 `idempotency-key-required`, a key
  outside 1-128 printable ASCII 400 `idempotency-key-invalid`; the key is GLOBAL
  (looked up alone, fingerprint = method + path + body hash); a 2xx and a
  FINAL (or OUTCOME) refusal are stored, a 5xx and a RETRYABLE refusal are not
  (the key is released, the retry executes; the class is the `class` field of
  the `problem` in `errors.go`, the table is ADR 0019 and a test holds it equal
  to the catalogue; a new problem declares its class or a unit test fails, and
  the middleware names no slug); the key row commits with the aggregate + outbox in ONE
  transaction; concurrent requests with one key run once (advisory lock). A new
  POST goes in the `r.Group` of `server.go` that applies the middleware, never
  outside it. List GETs are paged `{items,nextCursor}` (`limit` + keyset
  `cursor`).
- **NUL** (U+0000) is rejected before anything else (`nul.go`): 404 in the path,
  422 `validation-failed` in the query or body.
- Bodies are decoded strictly (`decodeJSON`): unknown fields, an empty body and
  trailing data are 422 `validation-failed`.
- **No PII**: no request or response carries an address or a name; packages are
  tracking numbers, stops are opaque `stopKey` groups.
- **Handlers hold no business logic**: decode, call a use case, encode the view.
- **Auth**: none. REST is unauthenticated, as in the rest of the network
  (`internal/architecture/fitness_test.go` `TestNoAuthMiddlewareReintroduced`
  keeps it so).
- Unit tests (`handlers_test.go`, `idempotency_test.go`) run the real use cases
  over the memory test doubles; the Postgres store is proven in
  `internal/adapters/outbound/postgres/idempotency_integration_test.go` and the
  whole stack in `cmd/api/e2e_integration_test.go`.
