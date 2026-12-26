# ADR 0008: Fleet observability standard v2

## Status

Accepted (2026-12-25). Extends ADR 0003.

## Context

ADR 0003 brought telemetry to `cmd/api`, and `cmd/mcp` followed it. An audit against the fleet standard v2 (reference:
order-management) found that neither Postgres pool was traced or reported statistics, MCP tool calls had no span, the
REST router still traced, measured and counted `/readyz`, and there was no active-request metric.

## Decision

- Both binaries share one HTTP chain, `internal/adapters/httpobs`: RequestID, otelchi, request duration, active
  requests, request log, panic recovery. `/healthz` and `/readyz` are excluded from spans, metrics and logs.
- Both pools use the `otelpgx` tracer (statement text, never bound values) and `otelpgx.RecordStats`. The MCP read-only
  pool reports as `db.client.connection.pool.name=read-only` so it does not merge with the write pool.
- Each MCP tool call has one span, `mcp.tool <name>`. A failed call records the error slug only, because the detail can
  quote client-chosen input.
- A fitness test fails on a JSON log handler without trace ids and on a pgxpool without a tracer.

No Kafka spans (the simulator publishes and consumes nothing) and no business counter (ADR 0003).

## Consequences

Query spans appear only under a parent span: the background idempotency purge produces none.
- Postgres error text never reaches a query span: `outbound/pgtrace` keeps only the severity and SQLSTATE.
