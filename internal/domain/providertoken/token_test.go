package providertoken_test

import (
	"errors"
	"testing"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

func TestParseScenario(t *testing.T) {
	for _, sc := range providertoken.All() {
		got, err := providertoken.ParseScenario(string(sc))
		if err != nil || got != sc {
			t.Fatalf("ParseScenario(%q) = %q, %v", sc, got, err)
		}
	}
	if got, err := providertoken.ParseScenario(""); err != nil || got != providertoken.Approve {
		t.Fatalf("empty scenario = %q, %v; want approve", got, err)
	}
	if _, err := providertoken.ParseScenario("bogus"); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("bogus scenario err = %v; want validation", err)
	}
}

func TestIssueAndScenarioOfRoundTrip(t *testing.T) {
	for _, sc := range providertoken.All() {
		for _, suffix := range []string{"", "a1b2c3"} {
			got, err := providertoken.ScenarioOf(providertoken.Issue(sc, suffix))
			if err != nil || got != sc {
				t.Fatalf("round trip %q/%q = %q, %v", sc, suffix, got, err)
			}
		}
	}
	if got := providertoken.Issue(providertoken.Decline, "x"); got != "tok_decline_x" {
		t.Fatalf("Issue = %q", got)
	}
	if got := providertoken.Issue(providertoken.Decline, ""); got != "tok_decline" {
		t.Fatalf("Issue without suffix = %q", got)
	}
}

func TestScenarioOfRejects(t *testing.T) {
	for _, token := range []string{"", "approve", "tok_", "tok_approved", "tok_declinex", "xtok_approve", "pm_123"} {
		_, err := providertoken.ScenarioOf(token)
		if !errors.Is(err, providertoken.ErrUnknownToken) || !errors.Is(err, shared.ErrValidation) {
			t.Errorf("ScenarioOf(%q) err = %v; want unknown token", token, err)
		}
	}
}

func TestScenarioOfRefusesCardNumbers(t *testing.T) {
	for _, pan := range []string{"4111111111111111", "4111 1111 1111 1111", "4111-1111-1111-1111", "4111111111111", "4111111111111111111"} {
		_, err := providertoken.ScenarioOf(pan)
		if !errors.Is(err, shared.ErrValidation) || errors.Is(err, providertoken.ErrUnknownToken) {
			t.Errorf("ScenarioOf(%q) err = %v; want card-number validation", pan, err)
		}
	}
	for _, short := range []string{"411111111111", "41111111111111111111", "12ab34"} {
		if _, err := providertoken.ScenarioOf(short); !errors.Is(err, providertoken.ErrUnknownToken) {
			t.Errorf("ScenarioOf(%q) err = %v; want unknown token", short, err)
		}
	}
}

func TestHoldValidity(t *testing.T) {
	if got := providertoken.ExpireEarly.HoldValidity(); got != 5*time.Minute {
		t.Fatalf("expire-early validity = %v", got)
	}
	for _, sc := range []providertoken.Scenario{providertoken.Approve, providertoken.Decline, providertoken.Timeout} {
		if got := sc.HoldValidity(); got != 7*24*time.Hour {
			t.Fatalf("%s validity = %v", sc, got)
		}
	}
}

func TestCardNumberDigitBoundaries(t *testing.T) {
	for _, pan := range []string{"0000000000000", "9999999999999", "0123456789 0123", "0123456789-0123"} {
		if _, err := providertoken.ScenarioOf(pan); errors.Is(err, providertoken.ErrUnknownToken) {
			t.Errorf("%q must be refused as a card number", pan)
		}
	}
	for _, notPan := range []string{"/////////////", ":::::::::::::", "0000000000000x", "!!!!!!!!!!!!!"} {
		if _, err := providertoken.ScenarioOf(notPan); !errors.Is(err, providertoken.ErrUnknownToken) {
			t.Errorf("%q is not a card number, got %v", notPan, err)
		}
	}
}

func TestEveryScenarioIsDescribed(t *testing.T) {
	seen := map[string]bool{}
	for _, sc := range providertoken.All() {
		d := sc.Description()
		if d == "" {
			t.Errorf("scenario %q has no description", sc)
		}
		if seen[d] {
			t.Errorf("scenario %q repeats another scenario's description %q", sc, d)
		}
		seen[d] = true
		if sc.Outcome() == "" {
			t.Errorf("scenario %q has no outcome", sc)
		}
	}
	if got := providertoken.Scenario("bogus"); got.Description() != "" || got.Outcome() != "" {
		t.Errorf("an unknown scenario must describe nothing, got %q / %q", got.Description(), got.Outcome())
	}
}

