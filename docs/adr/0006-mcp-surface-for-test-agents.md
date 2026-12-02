# ADR 0006: An MCP surface for test agents

- Status: Accepted (2026-12-02). Amends the charter line "No MCP, no A2A" of `CLAUDE.md` for MCP only; "no A2A" stands. Plan item PS-M1 of the agentic-gap plan (section 4.5).

## Context

`payment-provider-simulator` stands in for an external payment provider. Real providers hand agents operator and sandbox tools, not agent cards: Stripe, PayPal, Adyen and Checkout.com each ship an MCP server for developers and test agents, and Checkout.com's is a read-and-investigate server (payment search, payment details, payment actions). The simulator's callers are the same kind of consumer: developers and test agents that need to know which token makes which outcome, to mint a token for a scenario, and to understand what happened to one authorization.

Until now all of that went through REST and the README. Three things were awkward for an agent:

1. **The scenario vocabulary** (`approve`, `decline`, `timeout`, `expire-early`) lived in prose, in `apis/openapi.yaml` and in `internal/domain/providertoken`; an agent had to read documents to learn a table the domain already owns.
2. **Explaining a payment** meant `GET /authorizations/{id}` and reading the hold, its movements and its state by hand.
3. **Getting a token** meant `POST /tokens`, whose suffix is random (`tok_<scenario>_<12 hex>`): a test cannot name its own token.

The charter forbade MCP ("No MCP, no A2A") because the simulator is a supporting repository, not a bounded context with an agent audience. That reason no longer holds for a test double whose users are agents. The fleet already has the pattern: an additive inbound MCP adapter over the same use cases, Streamable HTTP, stateless, unauthenticated (`.claude/rules/fleet/no-auth-and-mcp.md`), tool authority declared as L1 to L4 (`.claude/rules/fleet/agent-authority.md`).

Alternatives weighed and rejected:

- **An A2A agent.** Real providers give agents tools, not agent cards, and nothing here needs delegation: every answer is a lookup or a pure function. The fleet rule (at most two goal-shaped skills, a write skill only where MCP has that exact write) would have produced a skill that restates the tools. No A2A.
- **A generic "call the REST API" tool** (the Stripe and Square shape). It would hand an agent every POST, including capture, void and refund, behind a single tool name; the authority level could not be declared per operation. The surface stays three curated tools.
- **Arming a scenario as hidden state** for the next request (the PayPal `Mock-Response` header). It breaks the repository's third rule: outcomes are deterministic per token, never per hidden state. The scenario is named by the token and nothing else.
- **A new REST endpoint for a caller-named token.** `apis/openapi.yaml` is customer-payments' contract (charter rule 9); an additive route still obliges a paired change on the other side. The caller-named suffix is reachable through MCP only.

## Decision

A second deployable, `cmd/mcp` (`MCP_ADDR`, default `:8090`), serves an inbound adapter `internal/adapters/inbound/mcp` over Streamable HTTP, stateless (no `Mcp-Session-Id`; it answers the 2026-07-28 per-request handshake and legacy `initialize`). No stdio, no SSE endpoint of its own, no authentication of any kind. `apis/openapi.yaml` does not change.

| Tool | Authority (`com.warehouse/authority`) | What it does | Use case |
| --- | --- | --- | --- |
| `list_scenarios` | L1 | The scenario vocabulary: per scenario its outcome (`hold`, `declined`, `timeout`), what it does, an example token, the hold validity or the decline code; the token format and the suffix rule. | none: it reads `providertoken.All()`, `Scenario.Outcome()` and `Scenario.Description()`; the table is written once, in the domain |
| `explain_payment` | L1 | One authorization: status, scenario, what it covers now, captured, refunded, remaining and refundable amounts, and the timeline in order (hold placed, each capture and refund, the reauthorization that superseded it), with notes in words. Unknown id is `not-found`. | `GetAuthorization` (the use case behind `GET /authorizations/{id}`) |
| `mint_test_token` | L3 | A token `tok_<scenario>[_<suffix>]` for a scenario and an optional caller-chosen suffix. Unknown scenario is `validation-failed`. Needs an `idempotencyKey`. | `IssueToken` (the use case behind `POST /tokens`) |

