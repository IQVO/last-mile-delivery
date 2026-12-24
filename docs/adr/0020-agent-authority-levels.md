# ADR 0020: Agent authority levels on every MCP tool and A2A skill (AS-1)

## Status

Accepted (2026-12-06). Implements Agentic Standard v2 rule AS-1 (warehouse-docs
`docs/architecture/agentic-standard.md` and `agentic-coordination.md`) for this
context. Refines [ADR 0006](./0006-mcp-server-adoption.md) (MCP server) and
[ADR 0009](./0009-a2a-inbound-adapter.md) (A2A agent) without changing their
surfaces; does not edit other ADR bodies.

## Context

The fleet capability graph (warehouse-docs
`docs/architecture/agent-capability-graph.json`) lists every agent-facing route
of every context with the authority level it declares, so an orchestrating
agent and a reviewer can tell a read from a recommendation from a write
without reading the handler. This context declared none: its three MCP tools
(`get_route`, `get_wave_stops`, `list_waves`) and its two A2A skills
(`get_route`, `list_waves`) were listed as `unclassified`.

The levels (AS-1) are:

- **L1** read: returns facts, changes nothing.
- **L2** recommend: a read-only proposal (`readOnlyHint: true`, raises no event).
- **L3** write: changes state, carries an idempotency key, the caller is accountable.
- **L4** autonomous write with no human gate: forbidden unless an ADR grants it.

Facts from the code: the MCP server is read-only by construction
(`internal/adapters/inbound/mcp/tools.go` `Deps` holds only the read use cases
`ListWaves`, `GetWaveStops`, `GetRoute`; `TestMCPServerIsReadOnly` and
`TestToolSurface` pin it) and every tool already carries
`readOnlyHint: true`. The A2A agent (`internal/adapters/inbound/a2a/server.go`)
holds only `ListWaves` and `GetRoute`; both skills are tagged `read`, never
`write`, and persist nothing. None of these handlers ranks, scores or proposes
an action: each returns stored state (waves, stops, a route with its
attempts), so none is a recommendation.

## Decision

Every MCP tool declares its level in `tools/list` `_meta` under the key
`com.warehouse/authority`, and every A2A skill carries exactly one tag
`authority:L<n>` on the Agent Card.

| Surface | Name | Level | Why |
| --- | --- | --- | --- |
| MCP | `list_waves` | L1 | mirrors `GET /waves`; reads the station's waves for a date, writes nothing |
| MCP | `get_wave_stops` | L1 | mirrors `GET /waves/{waveId}/stops`; reads the inducted packages grouped by stop |
| MCP | `get_route` | L1 | mirrors `GET /routes/{routeId}`; reads the route, its stops and attempts |
| A2A | `list_waves` | L1 | same read use case as the MCP tool; persists nothing |
| A2A | `get_route` | L1 | same read use case as the MCP tool; persists nothing |

There is no L2 and no L3 route here: nothing on either surface recommends,
and every write of the context (schedule, close induction, dispatch, cancel a
wave, plan and start a route, record an attempt, the partner and policy
writes) stays a REST operation behind `Idempotency-Key` (ADR 0006, ADR 0010).
No `readOnlyHint` needed fixing. No surface was widened or narrowed.

Mechanics:

- `internal/adapters/inbound/mcp/authority.go`: the `_meta` key, the one level
  in use (`authorityL1`) and `authorityMeta(level)`; each `mcp.Tool` sets
  `Meta: authorityMeta(authorityL1)`.
- `internal/adapters/inbound/mcp/testdata/tool_registry.golden.json` (this
  repo's golden is the JSON `tools/list` snapshot, not a TSV) gains
  `_meta.com.warehouse/authority` on all three tools.
- The level is a declaration for callers and reviewers, not access control:
  the surfaces stay unauthenticated by the fleet decision of 2026-09-11.

## Fitness functions

- `internal/adapters/inbound/mcp/authority_fitness_test.go`
  `TestEveryAgentToolDeclaresAuthority` lists the tools over the real
  in-memory MCP session and asserts exactly one valid level per tool, a tool
  with `readOnlyHint: false` is L3, a read-only tool is L1 or L2, and the
  pinned level per tool. `TestToolAuthoritySensorFailsOnBadTools` proves the
  sensor fails on missing, unknown and mismatched levels.
- `internal/adapters/inbound/a2a/authority_test.go`
  `TestEveryAgentToolDeclaresAuthority` asserts each card skill carries exactly
  one `authority:L<n>` tag, `write` skills are L3, read skills are L1 or L2,
  and the pinned level per skill; `TestSkillAuthoritySensorFailsOnBadSkills`
  proves that sensor can fail.
- `TestToolRegistryGolden` turns any change of a declared level into a
  reviewed golden diff.

## Consequences

- The capability graph can classify all five routes of this context as L1
  after its next refresh.
- A new tool or skill cannot merge without a level; a future write tool must
  declare L3 together with an ADR 0006 amendment (the read-only gates still
  refuse it today).
- Adding L2/L3 constants waits for the first tool that needs them (the unused
  checker refuses dead constants).
