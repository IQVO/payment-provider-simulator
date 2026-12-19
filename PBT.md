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
| `TestAuthorizationModelProp` | `internal/domain/providerauth` | TestAuthorizationModelProp: random capture / refund / void / reduce / reauthorize / time passing against a naive model: every command succeeds or fails exactly as the model says (with the right error class), a refusal never change |
| `TestAuthorizeRefusesProp` | `internal/domain/providerauth` | TestAuthorizeRefusesProp: Authorize accepts exactly a hold-placing scenario, a non-empty id and reference, a three-letter upper-case currency and a positive amount; whatever else is refused with a validation or illegal transition  |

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
