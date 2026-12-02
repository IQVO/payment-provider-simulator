# ADR 0007: Delegated test tokens with limits, and two more deterministic scenarios

- Status: Accepted (2026-12-02). Plan items PS-F1 and PS-F2 of the agentic-gap plan (section 4.5). Extends the scenario vocabulary of `CLAUDE.md` rule 3 and ADR 0004; keeps ADR 0005 (replay classes) and ADR 0006 (MCP surface) as they are.

## Context

Real providers give test agents two things this simulator lacked.

1. **A delegated credential with limits.** Stripe's shared payment token carries `usage_limits` (`currency`, `max_amount`, `expires_at`); a test helper mints one without an agent, and a payment with it must stay inside them. ACP's delegated-payment token is the same idea (an allowance with a maximum amount, a currency and an expiry). The simulator's token was only a scenario name: a test could not ask "what happens when a delegated payment goes above its allowance, in another currency or after it lapsed?".
2. **More named declines.** Stripe's test cards map to generic decline, insufficient funds and authentication outcomes. The simulator had one decline (`CARD_DECLINED`).

Two rules of the repository bound the design: outcomes are deterministic per token and never random (rule 3), and `apis/openapi.yaml` is customer-payments' contract, so a change must be additive and optional, contract first (rule 9).

## Decision

### PS-F2: two scenarios

| Scenario | Token | Answer |
| --- | --- | --- |
| `insufficient-funds` | `tok_insufficient-funds[_<suffix>]` | `402 payment-declined`, `code: INSUFFICIENT_FUNDS`, final, no hold |
| `authentication-denied` | `tok_authentication-denied[_<suffix>]` | `402 payment-declined`, `code: AUTHENTICATION_DENIED`, final, no hold |

They are `decline` with another code: the scenario's outcome is `declined`, `Scenario.DeclineCode()` is the one place that names the code, the authorize use case answers `Kind: DECLINED` with it, and like `decline` it only checks that `amountMinor` is positive. `providertoken.All()` lists them, so `list_scenarios` (MCP) and the OpenAPI vocabulary follow from the domain table; `list_scenarios` now shows each declining scenario's own `declineCode`. A new slug is NOT introduced: the decline codes are values of the extension member `code` of the existing `payment-declined` problem.

### PS-F1: the delegated test token

**The token string stays a pure function of `(scenario, suffix)`.** Limits are not encoded in it and nothing is "armed" as hidden state for the next request (the PayPal `Mock-Response` header style stays rejected, ADR 0006). They are supplied when the token is minted and persisted under the token.

**Where they are supplied.**

- REST: `POST /tokens` gets an OPTIONAL member `limits` (`currency`, `maxAmountMinor`, `expiresInSeconds`); the 201 answer gets an OPTIONAL `limits` member, present only when the token has limits (`currency`, `maxAmountMinor`, `expiresInSeconds`, `expiresAt`).
- MCP: `mint_test_token` gets the same optional `limits` argument and echoes the same member (L3 as before).
- Both reach the same `IssueToken` use case.

**What they mean.** Each member is optional; at least one is set; `maxAmountMinor` needs `currency` (minor units mean nothing without it).

| Limit | Meaning |
| --- | --- |
| `currency` | ISO 4217, three upper-case letters. The only currency the token may be used in. |
| `maxAmountMinor` | Positive integer, minor units. The largest amount ONE authorization, reauthorization or capture may ask. It is a per-request ceiling, not a cumulative budget: the sum of several captures is bounded by the hold, as before. |
| `expiresInSeconds` | 1 to 2 678 400 (31 days). The token is usable for this long after its first mint. |

Limits are valid only for scenarios that place a hold (`approve`, `expire-early`); on a declining or timeout scenario they would never be reached, so they are refused with `422 validation-failed` (also for empty or malformed limits and an unknown member, which is `400 malformed-request`). Refusals are decided before the Idempotency-Key is claimed.

**How limits are keyed (token id).** The key is the token id, the complete token string (`tok_approve_lim`), in a new table `token_limits` (migration `0003`): `token` (primary key), `currency`, `max_amount_minor`, `expires_in_seconds`, `minted_at`, `expires_at`. A token minted without limits has NO row, which is what "absence of limits is today's behaviour" means in storage: a bare `tok_approve` that nobody minted is unlimited. A hold placed with a limited token records the token id in the new nullable column `provider_authorizations.limit_token`, so that capture and reauthorization find the limits without the token in their request; a reauthorization copies it to the new hold. Both changes are additive and have a down migration.

**The first mint fixes the limits.** `token_limits` is written with an insert that does nothing when the token already has a row and returns the row that is there, so concurrent first mints agree on one winner. Then:

- the same limits again (another Idempotency-Key, or the same suffix over MCP) return the same token with the FIRST `expiresAt`, never a later one;
- other limits for that token, or minting it with no limits at all, are refused with `422 validation-failed` ("a token's limits are fixed by its first mint"). The refusal is FINAL and stored under its key; nothing in `token_limits` changes. A caller who needs other limits picks another suffix. REST's suffix is random, so this only happens over MCP.

**When limits are checked.** Time is read from the use case clock. The check order inside one request is expiry, then currency, then amount, and the first limit broken is the one named.

| Operation | Checked | Against |
| --- | --- | --- |
| authorize | yes, after the scenario outcome and after the request is validated, before any hold is saved | the request's amount and currency |
| reauthorize | yes, before any hold rule | the requested amount, the hold's currency |
| capture | yes, before any hold rule (`illegal-transition`, `hold-expired`, `over-capture`) | the captured amount, the hold's currency |
| void, reduce, refund | never | they release or return money; limiting them would trap it |
| explain_payment (read) | not checked, shown | the limits of the hold's token, in `tokenLimits` and a note, with the expiry instant (the read has no verdict at "now") |

