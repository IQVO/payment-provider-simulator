package providertoken_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// limitsOracle is a deliberately naive reading of the documented limits rule (README, ADR 0007): never empty,
// an optional three-letter upper-case currency, a non-negative ceiling that needs its currency, a lifetime of
// 0 (none) up to 31 days in seconds.
func limitsOracle(l providertoken.Limits) bool {
	const maxLifetime = int64(31 * 24 * 60 * 60)
	if l == (providertoken.Limits{}) {
		return false
	}
	if l.Currency != "" && !isUpperISO(l.Currency) {
		return false
	}
	if l.MaxAmountMinor < 0 || (l.MaxAmountMinor > 0 && l.Currency == "") {
		return false
	}
	return l.ExpiresInSeconds >= 0 && l.ExpiresInSeconds <= maxLifetime
}

func isUpperISO(c string) bool {
	if len(c) != 3 {
		return false
	}
	return strings.Trim(c, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == ""
}

// TestLimitsValidateProp: Limits.Validate accepts exactly what the naive oracle accepts, drawing every member
// on and around its bounds (a lifetime of -1, 0, 1, 31 days - 1 s, 31 days and 31 days + 1 s; a ceiling of
// -1, 0, 1); every refusal is a validation error.
func TestLimitsValidateProp(t *testing.T) {
	const day = int64(24 * 60 * 60)
	rapid.Check(t, func(t *rapid.T) {
		l := providertoken.Limits{
			Currency:         rapid.SampledFrom([]string{"", "", "EUR", "BRL", "AZZ", "eur", "EU", "EURO", "E1R", "@ZZ", "Z[A"}).Draw(t, "currency"),
			MaxAmountMinor:   rapid.OneOf(rapid.Int64Range(-1, 1), rapid.Int64Range(1, 1_000_000)).Draw(t, "max"),
			ExpiresInSeconds: rapid.SampledFrom([]int64{-1, 0, 0, 1, 600, 31*day - 1, 31 * day, 31*day + 1}).Draw(t, "expires"),
		}
		err := l.Validate()
		if want := limitsOracle(l); want != (err == nil) {
			t.Fatalf("Validate(%+v) = %v, oracle accepts = %v", l, err, want)
		}
		if err != nil && !errors.Is(err, shared.ErrValidation) {
			t.Fatalf("Validate(%+v) = %v, want a validation error", l, err)
		}
	})
}

// TestNewDelegationProp: a delegation for valid limits on a hold-placing token keeps the token and limits, is
// dated at the mint and expires exactly ExpiresInSeconds later (never, for 0); on a declining or timeout token
// it is refused, and so is any limits object Validate refuses.
func TestNewDelegationProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		// Half the draws use a hold-placing scenario, and a lifetime of 0 (no expiry) is drawn often, so the
		// "never expires" case is reached in every run.
		sc := rapid.OneOf(rapid.SampledFrom([]providertoken.Scenario{providertoken.Approve, providertoken.ExpireEarly}),
			rapid.SampledFrom(providertoken.All())).Draw(t, "scenario")
		token := providertoken.Issue(sc, rapid.SampledFrom([]string{"", "x", "lim-1"}).Draw(t, "suffix"))
		l := providertoken.Limits{
			Currency:         rapid.SampledFrom([]string{"", "EUR", "EUR", "eur"}).Draw(t, "currency"),
			MaxAmountMinor:   rapid.Int64Range(-1, 3).Draw(t, "max"),
			ExpiresInSeconds: rapid.SampledFrom([]int64{-1, 0, 0, 0, 1, 4}).Draw(t, "expires"),
		}
		now := time.Date(2026, 12, 2, 9, 0, rapid.IntRange(0, 59).Draw(t, "second"), 0, time.UTC)
		d, err := providertoken.NewDelegation(token, l, now)
		valid := limitsOracle(l) && (sc == providertoken.Approve || sc == providertoken.ExpireEarly)
		if valid != (err == nil) {
			t.Fatalf("NewDelegation(%q, %+v) = %v, want valid = %v", token, l, err, valid)
		}
		if err != nil {
			return
		}
		want := providertoken.Delegation{Token: token, Limits: l, MintedAt: now}
		if l.ExpiresInSeconds != 0 {
			want.ExpiresAt = now.Add(time.Duration(l.ExpiresInSeconds) * time.Second)
		}
		if d != want {
			t.Fatalf("NewDelegation = %+v, want %+v", d, want)
		}
	})
}

// TestScenarioDescriptionsNameTheValidity pins the documented sentences that name a validity: the approve hold
// lasts "7 days", the expire-early hold "5m0s" (the duration's own text when it is not a whole number of days).
func TestScenarioDescriptionsNameTheValidity(t *testing.T) {
	for sc, want := range map[providertoken.Scenario]string{
		providertoken.Approve:     "Authorizes normally: places a hold that stays capturable for 7 days.",
		providertoken.ExpireEarly: "Authorizes, but the hold stays capturable only for 5m0s: use it to exercise expiry, reauthorization and hold-expired.",
	} {
		if got := sc.Description(); got != want {
			t.Errorf("%s description = %q, want %q", sc, got, want)
		}
	}
}
