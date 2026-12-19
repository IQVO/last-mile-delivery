# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each).

## Fuzz targets (Go native fuzzing)

| Target | Package | Contract |
|---|---|---|
| `FuzzDecodeStrictAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/a2a` | FuzzDecodeStrictAcceptsOnlyOneJSONValue: any bytes either decode or are rejected; an accepted document is one JSON value (trailing data, including a stray closing bracket, is never accepted), or empty (documented: an absent docume |
| `FuzzParseSkillRequestText` | `internal/adapters/inbound/a2a` | FuzzParseSkillRequestText: a text part holding any string never panics the request parser; an accepted request names a skill and came from valid JSON; a rejected one is a 400 malformed-skill-request problem and a zero request. |
| `FuzzSkillArguments` | `internal/adapters/inbound/a2a` | FuzzSkillArguments: arbitrary argument bytes to either skill never panic and never end in an internal error: they come back as a result or as a 400 (unusable arguments), 404 (unknown route) or 422 (a station or date that is not we |
| `FuzzAnswerTextPart` | `internal/adapters/inbound/a2a` | FuzzAnswerTextPart: a whole delegation (any text in the first part) is always answered, never raised: the reply is one agent message with a data part and a text summary, whose envelope carries exactly one of a result and a problem |
| `FuzzListWavesArguments` | `internal/adapters/inbound/a2a` | FuzzListWavesArguments: the station and the date are matched exactly: a blank one is a 400, one that is not a well-formed id or a real YYYY-MM-DD date is a 422, any other pair answers with a list that is the one wave of the seeded |
| `FuzzGetRouteID` | `internal/adapters/inbound/a2a` | FuzzGetRouteID: a route id is matched exactly: only route-1 is found, a blank one is a 400 and every other string is a 404, never a 500. |
| `FuzzToolCallRawArguments` | `internal/adapters/inbound/mcp` | FuzzToolCallRawArguments: any JSON arguments to any tool name never panic the server and never poison the session: a well-formed call afterwards still answers from the seeded world. |
| `FuzzListWavesArguments` | `internal/adapters/inbound/mcp` | FuzzListWavesArguments: the station and the date are matched exactly: one that is not a well-formed id or a real YYYY-MM-DD date is refused as validation-failed (a tool error, never a transport error); any other pair answers with  |
| `FuzzGetRouteID` | `internal/adapters/inbound/mcp` | FuzzGetRouteID: a route id is matched exactly: only route-1 is found, every other string is a not-found tool error, never a transport error. |
| `FuzzGetWaveStopsID` | `internal/adapters/inbound/mcp` | FuzzGetWaveStopsID: a wave id is matched exactly: only wave-1 is found (and lists its two stops, one per stop key), every other string is a not-found tool error. |
| `FuzzDecodeJSONAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/http` | FuzzDecodeJSONAcceptsOnlyOneJSONValue: any request body either decodes or is rejected; an accepted body is exactly one JSON value (trailing data, including a stray closing bracket, is never accepted). |
| `FuzzContainsNULAgreesWithJSONStrings` | `internal/adapters/inbound/http` | FuzzContainsNULAgreesWithJSONStrings: containsNUL never panics on any bytes, and for a JSON string it agrees with the string itself (raw NUL byte or the \u0000 escape found; an escaped backslash followed by "u0000" is not a NUL). |
| `FuzzWriteRequestBodies` | `internal/adapters/inbound/http` | FuzzWriteRequestBodies: any body sent to any state-changing route answers with a 2xx or a 4xx problem and never a 5xx: a 4xx is application/problem+json with a non-empty slug, a 2xx is JSON, and a refused write leaves the world ex |
| `FuzzDecodeCursor` | `internal/adapters/inbound/http/page` | FuzzDecodeCursor: any string is either rejected with ErrInvalidCursor or decodes to a position with a non-empty id that re-encodes to a cursor decoding to the same position. |
| `FuzzLimitAndCursorQuery` | `internal/adapters/inbound/http/page` | FuzzLimitAndCursorQuery: any raw query string never panics the query readers, and Limit only ever returns a value inside 1..MaxLimit. |
| `FuzzConsumersHandleEventData` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleEventData: a well-formed CloudEvent envelope around ANY data payload, id and subject never panics a consumer; the outcome is nil or a classified poison message, a poison message changes nothing, and a redelivery |
| `FuzzConsumersHandleRawMessage` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleRawMessage: any bytes on a topic never panic a consumer; what is not a CloudEvent is a classified poison message that stores nothing. |
| `FuzzAnalyticsConsumerEventData` | `internal/adapters/inbound/kafka` | FuzzAnalyticsConsumerEventData: a well-formed CloudEvent of any of this context's types around ANY data and subject never panics the projector and is answered with nil: projected, dead-lettered with its original bytes, or skipped. |
| `FuzzAnalyticsConsumerRawMessage` | `internal/adapters/inbound/kafka` | FuzzAnalyticsConsumerRawMessage: any bytes never panic the projector and are answered with nil. |
| `FuzzRestoreSnapshotJSON` | `internal/domain/route` | FuzzRestoreSnapshotJSON: a persisted route, however corrupt, never panics Restore; a refusal is an invalid-snapshot error; an accepted row has numbered stops, a first attempt per package at most, no attempts while PLANNED or RELEA |
| `FuzzValidatorsNeverPanic` | `internal/domain/shared` | FuzzValidatorsNeverPanic: the id, text, stop key and date validators never panic on any string; ValidID agrees with its shape, a valid stop key is a valid text of at most MaxStopKey characters, and a valid date reads back to the s |
| `FuzzRestoreSnapshotJSON` | `internal/domain/partner` | FuzzRestoreSnapshotJSON: a persisted partner, however corrupt, never panics Restore; a refusal is an invalid-snapshot error; an accepted row has a van capacity in 1..MaxVanCapacity and a known state, and snapshots back to itself. |
| `FuzzRestoreSnapshotJSON` | `internal/domain/deliverypoint` | FuzzRestoreSnapshotJSON: a persisted profile, however corrupt, never panics Restore; a refusal is an invalid-snapshot error; an accepted row has counters that add up, at most MaxStrikes strikes of distinct routes, a flag open exac |
| `FuzzRestoreSnapshotJSON` | `internal/domain/history` | FuzzRestoreSnapshotJSON: a persisted history, however corrupt, never panics Restore; a refusal is an invalid-snapshot error; an accepted row has 0 to MaxFailedAttempts failures, is RETURN_INITIATED exactly when it holds MaxFailedA |
| `FuzzRestoreSnapshotJSON` | `internal/domain/wave` | FuzzRestoreSnapshotJSON: a persisted wave, however corrupt, never panics Restore; a refusal is an invalid-snapshot error; an accepted row has its assigned stops equal to the distinct stop keys within the capacity, snapshots back t |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestCursorRoundTripProp` | `internal/adapters/inbound/http/page` | TestCursorRoundTripProp: Decode(Encode(p)) == p for every position with a non-empty id. |
| `TestPagesConcatenateToTheFullListProp` | `internal/adapters/inbound/http/page` | TestPagesConcatenateToTheFullListProp: walking a keyset-ordered collection page by page returns every row once, in order, never more than `limit` per page, and ends on a page without a cursor. |
| `TestLimitProp` | `internal/adapters/inbound/http/page` | TestLimitProp: Limit accepts exactly the integers 1..MaxLimit and rejects everything else. |
| `TestRouteModelProp` | `internal/domain/route` | TestRouteModelProp plans a route over generated inductions and drives it through random start / attempt / complete / close / release commands, valid and invalid, and checks every outcome against the documented rules: attempts only |
| `TestPlanRefusesEachBrokenRuleProp` | `internal/domain/route` | TestPlanRefusesEachBrokenRuleProp: Plan over a valid world succeeds as a PLANNED version 1 route raising RoutePlanned; the same plan with exactly one rule broken is refused with that rule's sentinel, returns no route and no event. |
| `TestRouteRestoreRefusesCorruptRowsProp` | `internal/domain/route` | TestRouteRestoreRefusesCorruptRowsProp: a snapshot a route produced (in any state it can reach) always restores; the same row with exactly one invariant broken never does, and the refusal is ErrInvalidSnapshot. |
| `TestEtaWindowsProp` | `internal/domain/route` | TestEtaWindowsProp: EtaWindows answers nothing for no stops or less than MinEtaSpan left, otherwise one window per stop, in stop order, each exactly min(EtaWindowWidth, span) wide (to the minute), on the minute grid, inside what i |
| `TestDetailValidProp` | `internal/domain/route` | TestDetailValidProp: an outcome detail is allowed exactly where the contract says: none is always allowed, NOT_HOME / ACCESS_PROBLEM / OTHER only for a FAILED attempt, SAFE_PLACE_USED only for a DELIVERED one, nothing for COLLECTE |
| `TestValidIDMatchesItsShapeProp` | `internal/domain/shared` | TestValidIDMatchesItsShapeProp: ValidID accepts exactly the documented shape (1 to MaxID characters of A-Z a-z 0-9 . _ : -, starting with a letter or a digit), for strings drawn from the id alphabet, near-misses of it and bytes. |
| `TestValidTextNProp` | `internal/domain/shared` | TestValidTextNProp: free text is accepted exactly when it is non-blank, trimmed, control-free and within the limit counted in characters: a text built to satisfy the rules is accepted, and each rule broken on its own refuses it. |
| `TestValidDateProp` | `internal/domain/shared` | TestValidDateProp: a date is valid exactly when it is a real calendar day written YYYY-MM-DD: every real day formats to a valid date, and the same day with a rolled-over month or day, without padding or with another separator is r |
| `TestContractAcceptsExactlyValidPartnersProp` | `internal/domain/partner` | TestContractAcceptsExactlyValidPartnersProp: Contract succeeds exactly when the partner and station ids are valid and the van capacity is 1..MaxVanCapacity; a success is an ACTIVE version 1 partner that restores from its own snaps |
| `TestDeactivateIsOneWayProp` | `internal/domain/partner` | TestDeactivateIsOneWayProp: an ACTIVE partner deactivates once (version+1, INACTIVE); every later deactivation is an illegal transition that changes nothing; the partner restores from its snapshot in either state. |
| `TestPointObservationsProp` | `internal/domain/deliverypoint` | TestPointObservationsProp feeds a profile random observations (failures with and without a counted category, deliveries, collections, a few invalid ones) at random instants and checks the contract of ADR 0014 after every one: the  |
| `TestNewAcceptsExactlyAddressStopKeysProp` | `internal/domain/deliverypoint` | TestNewAcceptsExactlyAddressStopKeysProp: New succeeds exactly for a valid stop key that is not a package-own "pkg:" stop, which never gets a profile. |
| `TestHistoryModelProp` | `internal/domain/history` | TestHistoryModelProp drives a package from its arrival through random place / unplace / failed attempt / delivered commands, valid and invalid, and checks every outcome against the documented rules: the third failed attempt (and o |
| `TestArriveAcceptsExactlyValidArrivalsProp` | `internal/domain/history` | TestArriveAcceptsExactlyValidArrivalsProp: Arrive succeeds exactly when the tracking number and the station are valid ids, the assignment id is empty or a trimmed text of at most MaxAssignmentID characters and the arrival instant  |
| `TestWaveModelProp` | `internal/domain/wave` | TestWaveModelProp drives a wave through random induct / close / dispatch / complete / cancel / declare commands, valid and invalid, and checks every outcome against the documented rules: capacity is counted in distinct stops (a pa |
| `TestScheduleAcceptsExactlyValidWavesProp` | `internal/domain/wave` | TestScheduleAcceptsExactlyValidWavesProp: Schedule succeeds exactly when the ids, the date, the capacity and the order inductCutoffAt < windowStart < windowEnd are valid; a success is an OPEN version 1 wave holding no stop, and a  |
| `TestRestoreRefusesCorruptRowsProp` | `internal/domain/wave` | TestRestoreRefusesCorruptRowsProp: a snapshot a wave produced always restores; the same row with exactly one invariant broken never does, and the refusal is ErrInvalidSnapshot (a corrupt row cannot become a live wave). |

## Model-based coverage

Wave 2 (fleet standard: model-based tests for every stateful aggregate). Every model test is a harness struct with one
method per command, run with `t.Repeat` through `modelCoverage.repeat` (`model_coverage_test.go`, one copy per package),
and has a `...PropCoverage` twin that asserts, at rapid's default 100 checks (what `go test` and gremlins run), that every
action ran, every command was both accepted and refused, and every non-initial state was reached. Each twin was run
200-400 times (`go test ./<pkg> -run Coverage -count=200`) with no miss.

| Package | Class | Test | What the model is |
|---|---|---|---|
| `internal/domain/wave` | A (DeliveryWave) | `TestWaveModelProp` + `Coverage` (upgraded) | state enum, inductions (tracking number, stop key, kind, instant), declared cost/emission, version; whole-value events; identity as literals; `Restore(Snapshot)` also from re-zoned instants (inductions too); copy-out of `Inductions` |
| `internal/domain/route` | A (Route) | `TestRouteModelProp` + `Coverage` (upgraded) | state enum, attempts in order, derived stop outcomes; whole-value events (Start's per-package events and ETA events, `DeliveryAttempted`, `PackageNotAttempted`, `RouteReleased`); `HasPackage`/`AttemptOf`/`NotAttempted`/`StopOutcome` (incl. out-of-range stops); re-zoned Restore; copy-out of `Stops` |
| `internal/domain/history` | A (PackageAttemptHistory) | `TestHistoryModelProp` + `Coverage` (upgraded) | status, failure count, version; whole-value `PackageInductionDeferred` (assignment id) and `PackageReturnInitiated`; identity as literals; re-zoned Restore |
| `internal/domain/partner` | A (DeliveryServicePartner) | `TestPartnerModelProp` + `Coverage` (new) | a fleet of partners: Contract with each rule broken (ids, van capacity 0/-1/max+1) and Deactivate legal/illegal; getters, snapshot and Restore against the model |
| `internal/domain/deliverypoint` | A (DeliveryPointProfile) | `TestPointModelProp` + `Coverage` (new, independent) | counters, strikes (route, packages, category, instant, told packages), flag instant, newest attempt; each `DeliveryPointFlagged` as a whole value, chunked by `MaxEventPackages`; window boundary drawn exactly; re-zoned Restore. The wave-1 `TestPointObservationsProp` read the strikes and the flag reason back from the profile, so it stays as a second property and the new model replaces it as the oracle |
| `internal/domain/shared` | B (validators, `UTC`) | wave 1 `TestValidIDMatchesItsShapeProp`, `TestValidTextNProp`, `TestValidDateProp`, `FuzzValidatorsNeverPanic` | already covered, no gap |
| `internal/analytics/report` | B (range rules, ratios, freshness) | `TestParseRangeMatchesAReferenceProp`, `TestRatioProp`, `TestComputeFreshnessProp`, `FuzzParseRange` (new) | a day-count reference oracle for `ParseRange` (0, 1, MaxDays-1, MaxDays, MaxDays+1 drawn explicitly; omitted bounds), Ratio postcondition + monotonic numerator, freshness never negative and in UTC; the fuzz target is the `from`/`to` query decoder |
| `internal/application/usecases` | A (service) | `TestInductionServiceModelProp` + `Coverage` (new) | the induction side over the in-memory adapters (atomic unit of work): ScheduleWave + sweep (A19), LabelIssued and LoadArrived consumers (A6, A18; first label kept, ADR 0003), CloseInduction, DispatchWave (leftovers re-inducted, A11; no route so the wave completes, A9), CancelWave (moved or deferred, G17). Model: waves (cutoff, capacity, inductions, version) and packages (status, assignment, arrival, version). Every outbox event is predicted as a whole value, then encoded with the real `kafka.Encoder` and decoded with `cloudevents.Decode` (type `com.retailnetwork.logistics.last-mile-delivery.<entity>.<Name>`, subject, specversion 1.0). A redelivered CloudEvent (same id) claims nothing and publishes nothing; a refused command leaves `Store.Counts()` unchanged; the minted wave id must be fresh. A `relay` action dispatches/cancels a wave with packages while a later wave has room (else that path is too rare at 100 checks); the coverage twin pools three runs |
| `internal/adapters/inbound/http` | A (Idempotency-Key guard) | `TestIdempotencyKeyModelProp` + `Coverage` (new) | the real router + `RequireIdempotencyKey` over `memory.Idempotency` and the in-memory service: fresh answers predicted (201/200/404/409/422 + slug), "stored or not" from the declared replay class (`ReplayCatalogue`, ADR 0019), retry = byte-identical body + `Idempotency-Replayed: true` + no new outbox row, a key reused on another body or another path = 409 `idempotency-key-reused`, a not-stored refusal (unknown station, illegal transition, not found) re-executes on retry (a station registered in between turns the retry into a 201); outbox, waves and stored-key count compared after every request |
| `internal/domain/*` events files, `views`, `ports`, `outbox`, `idempotency` | E | - | event structs, read views, ports and the store interface: no behaviour of their own (the stores are covered by the repocontract integration tests) |

Shape notes: the wave, route and service models gate the commands that end a state early (close/cancel of an OPEN wave,
release of a PLANNED route, close of a partly attempted route) to one draw in four and run the real next command
otherwise, and draw valid commands with at most one injected fault, so the deep states are reached at 100 checks. The
route ETA events take their bounds from `EtaWindows` (its own contract is `TestEtaWindowsProp`); route id, stop number,
stop key and packages come from the model.

### Hand mutations (each new or upgraded property must fail and shrink)

`~/.hermes/cache/scratch/mbt/last-mile-delivery-handmut.py` (overlay, the tree is never touched): 29 mutants, 28 killed
and shrunk, 1 equivalent:

- partner: drop `version++` in Deactivate; capacity `< 1` -> `< 0`.
- history: drop the assignment id from `PackageInductionDeferred`; third failure `>=` -> `>`; Restore without `UTC`.
- wave: `RemainingStops` without the assigned stops; cutoff `!at.Before` -> `at.After`; Restore keeps non-UTC induction instants; `WaveCostDeclared.DeclaredAt` from the cutoff.
- route: `PackagePickupOut` without its stop key; `PackageNotAttempted` without the reason; `RouteReleased` without its packages; Restore keeps non-UTC attempt instants.
- deliverypoint: `FlaggedAt` = the first flag instant; a package named twice in one strike; window `Before` -> `!After`; the ring drops the newest strike.
- use cases: a full wave stops the placement instead of trying the next; a waiting package is "placed" when no wave took it; a cancelled/dispatched package is never unplaced; CancelWave drops the re-induction events.
- Idempotency-Key guard: no `Idempotency-Replayed` header; every answer stored (RETRYABLE too); the fingerprint check off; the path left out of the fingerprint (killed only once `reuse` sends the same empty body to another path).
- analytics report: range `>` -> `>=` MaxDays; `Ratio` defined for 0; freshness keeps the caller's zone.
- Equivalent: InductOnArrival without its CloudEvents-id claim (`!ok` ignored) survives, see OBS-4.

### Observations (wave 2)

- **OBS-4: the CloudEvents-id claim of `LoadArrived` (and `LabelIssued`) is redundant at the service level.** Re-applying
  an arrival changes nothing: a package with a history is ignored unless it waits, and a waiting package never has an
  eligible wave with room (the sweep on every ScheduleWave and the re-induction on cancel/dispatch would have placed it),
  `rm_inbound_packages` and `rm_package_stops` keep the first row. The service model's `redeliver` therefore cannot kill a
  mutant that skips the claim. The claim still matters for the ProcessedEvents audit and for a future consumer with
  side effects; nothing to change.
- **OBS-5 (harness): `fuzz-nightly` ends at its 120-minute job timeout, not on a crash.** The runs of 2026-12-19
  (50470878266 scheduled, 50423726681 dispatched) were cancelled after 2h with every target that ran passing: 25
  targets x 5 min plus the build exceed `timeout-minutes: 120`, and wave 2 adds `FuzzParseRange` (26). The workflow is
  unchanged here; raising the timeout or giving `fuzz-smoke.sh` a total budget is the owner's call.

## Not covered, and why

- Postgres repositories, the idempotency-key replay middleware, the outbox relay and the analytics projection store need a database: the testcontainers integration tests cover them (`make integration`).
- The consumers and the REST/MCP/A2A fuzz targets run over the in-memory store and never-failing fakes, so a transient (retryable) error is not reachable by construction; the contract checked is "nil, or a classified poison message that stores nothing".
- `lm-reports` (`internal/adapters/inbound/reportshttp`): example tests only. The analytics `report` package has properties and a fuzz target since wave 2 (see "Model-based coverage").
- The use-case layer beyond induction (PlanRoute, StartRoute, RecordAttempt, CloseRoute, partner deactivation with route release): covered by the aggregate model tests and example tests, not by the service model. The service model covers the induction side (see "Model-based coverage").
- `RouteRepository`/`WaveRepository` keyset ordering: needs Postgres; the in-memory double is covered by the kit's page properties only for the cursor codec and page walk.

## Findings

- Request/skill JSON decoders (`decodeJSON` in the REST adapter, `decodeStrict` in the A2A adapter) used `dec.More()` to reject trailing data, which is false before a closing bracket, so a body like `{}}` was accepted. The second token must now be EOF (own fix, found by `FuzzDecodeJSONAcceptsOnlyOneJSONValue` and `FuzzDecodeStrictAcceptsOnlyOneJSONValue`).

## Observations (behaviour kept; for the owner)

- **OBS-1 (fixed in the `fix/last-mile-obs1` PR): a backdated attempt was struck after the expiry step of its own `Observe`** (`internal/domain/deliverypoint`). An attempt reported more than `StrikeWindowDays` (60) before the newest attempt already seen at the point was added to the ring *after* `expire` ran, so it counted (and could open the flag and raise `DeliveryPointFlagged`) until the next observation dropped it. The contract says otherwise in three places: the `DeliveryPointFlagged` AsyncAPI description ("strikes older than 60 days from the newest attempt do not count"), ADR 0018 point 5 ("the 60-day window measured from the newest attempt time") and the doc of `StrikeWindowDays`; ADR 0014 only fixes the order of the steps, not that a strike already outside the window opens. `Observe` now tallies such an attempt and opens no strike for it (a late package of a visit whose strike is still open still joins that strike). Tests: `TestAnOlderReportKeepsTheWindowAnchoredAtTheNewestAttempt`, `TestALatePackageOfAnOpenVisitStillJoinsItsStrike`, the BDD scenario "An attempt reported more than 60 days before the newest one opens no strike", and both models (`TestPointObservationsProp` no longer clamps, `TestPointModelProp` draws offsets beyond the window and requires `backdated-not-struck`).
- **OBS-2: a NUL in an id reaches Postgres through MCP and A2A** (`get_route`, `get_wave_stops`, the A2A `get_route` skill). REST rejects a NUL in the path (404) and in query/body (422) in `rejectNUL`; the MCP tools and A2A skills pass the raw id to the repository, where `routes.route_id = $1` / the wave lookup is not a `pgx.ErrNoRows` miss for a text with a NUL byte (Postgres refuses it), so the answer would be `internal-error` rather than `not-found`. Inferred from the code, not reproduced: Docker was not running for this run, and over the in-memory store the fuzz targets see `not-found` (documented in their oracles as "every other string is not-found").
- **OBS-3 (cosmetic): the refusal text of an induction with a bad kind says "DELIVERED or PICKUP"** (`wave.Induct`, `checkInductions`); the kind is `DELIVERY`.
- No consumer observation: with never-failing fakes both domain consumers and the analytics consumer return nil or a classified poison error for every input; no retryable error is legitimately reachable, so none is allowed by the oracle.

## Mutation check

Each property was checked by breaking the code under test and running the targeted tests at 1000 rapid checks (46 mutants over the wave, route, history, partner, delivery-point and shared aggregates, the Kafka consumers, the REST problem content type and the MCP/A2A adapters). The first run left five survivors, each closed by strengthening the oracle or the generator: `Restore` accepting `assignedStops > stopCapacity` (new wave corruption), `Restore` accepting a CLOSED route with no NOT_ATTEMPTED attempt (new route corruption property), the strike ring size and a delivery wiping the strikes of its own route (more routes in the generator, an explicit delivery check), and the `ValidID` length boundary (explicit boundary lengths).

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.
