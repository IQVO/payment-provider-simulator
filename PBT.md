# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each).

## Fuzz targets (Go native fuzzing)

| Target | Package | Contract |
|---|---|---|
| `FuzzDecode` | `internal/adapters/kafka/cloudevents` | FuzzDecode: Decode never panics on any bytes; it either returns a CloudEvents 1.0 event with the mandatory attributes (id, source, type) or an error wrapping ErrNotCloudEvent (the deterministic, never-retried class). |
| `FuzzValidateHoldID` | `internal/adapters/inbound/mcp` | FuzzValidateHoldID: any string is either accepted as "hold_" plus letters, digits, '-' or '_' within 64 bytes, or refused with a validation error; it never panics, so nothing but a plain hold id reaches the repository. |
| `FuzzMintTestTokenArgs` | `internal/adapters/inbound/mcp` | FuzzMintTestTokenArgs: whatever arguments a model sends to mint_test_token, the tool never panics and never answers an untyped "internal-error": it either refuses with a typed, slugged error or mints tok_<scenario>[_<suffix>] that |
| `FuzzDecodeJSONAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/http` | FuzzDecodeJSONAcceptsOnlyOneJSONValue: any request body either decodes or is rejected; an accepted body is exactly one JSON value (trailing data, including a stray closing bracket, is never accepted). |
| `FuzzContainsNULAgreesWithJSONStrings` | `internal/adapters/inbound/http` | FuzzContainsNULAgreesWithJSONStrings: containsNUL never panics on any bytes, and for a JSON string it agrees with the string itself (raw NUL byte or the \u0000 escape found; an escaped backslash followed by "u0000" is not a NUL). |
| `FuzzScenarioOf` | `internal/domain/providertoken` | FuzzScenarioOf: ScenarioOf never panics on any string; it answers a known scenario or a validation error, and a token it accepts is exactly tok_<scenario> or tok_<scenario>_<anything>. |
| `FuzzValidateSuffix` | `internal/domain/providertoken` | FuzzValidateSuffix: an accepted suffix always yields a token that reads back as its scenario and is never a card number; ValidateSuffix never panics. |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestEnvelopeRoundTripProp` | `internal/adapters/kafka/cloudevents` | TestEnvelopeRoundTripProp: whatever a publisher builds with New, a consumer reads back with Decode: same id, subject, time, type, source, dataschema, data content type and payload; and New refuses an empty subject. |
| `TestIdempotencyKeyRuleProp` | `internal/adapters/inbound/mcp` | TestIdempotencyKeyRuleProp: the MCP idempotencyKey rule is the REST one: 1-128 printable ASCII characters; empty is the "required" refusal, anything else broken is errKeyInvalid. |
| `TestIdempotencyKeyShapeProp` | `internal/adapters/inbound/http` | TestIdempotencyKeyShapeProp: 1..128 printable ASCII characters are valid; one longer than 128 or holding a control, DEL or non-ASCII character is not. (The empty key is the middleware's own "required" refusal, before validIdempote |
| `TestIdempotencyReplayProp` | `internal/application/usecases` | TestIdempotencyReplayProp: under any interleaving of authorize / capture / refund with colliding keys, a key whose first call succeeded answers the same request with the first answer byte for byte (marked Replayed), refuses a diff |
| `TestTokenRoundTripProp` | `internal/domain/providertoken` | TestTokenRoundTripProp: a token built by Issue for any valid suffix reads back as its scenario, and the scenario name parses back to itself. |
| `TestValidateSuffixProp` | `internal/domain/providertoken` | TestValidateSuffixProp: ValidateSuffix accepts exactly the empty string or at most 32 characters of a-z, 0-9 and '-' with at most 12 digits; every refusal is a validation error. |
| `TestCardNumbersAreNeverATokenProp` | `internal/domain/providertoken` | TestCardNumbersAreNeverATokenProp: a string of 13-19 digits (with spaces or dashes in between) is refused as a validation error, never read as a scenario. |
| `TestDelegationCheckProp` | `internal/domain/providertoken` | TestDelegationCheckProp: Check reports the first limit broken in the documented order (expiry, currency, amount) and nothing else, from independent arithmetic on the same inputs. |
| `TestAuthorizationModelProp` | `internal/domain/providerauth` | TestAuthorizationModelProp (wave 2, replaces the wave-1 model): capture / refund / void / reduce / reauthorize / bind-limit-token / time passing (including the exact expiry instant) over a whole reauthorization chain, legal and illegal; every command is accepted or refused exactly as an independent model predicts (`errors.Is`), a refusal changes no hold, getters, Snapshot and Restore(Snapshot) equal the model, no slice handed out aliases the hold. Coverage twin: `TestAuthorizationModelPropCoverage`. |
| `TestAuthorizeRefusesProp` | `internal/domain/providerauth` | TestAuthorizeRefusesProp: Authorize accepts exactly a hold-placing scenario, a non-empty id and reference, a three-letter upper-case currency and a positive amount; whatever else is refused with a validation or illegal transition error; an accepted hold equals the requested fields with the documented validity. |
| `TestServiceModelProp` | `internal/application/usecases` | TestServiceModelProp: every use case (mint with/without limits, authorize over every scenario, capture, refund, void, reduce, reauthorize) over the in-memory adapters with retries, reused, tweaked and missing Idempotency-Keys and time passing the replay window, the hold and the token expiries; answers, refusals, replay classes and every hold read back equal an independent model. Coverage twin: `TestServiceModelPropCoverage`. |
| `TestLimitsValidateProp` | `internal/domain/providertoken` | TestLimitsValidateProp: Limits.Validate agrees with a naive oracle of the documented rule on and around every bound (lifetime -1/0/1/31 d-1 s/31 d/31 d+1 s, ceiling -1/0/1, currency shapes). |
| `TestNewDelegationProp` | `internal/domain/providertoken` | TestNewDelegationProp: a delegation keeps token and limits, is dated at the mint and expires exactly ExpiresInSeconds later (never for 0); non-hold scenarios and invalid limits are refused. |

## Not covered, and why

- There is no inbound Kafka consumer in this service (only the CloudEvents envelope package and outbound publishers), so no consumer fuzz target; the envelope decoder a consumer would use is fuzzed (`FuzzDecode`).
- `decodeStrict` does not exist here (only `decodeJSON`); the A2A surface does not exist; the MCP tools are fuzzed at their argument handlers (`mint_test_token` end to end over the in-memory use case, hold-id and idempotency-key validators), not through the SDK's JSON-schema layer.
- Postgres-backed behaviour: integration tests (testcontainers) cover it; the properties run on the in-memory doubles.

## Findings

- dec.More() fix: decodeJSON accepted a stray closing bracket after the body (`{}}`); the second token must now be EOF (`{}}` and `{}]` are seeds of `FuzzDecodeJSONAcceptsOnlyOneJSONValue`).

## Observations (documented behaviour, not changed)

- The REST `validIdempotencyKey` accepts the empty key: the middleware answers `idempotency-key-required` before asking it, so emptiness is not asserted there. The MCP twin (`validateIdempotencyKey`) refuses empty with the use case's own required error; both are covered.
- `validCurrency` is duplicated in `providerauth` and `providertoken` (same rule, identical behaviour); the model test pins the `providerauth` copy, the limits tests the `providertoken` one.
- Only FINAL/OUTCOME refusals are stored under an idempotency key; a RETRYABLE one releases it. `TestIdempotencyReplayProp` therefore asserts replay and reuse only for keys whose first call succeeded.

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.

## Model-based coverage

Wave 2 (fleet rule sections 1-2). Every domain package and the main use-case layer, classified:

| Package | Class | Why | Test |
|---|---|---|---|
| `internal/domain/providerauth` | A | ProviderAuthorization aggregate: Authorize, Capture, Refund, Void, Reduce, Reauthorize, BindLimitToken, Snapshot/Restore | `TestAuthorizationModelProp` + `TestAuthorizationModelPropCoverage` (upgraded) |
| `internal/domain/providertoken` | B (+D) | token vocabulary (pure functions), `Limits` and `Delegation` value objects: no command changes state, a `Delegation` is an immutable record | wave-1 round trip / suffix / card-number / Check properties and `FuzzScenarioOf`, `FuzzValidateSuffix`; new `TestLimitsValidateProp` (reference oracle on every bound), `TestNewDelegationProp`, `TestScenarioDescriptionsNameTheValidity` |
| `internal/domain/shared` | E | two error constructors wrapping the two sentinels; `errors_test.go` pins the wrapping and gremlins finds no mutant | none needed |
| `internal/application/usecases` | application model | the use cases over the in-memory adapters | `TestServiceModelProp` + `TestServiceModelPropCoverage` (new); wave-1 `TestIdempotencyReplayProp` kept |

There is no class C package: the service has no projection and no inbound consumer.

**`TestAuthorizationModelProp` (upgraded).** The wave-1 model compared four counters only. The new model keeps every
observable field of every hold of a reauthorization chain (id, scenario, reference, currency, held / captured /
refunded, status, expiry and creation instants, superseded-by, the movement list with ids and instants, the limit
token) with the validities written as literals (7 days, 5 minutes). One action per command, all of them also
sent to superseded and closed holds (illegal commands), `bind`, `tick`, `tickToExpiry` (1 ns before, at and after
the expiry) and an `advance` that runs the next legal capture/refund, so steps are spent on holds with money on
them. After every command every hold's getters equal the model (a refusal changes nothing); the invariant action
also compares `Snapshot()` and `Restore(Snapshot())` with the model, checks the bounds and the status/remaining
agreement, and writes into every slice handed out (`Movements()`, `Snapshot().Movements`, the snapshot given to
`Restore`) to prove none aliases the hold. The coverage twin requires every action, every accepted and refused
outcome (illegal, expired, invalid, over, raise) and the states CAPTURED, VOIDED, SUPERSEDED and an expired
AUTHORIZED hold; holds close after a few commands, so it pools three `rapid.Check` runs (0 misses in 300 runs).

**`TestServiceModelProp` (new).** This service publishes no CloudEvents (no outbox and no Kafka producer in the use
cases), so there is no event type/subject/count to check: "no second event" is checked as "no second write". After
every request every hold read back through `GetAuthorization` equals the model, and the idempotency store holds a
record for exactly the keys the model stored (`memory.Store.Held`). The rig uses `memory.NewStoreClock`, so the 24 h
replay window moves with the test clock, and the production catalogue `inboundhttp.NewRefusals()`, so replay classes
are the real ones (the model has its own table: every refusal FINAL except over-refund, RETRYABLE). The model
predicts, per request: refusals before the key is claimed (unknown token, card number, the timeout scenario, a bad
suffix or limits), the missing key, the replay of a live key (same answer marked Replayed, or the stored FINAL
refusal as a PROBLEM answer with the first detail), the reuse conflict (including `tweak`, which changes exactly one
authorize input under the same key), an expired key re-executing, the token-limit declines in the documented order
(expiry, currency, amount; authorize, reauthorize and capture only), and the hold rules. Server-minted ids (holds,
movements, token suffixes) are asserted fresh, never modelled as a counter. The coverage twin requires ~40 outcomes
(every answer kind replayed, every limit decline, every stored and released refusal) and pools three runs (0 misses in
300 runs).

Hand mutations (`go test -overlay`, worktree untouched; 27 mutants, all KILLED): the capture expiry boundary,
over-refund boundary, Reduce without settle, Reauthorize dropping the limit token / the illegal-state guard /
the superseded-by id, Void keeping the hold, settle's `> 0`, aliasing in Restore and Movements, a no-op
BindLimitToken; in the use cases: no Replayed mark, FINAL refusals not stored, reuse read as replay, limits
enforced on refund/void/reduce, the limit token not bound, a token re-minted with other limits or without them,
the movement currency, the reauthorized hold not saved, the done answer without id, the reference missing from the
authorize fingerprint; in providertoken: both lifetime bounds, the ceiling-needs-currency guard, a zero lifetime
that expires, the whole-days validity text.

### Wave-2 findings

- The mutation gate was dead: `.gremlins.yaml` had quoted thresholds (`"95"`, `"80"`), which gremlins reads as 0.
  They are plain numbers now (same values). Measured before this change, `providertoken` sat below them (efficacy
  90.74%, mutator coverage 72.00%); see MUTATION.md.
- No production bug was found.

### Wave-2 observations (documented behaviour, not changed)

- Reauthorize accepts an AUTHORIZED hold after its expiry (only Capture checks the expiry); the use-case comment
  says "before it expires", the README and OpenAPI say nothing. Both models pin today's behaviour. OPEN DECISION
  for the owner: should reauthorizing an expired hold be refused (`hold-expired`)?
- A refund works in every state, superseded and voided holds included (documented on `Refund`).
- The domain accepts any movement id (empty or repeated); ids come from the generator, so only the use-case model
  asserts freshness.
- Authorize mints the hold id before the token-limit check, so a TOKEN_LIMIT_EXCEEDED decline consumes an id.
