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

var suffixChars = []rune("abcdefghijklmnopqrstuvwxyz0123456789-")

func digitsIn(s string) int {
	n := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			n++
		}
	}
	return n
}

// TestTokenRoundTripProp: a token built by Issue for any valid suffix reads back as its scenario, and the
// scenario name parses back to itself.
func TestTokenRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sc := rapid.SampledFrom(providertoken.All()).Draw(t, "scenario")
		suffix := rapid.StringOfN(rapid.SampledFrom(suffixChars), 0, providertoken.MaxSuffixLen, -1).Draw(t, "suffix")
		if digitsIn(suffix) > 12 {
			if err := providertoken.ValidateSuffix(suffix); !errors.Is(err, shared.ErrValidation) {
				t.Fatalf("%q holds more than 12 digits and must be refused, got %v", suffix, err)
			}
			return
		}
		if err := providertoken.ValidateSuffix(suffix); err != nil {
			t.Fatalf("ValidateSuffix(%q) = %v", suffix, err)
		}
		token := providertoken.Issue(sc, suffix)
		got, err := providertoken.ScenarioOf(token)
		if err != nil || got != sc {
			t.Fatalf("ScenarioOf(%q) = %q, %v; want %q", token, got, err, sc)
		}
		if parsed, err := providertoken.ParseScenario(string(sc)); err != nil || parsed != sc {
			t.Fatalf("ParseScenario(%q) = %q, %v", sc, parsed, err)
		}
	})
}

// TestValidateSuffixProp: ValidateSuffix accepts exactly the empty string or at most 32 characters of a-z, 0-9
// and '-' with at most 12 digits; every refusal is a validation error.
func TestValidateSuffixProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		suffix := rapid.OneOf(
			rapid.StringN(0, 40, -1),
			rapid.StringOfN(rapid.SampledFrom(append([]rune("A_ é"), suffixChars...)), 0, 40, -1),
			rapid.StringOfN(rapid.SampledFrom(suffixChars), 0, 40, -1),
		).Draw(t, "suffix")
		want := len(suffix) <= providertoken.MaxSuffixLen && digitsIn(suffix) <= 12
		for _, r := range suffix {
			if !strings.ContainsRune(string(suffixChars), r) {
				want = false
			}
		}
		err := providertoken.ValidateSuffix(suffix)
		if want != (err == nil) {
			t.Fatalf("ValidateSuffix(%q) = %v, want accepted = %v", suffix, err, want)
		}
		if err != nil && !errors.Is(err, shared.ErrValidation) {
			t.Fatalf("a refused suffix must be a validation error: %v", err)
		}
	})
}

// TestCardNumbersAreNeverATokenProp: a string of 13-19 digits (with spaces or dashes in between) is refused as a
// validation error, never read as a scenario.
func TestCardNumbersAreNeverATokenProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(13, 19).Draw(t, "digits")
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteByte(byte('0' + rapid.IntRange(0, 9).Draw(t, "digit")))
			if i < n-1 {
				b.WriteString(rapid.SampledFrom([]string{"", "", " ", "-"}).Draw(t, "sep"))
			}
		}
		if sc, err := providertoken.ScenarioOf(b.String()); err == nil || !errors.Is(err, shared.ErrValidation) {
			t.Fatalf("ScenarioOf(%q) = %q, %v; a card number must be a validation error", b.String(), sc, err)
		}
	})
}

// TestDelegationCheckProp: Check reports the first limit broken in the documented order (expiry, currency,
// amount) and nothing else, from independent arithmetic on the same inputs.
func TestDelegationCheckProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		minted := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
		limits := providertoken.Limits{
			Currency:         rapid.SampledFrom([]string{"", "BRL", "EUR"}).Draw(t, "limitCurrency"),
			MaxAmountMinor:   rapid.Int64Range(0, 1000).Draw(t, "max"),
			ExpiresInSeconds: rapid.Int64Range(0, 3600).Draw(t, "expiresIn"),
		}
		d, err := providertoken.NewDelegation("tok_approve_x", limits, minted)
		if limits.Currency == "" && limits.MaxAmountMinor > 0 || limits.IsZero() {
			if !errors.Is(err, shared.ErrValidation) {
				t.Fatalf("limits %+v must be refused, got %v", limits, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("NewDelegation(%+v) = %v", limits, err)
		}
		amount := rapid.Int64Range(1, 1200).Draw(t, "amount")
		currency := rapid.SampledFrom([]string{"BRL", "EUR", "USD"}).Draw(t, "currency")
		at := minted.Add(time.Duration(rapid.Int64Range(0, 4000).Draw(t, "elapsed")) * time.Second)

		want := wantBrokenLimit(limits, minted, at, currency, amount)
		err = d.Check(amount, currency, at)
		var exceeded *providertoken.LimitExceeded
		switch {
		case want == "" && err != nil:
			t.Fatalf("Check(%d %s at +%v) with %+v refused: %v", amount, currency, at.Sub(minted), limits, err)
		case want != "" && (!errors.As(err, &exceeded) || exceeded.Limit != want || !errors.Is(err, providertoken.ErrTokenLimitExceeded)):
			t.Fatalf("Check(%d %s at +%v) with %+v = %v, want limit %s", amount, currency, at.Sub(minted), limits, err, want)
		}
	})
}

// wantBrokenLimit is the independent statement of the check order: expiry, then currency, then amount.
func wantBrokenLimit(limits providertoken.Limits, minted, at time.Time, currency string, amount int64) string {
	switch {
	case limits.ExpiresInSeconds > 0 && !at.Before(minted.Add(time.Duration(limits.ExpiresInSeconds)*time.Second)):
		return providertoken.LimitExpiresAt
	case limits.Currency != "" && currency != limits.Currency:
		return providertoken.LimitCurrency
	case limits.MaxAmountMinor > 0 && amount > limits.MaxAmountMinor:
		return providertoken.LimitMaxAmountMinor
	}
	return ""
}
