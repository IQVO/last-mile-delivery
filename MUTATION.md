# MUTATION.md — mutants gremlins reports that tests cannot kill

Measured 2026-11-15 with gremlins v0.6.0 (`make mutation-full`, then `make mutation`).
The gate in `.gremlins.yaml` sits strictly below the lowest package
(`deliverypoint` measured efficacy 97.62%, mutant coverage 89.36%; ADR 0018 rewrote the tagless
`switch` of `tally`, the ring trim and the 60-day window so that package is now 100% / 100% and has
no entry below). Nothing here is silenced by
configuration; each entry is a mutant that stays LIVED or NOT COVERED.

## Equivalent (LIVED)

None.

## NOT COVERED (go coverage cannot see the line)

| Package | File:line | Mutator | Why |
|---|---|---|---|
| route | route_eta.go:8:21, 11:18 | ARITHMETIC_BASE | `EtaWindowWidth = 2 * time.Hour` and `MinEtaSpan = 30 * time.Minute`: `const` declarations have no statement, so go coverage never marks them. |

## Wave 2 (model-based tests): measurement per package, 2026-12-19

gremlins v0.6.0 with this `.gremlins.yaml` (plain thresholds `efficacy: 97`, `mutant-coverage: 89`, unchanged),
`go clean -testcache` and a private `GOCACHE` before each run, one `gremlins unleash <pkg>` per package exactly as the
`mutation-fast` CI job and `make mutation` loop them. "Before" is origin/develop (59921e3), "after" is this branch.

| Package | Before: killed / lived / not covered, efficacy, mutant coverage | After |
|---|---|---|
| `internal/domain/deliverypoint` | 49 / 0 / 0, 100.00%, 100.00% | 49 / 0 / 0, 100.00%, 100.00% |
| `internal/domain/history` | 25 / 0 / 0, 100.00%, 100.00% | 25 / 0 / 0, 100.00%, 100.00% |
| `internal/domain/partner` | 13 / 0 / 0, 100.00%, 100.00% | 13 / 0 / 0, 100.00%, 100.00% |
| `internal/domain/route` | 103 / 0 / 2, 100.00%, 98.10% | 103 / 0 / 2, 100.00%, 98.10% |
| `internal/domain/shared` | 33 / 0 / 0, 100.00%, 100.00% | 33 / 0 / 0, 100.00%, 100.00% |
| `internal/domain/wave` | 59 / 0 / 0, 100.00%, 100.00% | 59 / 0 / 0, 100.00%, 100.00% |
| `internal/analytics/report` | 43 / 0 / 0, 100.00%, 100.00% | 43 / 0 / 0, 100.00%, 100.00% |

The two route NOT COVERED mutants are the `const` declarations listed above. Every class-A domain package (wave, route,
history, partner, deliverypoint) was already mutated on every PR: `mutation-fast` and `make mutation` loop
`./internal/domain/*/` (so a new domain package is gated the moment it exists) plus `./internal/analytics/report/`. Wave 2
left `ci.yml` and the Makefile unchanged and corrected the stale HARNESS.md row that still said "one aggregate". The
gremlins counts did not move because wave 1 already killed every mutant gremlins generates here; the new model tests
were checked against 29 hand mutations gremlins cannot generate (whole event values, re-zoned Restore, ring order,
fingerprint path, use-case placement), 28 killed (PBT.md, "Hand mutations"). The `...PropCoverage` twins run inside
gremlins' test command at rapid's default 100 checks and never failed the coverage pass.
