package providertoken_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// FuzzScenarioOf: ScenarioOf never panics on any string; it answers a known scenario or a validation error, and
// a token it accepts is exactly tok_<scenario> or tok_<scenario>_<anything>.
func FuzzScenarioOf(f *testing.F) {
	for _, s := range []string{"", "tok_approve", "tok_approve_x", "tok_approvex", "tok_expire-early_1", "4111111111111111", "4111 1111 1111 1111", "tok_", "TOK_APPROVE", "tok_decline_\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, token string) {
		sc, err := providertoken.ScenarioOf(token)
		if err != nil {
			if sc != "" || !errors.Is(err, shared.ErrValidation) {
				t.Fatalf("ScenarioOf(%q) = %q, %v: a refusal is a validation error with no scenario", token, sc, err)
			}
			return
		}
		if sc.Outcome() == "" || sc.Description() == "" {
			t.Fatalf("ScenarioOf(%q) = %q, not in the vocabulary", token, sc)
		}
		bare := providertoken.Issue(sc, "")
		if token != bare && !strings.HasPrefix(token, bare+"_") {
			t.Fatalf("ScenarioOf accepted %q as %q (bare token %q)", token, sc, bare)
		}
	})
}

// FuzzValidateSuffix: an accepted suffix always yields a token that reads back as its scenario and is never a
// card number; ValidateSuffix never panics.
func FuzzValidateSuffix(f *testing.F) {
	for _, s := range []string{"", "saga-7", "123456789012", "1234567890123", "1234-5678-9012-3456", "UPPER", "é", "a b", "\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, suffix string) {
		if providertoken.ValidateSuffix(suffix) != nil {
			return
		}
		for _, sc := range providertoken.All() {
			token := providertoken.Issue(sc, suffix)
			got, err := providertoken.ScenarioOf(token)
			if err != nil || got != sc {
				t.Fatalf("token %q from an accepted suffix reads back as %q, %v; want %q", token, got, err, sc)
			}
		}
	})
}
