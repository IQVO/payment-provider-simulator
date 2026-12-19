# Mutation testing (gremlins)

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md` section 4. Settings: `.gremlins.yaml` (gremlins
> v0.6.0, 1 worker, timeout coefficient 30). Thresholds are plain numbers: efficacy 95, mutant coverage 80 (gremlins
> fails when a value is `<=` its threshold).

## What runs where

| Gate | Command | Packages | Blocking |
|---|---|---|---|
| PR (`mutation-fast` CI job) | `make mutation` (`ulimit -v 4000000` in CI) | every class-A package of `MUTATION_FAST_PKGS`, one by one: `./internal/domain/providerauth` | yes |
| Weekly (`mutation` job, `scheduled.yml`; `ulimit -v 4000000`) | `gremlins unleash ./internal/domain` (= `make mutation-full`) | the whole domain layer as one run | scheduled, opens `harness:red` |

The class of every package is in PBT.md "Model-based coverage". `providerauth` is the only class-A (stateful
aggregate) package; `providertoken` is class B and `shared` class E, so they stay in the weekly run.

## Measurements (wave 2, local, `go clean -testcache`, private GOCACHE)

| Package | Before (origin/develop) | After (this branch) |
|---|---|---|
| `internal/domain/providerauth` | 37 killed, 0 lived, 0 not covered: 100% / 100% | 37 killed, 0 lived, 0 not covered: 100% / 100% |
| `internal/domain/providertoken` | 49 killed, 5 lived, 21 not covered: 90.74% / 72.00% | 54 killed, 0 lived, 21 not covered: 100% / 72.00% |
| `internal/domain/shared` | no mutants | no mutants |
| `./internal/domain` (weekly, one run) | 86 killed, 5 lived, 21 not covered (per-package sum): 94.51% / 81.25% | 90 killed, 0 lived, 21 not covered, 1 timed out: 100% / 81.08% |

Before this change the thresholds were quoted (`"95"`, `"80"`), which gremlins reads as 0: every run passed,
including the weekly domain run at 94.51% efficacy, below its documented 95. With plain numbers the weekly run is
a live gate for the first time.

The five `providertoken` survivors were killed by `TestLimitsValidateProp` (`limits.go:87`, both lifetime
bounds) and `TestScenarioDescriptionsNameTheValidity` (`token.go:171-172`, the whole-days validity text).

## Not covered (coverage-profile artefacts, not missing tests)

All 21 NOT COVERED mutants are in `providertoken` and cannot be reached by any test, because `go test -cover` does
not instrument these expressions:

- `const` declarations: `limits.go:17` (`MaxExpiresInSeconds = 31 * 24 * 60 * 60`, 3 mutants), `token.go:40` and
  `token.go:42` (`DefaultHoldValidity = 7 * 24 * time.Hour`, `ExpireEarlyValidity = 5 * time.Minute`, 3 mutants).
  Their values are still pinned by tests (`TestLimitsValidateProp` draws 31 d and 31 d + 1 s; `TestHoldValidity`).
- tagless `switch { case ...: }` cases in `ValidateSuffix` (`token.go:196`, `token.go:198`) and
  `looksLikeCardNumber` (`token.go:227`, `token.go:229`), 15 mutants. Both functions are covered by properties
  (`TestValidateSuffixProp`, `TestCardNumbersAreNeverATokenProp`, the fuzz targets).

They cap `providertoken` at 72.00% mutator coverage, below the 80 threshold, so `providertoken` cannot pass the
per-package PR gate by tests; the fleet fix would be a behaviour-preserving if-chain rewrite of those two pure
functions, which is a production change outside this wave (OPEN DECISION). It is class B, so it is not in the
class-A PR loop anyway; the weekly domain run (81.08%) covers it.

`token.go:197:10` (`digits++` -> `digits--`) reports TIMED OUT in the weekly-style run on macOS (counted neither
killed nor lived); in the per-package run it is killed.