**Determinism.** `mint_test_token` builds the token with the same domain constructor as the tokens endpoint, `providertoken.Issue`. `IssueTokenInput` gains an optional `Suffix`: nil is the REST path (a unique tail from the ID generator, unchanged); non-nil is used verbatim, so the MCP token is a pure function of `(scenario, suffix)` and `cmd/mcp` wires no ID generator at all (a test runs the mint with a nil generator). A suffix is validated by the domain (`providertoken.ValidateSuffix`): at most 32 characters of `a-z`, `0-9` and `-`, and no more than 12 digits in total, so a suffix can never carry a card number.

**Idempotency.** The L3 tool runs under the REST semantics, not beside them: the same `Once` engine, the same global key space as REST (a key claimed through MCP is a key claimed for REST), the same 1-128 printable ASCII rule. The same key and arguments return the first token with `replayed: true`; the same key with other arguments is `idempotency-key-reused`; a refused request (unknown scenario, bad suffix) is refused before the claim and leaves the key free. Because the token is deterministic, the stored answer and a recomputation agree.

**Read-only reads.** `cmd/mcp` holds two pools. The L1 tools read through `postgres.NewReadOnlyPool`, whose sessions default to `READ ONLY` transactions (`default_transaction_read_only = on`), so Postgres itself refuses a write on that path (SQLSTATE `25006`, pinned by an integration test). The L3 tool reaches the unit of work and the idempotency store only: no authorization repository, so it cannot touch a hold. The binary never runs the idempotency purge (`cmd/api` owns it) and never dials Kafka (ADR 0002 A16).

**No card data.** Only tokens travel (charter rule 4). `explain_payment` accepts only an id with the `hold_` prefix, so a card number is refused before any lookup and never echoed; the mint refuses a suffix that could hold a PAN; `TestMCPSurfaceCarriesNoCardData` scans the golden tool registry and the adapter's struct fields and fails on any card-data property name (PAN, card number, security code, expiry, cardholder, track).

**Attribution.** The fleet rule stamps `initiated_by` into the domain event an agent write produces. This service has no domain events (ADR 0002 A16) and the mint changes only an idempotency record, so there is nothing to stamp; the L3 level documents the gating the caller applies (a person approves the call).

**Governance.** The registry is pinned by a golden file (`internal/adapters/inbound/mcp/testdata/tool_registry.golden.json`: names, descriptions, annotations, authority `_meta`, input and output schemas), the tool budget is three, read tools are annotated read-only and the write is not, and the source of the adapter may not reference a write seam outside `tools_mint.go`. `TestMCPAdapterDependencyRule` keeps the adapter additive (it depends on application and domain only; nothing depends on it).

**Chart.** The `mcp` component (Deployment, Service, HTTPRoute) is off by default and needs the database only. Its route attaches to the Agent Router (Envoy Gateway) through `mcp.route.parentRefs` (the `_platform.yaml` anchor), carries no `konghq.com` annotation, never falls back to `gatewayApi.parentRefs`, and sets `timeouts.request: "0s"` so Streamable HTTP responses are not cut at Envoy's 15 s default. The image already builds every `cmd/*`; the chart runs `/app/mcp`.

## What the surface does not show

`explain_payment` reads the hold as the use case returns it. The aggregate records captures and refunds as movements, a reauthorization as `SUPERSEDED` plus the id of its successor, and nothing for a **reduction** or a **void**: they leave only a lowered held amount and the status. The timeline therefore has no reduction step and no original amount, and says so in its notes rather than inventing one. Recording them would change the aggregate and the schema; it is not part of an adapter and is left to a later decision.

## Consequences

- Test agents can learn the vocabulary, name their own deterministic tokens and explain a payment without reading documents. REST is unchanged in behaviour and in contract.
- The domain gains `Scenario.Outcome`, `Scenario.Description` and `ValidateSuffix`; the application's `IssueTokenInput` gains an optional field. Both are additive; REST passes no suffix.
- A new image entry point, a new chart component and a new port: operators turn the component on in `warehouse-infra` (`mcp.enabled`, `mcp.route.enabled`), where the Agent Router parentRefs already come from the platform anchor.
- The Kong RED metrics and 5xx alerts do not cover the MCP route (it is on Envoy); the binary exports its own spans and the request-duration histogram.
- Out of scope, a later change: delegated test tokens with limits, and the scenarios `insufficient-funds` and `authentication-denied` (plan items PS-F1 and PS-F2). They change the domain and the contract with customer-payments and get their own ADR.
