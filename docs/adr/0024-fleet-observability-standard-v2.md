# ADR 0024: Fleet observability standard v2

## Status

Accepted (2026-12-25). Extends ADR 0008.

## Context

ADR 0008 gave this service trace ids in logs, one HTTP chain, trace context in
outbox headers and consumer spans. An audit of every binary found that queries
and publishes were invisible, MCP tool calls had no span, `/readyz` was still
traced and measured, and decode errors repeated payload values in logs and
spans.

## Decision

- One HTTP chain, `internal/adapters/httpobs`, for the REST, reports, projector
  admin, MCP and A2A routers. `/healthz` and `/readyz` are left out of spans,
  request metrics and request logs; active requests are measured too.
- Every pgx pool (OLTP and analytical) is traced by `otelpgx` and reports its
  statistics. Spans carry the statement, never the bound values; `outbound/pgtrace`
  reduces query errors to their SQLSTATE.
- Every published message has one `<topic> publish` producer span, parented to
  the trace stored with the outbox row, or to the failed consume span for a
  dead letter. Its context replaces the `traceparent` header.
- Every MCP `tools/call` and A2A skill has one span. Client-chosen names are
  reduced to a fixed set and error text from the client is not recorded.
- Logs and spans name a decode, validation or database data error by a fixed
  reason, and so does the dead letter's `x-dlq-error` header.
- The chart's `mcp.environment` and `a2a.environment` follow `environment`
  unless set.

## Consequences

- Kafka consumers of this context see the publish span as their parent.
- To debug a rejected message, read `x-dlq-error` for the reason and the dead
  letter's value for the payload.
- This service makes no outbound HTTP calls, so there is no HTTP client span.
  A future client must use `otelhttp.NewTransport` and keep query strings out
  of the span.