func TestScenarioOutcomes(t *testing.T) {
	want := map[providertoken.Scenario]providertoken.Outcome{
		providertoken.Approve:     providertoken.OutcomeHold,
		providertoken.ExpireEarly: providertoken.OutcomeHold,
		providertoken.Decline:     providertoken.OutcomeDeclined,
		providertoken.Timeout:     providertoken.OutcomeTimeout,

		providertoken.InsufficientFunds:    providertoken.OutcomeDeclined,
		providertoken.AuthenticationDenied: providertoken.OutcomeDeclined,
	}
	for sc, outcome := range want {
		if got := sc.Outcome(); got != outcome {
			t.Errorf("%s outcome = %q, want %q", sc, got, outcome)
		}
	}
	if len(want) != len(providertoken.All()) {
		t.Fatal("a scenario was added without an outcome expectation here")
	}
}

func TestValidateSuffix(t *testing.T) {
	for _, ok := range []string{"", "a", "run-1", "checkout-saga-7", "abcdefghijklmnopqrstuvwxyzabcdef", "123456789012"} {
		if err := providertoken.ValidateSuffix(ok); err != nil {
			t.Errorf("ValidateSuffix(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{
		"UPPER", "with space", "under_score", "dot.dot", "naïve", "abcdefghijklmnopqrstuvwxyzabcdefg", // charset and length
		"4111111111111111", "4111-1111-1111-1111", "run4111111111111", "1234567890123", // card-number-like digit counts
		"a\x00b", "a\nb",
	} {
		err := providertoken.ValidateSuffix(bad)
		if !errors.Is(err, shared.ErrValidation) {
			t.Errorf("ValidateSuffix(%q) = %v, want a validation error", bad, err)
		}
	}
}

// A suffix that passes ValidateSuffix never turns a token into something
// ScenarioOf refuses or reads as another scenario.
func TestValidatedSuffixKeepsTheScenario(t *testing.T) {
	for _, sc := range providertoken.All() {
		for _, suffix := range []string{"", "a", "decline", "approve-1", "expire-early"} {
			if err := providertoken.ValidateSuffix(suffix); err != nil {
				t.Fatalf("ValidateSuffix(%q): %v", suffix, err)
			}
			got, err := providertoken.ScenarioOf(providertoken.Issue(sc, suffix))
			if err != nil || got != sc {
				t.Errorf("Issue(%s, %q) reads back as %q, %v", sc, suffix, got, err)
			}
		}
	}
}

// Every declining scenario names its own final decline code; the others have
// none (the codes customer-payments' ACL maps).
func TestDeclineCodePerScenario(t *testing.T) {
	want := map[providertoken.Scenario]string{
		providertoken.Decline:              "CARD_DECLINED",
		providertoken.InsufficientFunds:    "INSUFFICIENT_FUNDS",
		providertoken.AuthenticationDenied: "AUTHENTICATION_DENIED",
	}
	for _, sc := range providertoken.All() {
		if got := sc.DeclineCode(); got != want[sc] {
			t.Errorf("%s DeclineCode = %q, want %q", sc, got, want[sc])
		}
		if (sc.Outcome() == providertoken.OutcomeDeclined) != (want[sc] != "") {
			t.Errorf("%s: a declining scenario must have a decline code and only it", sc)
		}
	}
}

func TestNewScenariosAreTokensOfTheirOwn(t *testing.T) {
	for _, tok := range []string{"tok_insufficient-funds", "tok_insufficient-funds_x1", "tok_authentication-denied", "tok_authentication-denied_run-2"} {
		if _, err := providertoken.ScenarioOf(tok); err != nil {
			t.Errorf("ScenarioOf(%q) = %v", tok, err)
		}
	}
	for _, tok := range []string{"tok_insufficient-fundsx", "tok_authentication", "tok_insufficient"} {
		if _, err := providertoken.ScenarioOf(tok); !errors.Is(err, providertoken.ErrUnknownToken) {
			t.Errorf("ScenarioOf(%q) = %v, want unknown token", tok, err)
		}
	}
}