A capture is checked before the hold rules on purpose: a token limited to 5000 minor units refuses a capture of 5001 as `TOKEN_LIMIT_EXCEEDED`, whether or not the hold itself would also have refused it (`over-capture`). A capture of an amount inside the limits that exceeds the hold is still `409 over-capture`.

**The refusal.** `402 payment-declined`, extension member `code: TOKEN_LIMIT_EXCEEDED`, final (like every decline), no hold placed or changed and nothing captured. The problem `detail` names the offending limit and the numbers: for example `the payment method token breaks its limit maxAmountMinor: it is limited to 5000 minor units, the request asks for 5001`, with `currency` or `expiresAt` in place of `maxAmountMinor` for the other two. No new slug.

**Replay with the Idempotency-Key middleware** (the keyed-run engine `Once`, ADR 0004/0005):

- The check runs INSIDE the keyed effect. A refusal is an `Answer` of kind `DECLINED` with its detail, stored under the key like every 402, so the retry replays it byte for byte with `Idempotency-Replayed: true`; `payment-declined` stays class FINAL (ADR 0005): the limits of a token never change after the first mint and its expiry only moves toward more refusal, so a refused request can never later be accepted.
- A replay returns the stored first answer and does NOT consult the clock again: an authorization accepted at 09:00 on a token that expires at 09:01 replays as accepted at 09:30 under the same key. A NEW key at 09:30 is checked against 09:30 and refused. Past the 24 h key retention (ADR 0005 addendum) the key is free and the request re-executes, now checked afresh.
- The fingerprint of a token request without limits is unchanged; with limits it adds the limits, so the same key with other limits is `409 idempotency-key-reused`.
- A refusal does not claim anything else: no hold id is persisted (the id generator is drawn, the aggregate is dropped).

**Determinism.** For a given token the outcome is still a pure function of the token, its recorded limits, the request and the clock, and the one time-dependent limit is declared when the token is minted, the same way a hold's validity already makes `hold-expired` time-dependent. Nothing is random, nothing is armed by a side call.

### Contract with customer-payments (rule 9)

`apis/openapi.yaml` changes only additively:

- `POST /tokens`: new optional request member `limits`; new optional response member `limits`; two more values of the `Scenario` enum.
- `POST /authorizations/{id}/captures` and `/reauthorizations`: a documented `402` (`payment-declined`, code `TOKEN_LIMIT_EXCEEDED`), answered only for a hold of a token minted with limits. The status 402 on `/authorizations` exists already.
- `Problem.code` documents the four codes `CARD_DECLINED`, `INSUFFICIENT_FUNDS`, `AUTHENTICATION_DENIED`, `TOKEN_LIMIT_EXCEEDED`. No status code and no slug of any existing answer changes.

`oasdiff breaking --fail-on ERR` against the previous spec reports 0 errors and 4 warnings, all `response-property-enum-value-added` (the `Scenario` enum of `POST /tokens` and `GET /authorizations/{id}`), which the fleet gate downgrades to a warning on purpose. customer-payments' ACL passes the `code` of a 402 through without a table (`internal/adapters/outbound/paymentprovider/client.go:179-185`), so it needs no change to keep working; the notes of what it should do with the three new codes are in the PR description.

## Alternatives considered

- **Encode the limits in the token string** (`tok_approve_max5000-brl`). Pure and storage-free, but an expiry relative to the mint cannot live in a string without a clock, the suffix rule (at most 32 characters, no card-sized digit runs) would have to grow, and the token would stop being the opaque PSP token the ACL treats it as. Rejected.
- **A cumulative budget** (a running total of captures per token, as Stripe's `max_amount`). It needs mutable per-token state updated by every capture and refund, and decides outcomes by history rather than by token and request. A per-request ceiling covers the test the plan asks for (a capture above the allowance is refused) without it. Left as a later decision.
- **A new problem slug `limit-exceeded`** (the plan's wording). A new slug is a new branch in the ACL; a new `code` under `payment-declined` is already in the ACL's pass-through path and keeps the status and slug of a decline. Chosen: code, no slug.
- **Limits per request** (a header or body field on authorize). That is the hidden-state style ADR 0006 rejected; the limits belong to the credential, not to the call.
- **Enforcing limits on refund, void and reduce.** Refusing to release money would leave a test unable to clean up; they stay unchecked.

## Consequences

- A test author can say "a token limited to 50.00 BRL for ten minutes" and get a deterministic `TOKEN_LIMIT_EXCEEDED` for a capture of 50.01, an authorization in EUR, or any request after ten minutes (move the clock, or wait).
- The domain gains `Scenario.DeclineCode`, `Limits`, `Delegation` and `LimitExceeded` (`internal/domain/providertoken/limits.go`); the aggregate gains an optional `LimitToken`; the application gains the port `TokenLimitRepository` and the optional `Limits` of `IssueTokenInput`; the Postgres adapter gains `token_limits` and `limit_token`. `cmd/mcp`'s mint now holds the token-limits repository and the clock (it still has no authorization repository and no ID generator); its L1 reads use the read-only pool for the limits too.
- The golden registry of the MCP surface changes (the optional `limits` input, the `limits` output, `tokenLimits` of `explain_payment`); the tool budget stays three.
- customer-payments should map the three new codes in its own docs, tests and fake; see the PR description for the exact list.
- Known gap: a limited token can be used by anyone who knows its string (there is no secret, as with every token here), and a bare `tok_approve_x` nobody minted is unlimited.
