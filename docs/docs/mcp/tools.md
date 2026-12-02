---
id: tools
title: MCP tools
sidebar_label: MCP tools
sidebar_position: 1
---

# MCP tools

`cmd/mcp` serves the simulator to developers and test agents over MCP
([ADR 0006](/docs/adr/0006-mcp-surface-for-test-agents)): Streamable HTTP,
stateless (no session id), unauthenticated, on `:8090`. The endpoint is `/mcp`
(and `/`); through the fleet's Agent Router it is
`/api/mcp/payment-provider-simulator`. `GET /healthz` is the probe. Money never
moves and only tokens travel: no tool takes or returns a card number.

Every tool declares its authority in `_meta` under `com.warehouse/authority`.
The full registry, schemas included, is pinned in
`internal/adapters/inbound/mcp/testdata/tool_registry.golden.json`.

| Tool | Authority | Arguments | Answer |
| --- | --- | --- | --- |
| `list_scenarios` | L1 | none | `tokenFormat`, `suffixRule` and one entry per scenario of the vocabulary: `name`, `outcome` (`hold`, `declined`, `timeout`), `description`, `exampleToken`, and `holdValiditySeconds` or `declineCode` where they apply. Read from `internal/domain/providertoken`; nothing is restated here. |
| `explain_payment` | L1 | `authorizationId` (`hold_...`) | status, scenario, reference, currency, `heldMinor`, `capturedMinor`, `refundedMinor`, `remainingMinor`, `refundableMinor`, `createdAt`, `expiresAt`, `supersededBy` and a `timeline` in order: `HOLD_PLACED`, each `CAPTURE` and `REFUND`, then `REAUTHORIZED` when a reauthorization replaced the hold; `notes` say what the state means. Unknown id: `not-found`. |
| `mint_test_token` | L3 | `scenario`, optional `suffix`, `idempotencyKey` | `token` (`tok_<scenario>` or `tok_<scenario>_<suffix>`), `scenario`, `suffix`, `outcome`, `replayed`. Unknown scenario or a suffix that could carry card data: `validation-failed`. |

## What a caller needs to know

- **The token is a pure function of its arguments.** The same scenario and
  suffix always give the same token, and the token always behaves the way
  `list_scenarios` says. A suffix is at most 32 characters of `a-z`, `0-9` and
  `-`, with no more than 12 digits.
- **`mint_test_token` is an L3 write.** It adds one idempotency record and
  nothing else. The `idempotencyKey` follows the REST `Idempotency-Key` rules
  and shares its key space: the same key and arguments return the first token
  with `replayed: true`; the same key with other arguments is
  `idempotency-key-reused`.
- **`explain_payment` reads the hold as REST does** and cannot write: it reads
  through a read-only database pool. A void and a reduction are not recorded as
  steps (the hold keeps only what it covers now, `heldMinor`, and its status),
  so the timeline shows none; the notes say so.
- Errors are tool errors of the form `<slug>: <detail>`, with the slugs of the
  REST problem types (`not-found`, `validation-failed`,
  `idempotency-key-required`, `idempotency-key-invalid`,
  `idempotency-key-reused`); anything unexpected is a generic `internal-error`.
- Authorizing, capturing, voiding, reducing, reauthorizing and refunding stay on
  REST; the surface does not touch a hold.
