# payment-provider-simulator

[![CI](https://github.com/IQVO/payment-provider-simulator/actions/workflows/ci.yml/badge.svg?branch=develop)](https://github.com/IQVO/payment-provider-simulator/actions/workflows/ci.yml?query=branch%3Adevelop) [![coverage gate](https://img.shields.io/badge/coverage%20gate-90%25-brightgreen)](https://github.com/IQVO/payment-provider-simulator/blob/develop/Makefile) [![Go](https://img.shields.io/badge/go-1.27.3-00ADD8?logo=go&logoColor=white)](https://github.com/IQVO/payment-provider-simulator/blob/develop/go.mod) [![release](https://img.shields.io/github/v/release/IQVO/payment-provider-simulator?sort=semver)](https://github.com/IQVO/payment-provider-simulator/releases) [![docs](https://img.shields.io/badge/docs-iqvo.github.io-blue)](https://iqvo.github.io/payment-provider-simulator/) [![license](https://img.shields.io/badge/license-MIT-blue)](https://github.com/IQVO/payment-provider-simulator/blob/develop/LICENSE)

Storefront (e-commerce) domain of the retail-network organisation, bounded context **Payment Provider Simulator** (Generic, storefront tier).

Go stand-in for the external payment provider (own Postgres): tokenize (hosted-fields stand-in), authorize, capture, void, refund, re-authorize and reduce (partial release) with deterministic outcomes per test token. The HTTP contract is the one customer-payments documents in its ADR 0002 assumption A12; swapping the simulator for a real PSP changes nothing in the storefront (only `PAYMENT_PROVIDER_URL`).

It owns the provider-side `ProviderToken` and `ProviderAuthorization` (hold, captures, refunds) test world. It does **not** own storefront money movement — customer-payments owns that and calls this service over HTTP — and it speaks to no other context: it publishes and consumes **no** events ([ADR 0002](docs/adr/0002-payment-provider-simulator-assumptions.md) A16), so there is no Kafka dependency at runtime.

The design lives in [warehouse-docs](https://iqvo.github.io/warehouse-docs/storefront) `storefront/model/model.yaml`; the assumptions made while building are in `docs/adr/0002-payment-provider-simulator-assumptions.md`; the contract is `apis/openapi.yaml`.

Runtime: Go, hexagonal (domain `providerauth` / `providertoken`, application ports and use cases, chi HTTP, Postgres adapter with embedded migrations), real PostgreSQL only (`DATABASE_URL` is mandatory).

## Disclaimer

This project is a domain-driven design study. It is not associated with, endorsed by or affiliated with any company, and it uses no company's code, data, logos or trademarks. All names, figures and examples are illustrative or synthetic.

## Documentation

The docs site is published at **<https://iqvo.github.io/payment-provider-simulator/>** (Docusaurus, source in [`docs/`](docs/), built on every PR by `docs.yml` and deployed to GitHub Pages from `main`):

| Area | Pages |
|---|---|
| Overview | [Introduction](https://iqvo.github.io/payment-provider-simulator/docs/overview/introduction), [Quickstart](https://iqvo.github.io/payment-provider-simulator/docs/overview/quickstart) |
| Operations | [Configuration](https://iqvo.github.io/payment-provider-simulator/docs/operations/configuration), [Runbook](https://iqvo.github.io/payment-provider-simulator/docs/operations/runbook), [Before the first release](https://iqvo.github.io/payment-provider-simulator/docs/operations/before-first-release) |
| Development | [Testing](https://iqvo.github.io/payment-provider-simulator/docs/development/testing) |
| Contracts & decisions | [API reference](https://iqvo.github.io/payment-provider-simulator/docs/api-reference) (generated from `apis/openapi.yaml`), [ADRs](https://iqvo.github.io/payment-provider-simulator/docs/adr) |

The REST reference under `docs/docs/api-reference/rest/` is generated: after changing `apis/openapi.yaml`, run `npm ci && npm run clean-api-docs && npm run gen-api-docs` in `docs/` and commit the result (the `docs-api-drift` CI job fails otherwise). The storefront-wide view lives on the warehouse-docs pages: [Overview](https://iqvo.github.io/warehouse-docs/storefront), [Edge and supporting components](https://iqvo.github.io/warehouse-docs/storefront/components), [customer-payments context](https://iqvo.github.io/warehouse-docs/storefront/contexts/customer-payments) (the ACL port this contract implements).

## Architecture

Hexagonal / ports & adapters. Dependencies point inward only:

```
cmd/api/                     composition root: the provider REST API on real Postgres
cmd/mcp/                     composition root: the MCP server for test agents (ADR 0006)
internal/
  domain/                    providerauth, providertoken, shared — pure business logic
  application/
    ports/                   OUT interfaces only (repos, Clock)
    usecases/                one struct per use case
    idempotency/             the Idempotency-Key machinery
    views/                   the read models
  adapters/
    inbound/http/            chi handlers, problem+json mapping, idempotency middleware,
                             the OTel request-duration middleware
    httpobs/      the request log line
    outbound/postgres/       pgxpool repos, embedded golang-migrate
    outbound/telemetry/      OTel wiring (traces, metrics, the slog bridge)
    outbound/clock/ ids/     wall clock, id source
    outbound/memory/         test doubles only, never linked into cmd/** (fitness-tested)
    outbound/kafka/          the fleet harness' outbox writer; nothing is published
    outbound/repocontract/   the repository contract tests
  architecture/              the fitness tests below
apis/                        openapi.yaml (REST) + asyncapi.yaml (deliberately empty)
docs/adr/                    4 ADRs
docs/                        the Docusaurus site (pages in docs/docs/)
features/                    godog scenarios (tokens_and_authorizations, holds, expiry)
charts/payment-provider-simulator/   the Helm chart
```

The layering is an executable test, not a convention: `internal/architecture/architecture_test.go` (`TestHexagonalArchitecture`) fails the build if the domain ever imports an outer layer or an adapter reaches sideways into a sibling. The same package pins the event-catalogue and Kafka writer rules the fleet harness shares (`catalogue_fitness_test.go`, `events_fitness_test.go`, `kafka_*_fitness_test.go`) and that no in-memory adapter reaches a binary.

## Integration

The simulator is deliberately silent: `apis/asyncapi.yaml` declares `channels: {}` and `operations: {}` — it publishes no events and consumes none ([ADR 0002](docs/adr/0002-payment-provider-simulator-assumptions.md) A16). Its only integration surface is the HTTP contract below, called by customer-payments' Anti-Corruption Layer at `PAYMENT_PROVIDER_URL`.

## Running it

```sh
DATABASE_URL="postgres://user:pass@localhost:5432/payment_provider?sslmode=disable" go run ./cmd/api
# migrations run at boot; REST on :8080; /readyz gates on a Postgres ping + drain gate
```

### Configuration

`cmd/api`:

| Env var | Default | Meaning |
|---|---|---|
| `HTTP_ADDR` | `:8080` | Listen address |
| `DATABASE_URL` | **required** | Postgres DSN |
| `MIGRATIONS_DATABASE_URL` | `DATABASE_URL` | Direct DSN for the boot migrations |
| `PROVIDER_TIMEOUT_DELAY` | `1s` | Stall of a timeout-scenario authorization (max `2s`) |
| `SHUTDOWN_DRAIN_DELAY` | `5s` | Wait after `/readyz` flips to 503 on shutdown |
| `LOG_LEVEL` | `info` | Minimum log level |
| `OTEL_SERVICE_NAME` | `payment-provider-simulator` | `service.name` of spans and metrics |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | telemetry default | Collector OTLP/gRPC endpoint; export never blocks |
| `SERVICE_VERSION` | `dev` | `service.version` |
| `ENVIRONMENT` | `local` | `deployment.environment.name` |

`cmd/mcp` (the MCP server, [ADR 0006](docs/adr/0006-mcp-surface-for-test-agents.md)): `DATABASE_URL` (**required**), `MIGRATIONS_DATABASE_URL`, `MCP_ADDR` (`:8090`), `LOG_LEVEL`, `OTEL_SERVICE_NAME` (`payment-provider-simulator-mcp`), `OTEL_EXPORTER_OTLP_ENDPOINT`, `SERVICE_VERSION`, `ENVIRONMENT`.

## MCP for test agents

`cmd/mcp` serves three tools over Streamable HTTP (stateless, unauthenticated) on `:8090` at `/mcp`: `list_scenarios` (L1: the scenario vocabulary, read from the domain), `explain_payment` (L1: one authorization, its hold, captures, refunds and remaining amount in order; read through a read-only database pool) and `mint_test_token` (L3: `tok_<scenario>[_<suffix>]` for a scenario and an optional suffix, deterministic, under an `idempotencyKey`). Only tokens travel, never card data. Details: [docs/docs/mcp/tools.md](docs/docs/mcp/tools.md). There is no A2A agent.

## Observability

[ADR 0003](docs/adr/0003-fleet-observability-standard.md) adopted the fleet standard: OTLP traces and metrics (`OTEL_SERVICE_NAME` `payment-provider-simulator`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `SERVICE_VERSION`, `ENVIRONMENT`, `LOG_LEVEL`); the `http.server.request.duration` histogram comes from the chi middleware; JSON logs on stdout are bridged to the trace context (`trace_id`/`span_id`) by the `slogotel` bridge. Export never blocks: without a Collector telemetry is dropped and the service still starts, serves and shuts down normally. The Helm chart's `otel.*` values render the env. [ADR 0008](docs/adr/0008-fleet-observability-standard-v2.md) adds the active-request metric, Postgres query spans and pool statistics, one span per MCP tool call, and leaves `/healthz` and `/readyz` out of all telemetry.

## API

Contract: [`apis/openapi.yaml`](apis/openapi.yaml). Every POST carries an `Idempotency-Key` (missing: `400 idempotency-key-required`); the key is global, so a replay of the same request returns the stored answer with `Idempotency-Replayed: true` and the same key with another method, path or body is `409 idempotency-key-reused` ([ADR 0004](docs/adr/0004-adopt-the-fleet-rest-api-guideline.md)). A refusal is stored and replayed only when it is final for the request ([ADR 0005](docs/adr/0005-every-problem-type-has-a-replay-class.md)): `validation-failed`, `not-found`, the decline and the one-way hold-state 409s (`over-capture`, `not-a-reduction`, `hold-expired`, `illegal-transition`) are FINAL; `over-refund` (a later capture can make it pass) and every 5xx are RETRYABLE — not stored, the key is released and the retry executes again. A stored answer lives for 24 hours and a background purge deletes the dead rows hourly ([ADR 0005 addendum, 2026-11-22](docs/adr/0005-every-problem-type-has-a-replay-class.md)): past the window the key is free and the same request re-executes instead of replaying. Bodies are JSON, amounts are integer minor units, only PSP tokens travel, never a card number.

| Route | Purpose |
| --- | --- |
| `POST /tokens` `{scenario}` | issue a scenario token (`tok_<scenario>_<suffix>`) |
| `POST /authorizations` `{amountMinor, currency, paymentMethodToken, reference}` | place a hold: `201 {id, expiresAt}` or `402` decline |
| `POST /authorizations/{id}/voids` | release the remaining hold |
| `POST /authorizations/{id}/reauthorizations` `{amountMinor}` | replace by a new hold (`201`, new id and expiry) |
| `POST /authorizations/{id}/reductions` `{amountMinor}` | lower the REMAINING hold (partial release) |
| `POST /authorizations/{id}/captures` `{amountMinor}` | capture (`201 {id}`) |
| `POST /authorizations/{id}/refunds` `{amountMinor}` | refund captured money (`201 {id}`) |
| `GET /authorizations/{id}` | read a hold (test aid) |
| `GET /healthz`, `GET /readyz` | liveness, readiness (Postgres ping + drain gate) |

A 4xx decline is final (`402` problem+json with the extension member `code`); 5xx and 504 are transient.

### Scenario vocabulary

A token names its scenario, so a test always gets the same outcome. `POST /tokens {"scenario":"decline"}` returns `tok_decline_<suffix>`; the bare literals `tok_approve`, `tok_decline`, `tok_timeout`, `tok_expire-early`, `tok_insufficient-funds` and `tok_authentication-denied` work too.

| Scenario | Behaviour |
| --- | --- |
| `approve` | authorizes; the hold lasts 7 days |
| `decline` | every authorization answers `402 payment-declined`, `code: CARD_DECLINED` |
| `timeout` | the authorization answers `504 provider-timeout` after a short delay (`PROVIDER_TIMEOUT_DELAY`, default 1 s, at most 2 s); no hold is created |
| `expire-early` | authorizes; the hold lasts 5 minutes, so re-authorization before expiry is testable (a re-authorized hold keeps the scenario) |
| `insufficient-funds` | every authorization answers `402 payment-declined`, `code: INSUFFICIENT_FUNDS` (final, no hold) |
| `authentication-denied` | every authorization answers `402 payment-declined`, `code: AUTHENTICATION_DENIED` (final, no hold) |

#### Delegated test tokens with limits

`POST /tokens` (and the MCP tool `mint_test_token`) accept an optional `limits` member for `approve` and `expire-early` tokens: `{"scenario":"approve","limits":{"currency":"BRL","maxAmountMinor":5000,"expiresInSeconds":600}}`. The token string stays `tok_<scenario>_<suffix>`; the limits are stored under it. Authorize, reauthorize and capture then refuse a request above `maxAmountMinor`, in another currency or after the expiry with `402 payment-declined`, `code: TOKEN_LIMIT_EXCEEDED` (final), the problem detail naming the limit. A token without limits behaves as before. The first mint of a token fixes its limits. Details: [ADR 0007](docs/adr/0007-delegated-test-tokens-and-two-more-scenarios.md).

A string that is not a token is `422`; a 13 to 19 digit string is refused as a card number.

## Helm chart

`charts/payment-provider-simulator` deploys `cmd/api` (Deployment, Service, ConfigMap, optional Secret; Ingress/HPA off by default) and, with `mcp.enabled` (off by default), `cmd/mcp` (Deployment, Service and, with `mcp.route.enabled`, an HTTPRoute on the Agent Router, not Kong). Values that matter: `config.httpAddr`, `config.providerTimeoutDelay`, `database.url` (or `existingSecret`; `DATABASE_URL` always comes from a Secret), `otel.enabled` and `environment`. Linted and rendered in CI by the `helm-lint` (`ct lint`) and `chart-tests` jobs.

## Local development / quality gate

`make check` is the fast gate, `make check-all` the full one, `make integration` runs the Postgres tests on testcontainers (needs Docker). `make help` lists everything; `HARNESS.md` documents every gate. lefthook wires the same targets as hooks (`lefthook install` once per clone): pre-commit runs `make fmt-check`, `make vet`, `make lint`; pre-push runs `make check`.

## Tests

- **Unit**: `make test` — domain, use cases, handlers, adapters.
- **BDD**: `make bdd` — godog scenarios in `features/` (`tokens_and_authorizations.feature`, `holds.feature`, `expiry.feature`).
- **Integration**: `make integration` — testcontainers Postgres.
- **Mutation**: `make mutation` (gremlins once per class-A package of `MUTATION_FAST_PKGS`, today `providerauth`; the blocking CI job `mutation-fast`) / `make mutation-full` (`./internal/domain`) — config in `.gremlins.yaml`, numbers in `MUTATION.md`.
- **Architecture fitness**: `make arch-test` — `internal/architecture/`.

CI (`.github/workflows/ci.yml`) runs `lint`, `guide-lint`, `complexity`, `file-length`, `test`, `bdd`, `integration`, `mutation-fast`, `api-lint`, `vuln`, `docs-api-drift`, `helm-lint`, `chart-tests` and `arch-test` on every push and PR, and `trivy-scan` on PRs; the exhaustive `mutation` and the `drift` jobs run on the weekly schedule; `docker-publish` pushes the image and `release` tags and publishes the chart. `docs.yml` builds the docs site on PRs and deploys it from `main`.

## Architecture Decision Records

[docs/adr/](docs/adr/) — 4 ADRs: 0001 bounded context, 0002 assumptions (incl. the contract and the no-events decision), 0003 fleet observability standard, 0004 fleet REST API guideline. [Before the first release](docs/docs/operations/before-first-release.md) is the packaging checklist.

## License

[MIT](LICENSE).
