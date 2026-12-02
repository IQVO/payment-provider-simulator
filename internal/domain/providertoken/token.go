// Package providertoken is the vocabulary of the simulator's payment-method
// tokens. A token names its test scenario (tok_<scenario>[_<suffix>]), so a
// token always behaves the same way: the storefront's saga tests are
// reproducible. Only tokens travel; a card number is refused.
package providertoken

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// Scenario is the deterministic behaviour a token selects.
type Scenario string

// The scenario vocabulary (documented in the README and apis/openapi.yaml).
const (
	// Approve authorizes normally; the hold lasts DefaultHoldValidity.
	Approve Scenario = "approve"
	// Decline refuses every authorization with DeclineCode (final, 4xx).
	Decline Scenario = "decline"
	// Timeout answers an authorization 504 after a short delay (transient, 5xx).
	Timeout Scenario = "timeout"
	// ExpireEarly authorizes, but the hold lasts only ExpireEarlyValidity.
	ExpireEarly Scenario = "expire-early"
	// InsufficientFunds refuses every authorization with
	// InsufficientFundsCode (final, 4xx), like Decline but with its own code.
	InsufficientFunds Scenario = "insufficient-funds"
	// AuthenticationDenied refuses every authorization with
	// AuthenticationDeniedCode (final, 4xx): the cardholder failed or refused
	// the authentication step.
	AuthenticationDenied Scenario = "authentication-denied"
)

const (
	// DefaultHoldValidity is how long an approved hold lasts.
	DefaultHoldValidity = 7 * 24 * time.Hour
	// ExpireEarlyValidity is how long an expire-early hold lasts.
	ExpireEarlyValidity = 5 * time.Minute
	// DeclineCode is the code of a declined authorization.
	DeclineCode = "CARD_DECLINED"
	// InsufficientFundsCode is the code of an insufficient-funds decline.
	InsufficientFundsCode = "INSUFFICIENT_FUNDS"
	// AuthenticationDeniedCode is the code of an authentication-denied decline.
	AuthenticationDeniedCode = "AUTHENTICATION_DENIED"

	prefix = "tok_"
)

// ErrUnknownToken: the token names no known scenario.
var ErrUnknownToken = errors.New("unknown payment-method token")

// All lists the scenarios in documentation order.
func All() []Scenario {
	return []Scenario{Approve, Decline, Timeout, ExpireEarly, InsufficientFunds, AuthenticationDenied}
}

// Names lists the scenario names in documentation order, comma separated.
func Names() string {
	names := make([]string, 0, len(All()))
	for _, sc := range All() {
		names = append(names, string(sc))
	}
	return strings.Join(names, ", ")
}

// ParseScenario returns the scenario named s; an empty s means Approve.
func ParseScenario(s string) (Scenario, error) {
	if s == "" {
		return Approve, nil
	}
	for _, sc := range All() {
		if string(sc) == s {
			return sc, nil
		}
	}
	return "", shared.Validation("scenario %q is not one of %s", s, Names())
}

// Issue builds the token of a scenario with a unique suffix.
func Issue(s Scenario, suffix string) string {
	if suffix == "" {
		return prefix + string(s)
	}
	return prefix + string(s) + "_" + suffix
}

// ScenarioOf reads the scenario a token names. A card number is a validation
// error, any other unrecognised string is ErrUnknownToken wrapped in one.
func ScenarioOf(token string) (Scenario, error) {
	if looksLikeCardNumber(token) {
		return "", shared.Validation("a card number is never accepted, only a payment-method token")
	}
	rest, ok := strings.CutPrefix(token, prefix)
	if ok {
		for _, sc := range All() {
			if rest == string(sc) || strings.HasPrefix(rest, string(sc)+"_") {
				return sc, nil
			}
		}
	}
	return "", errors.Join(shared.ErrValidation, ErrUnknownToken)
}

// Outcome is what an authorization under a scenario ends in.
type Outcome string

// The outcomes of the scenario vocabulary.
const (
	// OutcomeHold: the authorization places a hold.
	OutcomeHold Outcome = "hold"
	// OutcomeDeclined: the authorization is refused for good (a 4xx decline).
	OutcomeDeclined Outcome = "declined"
	// OutcomeTimeout: the authorization stalls and fails transiently (5xx).
	OutcomeTimeout Outcome = "timeout"
)

// Outcome is what an authorization under the scenario ends in; empty for a
// value that is not in the vocabulary.
func (s Scenario) Outcome() Outcome {
	switch s {
	case Approve, ExpireEarly:
		return OutcomeHold
	case Decline, InsufficientFunds, AuthenticationDenied:
		return OutcomeDeclined
	case Timeout:
		return OutcomeTimeout
	}
	return ""
}

// DeclineCode is the code a declined authorization under the scenario
// carries; empty for a scenario whose outcome is not a decline.
func (s Scenario) DeclineCode() string {
	switch s {
	case Decline:
		return DeclineCode
	case InsufficientFunds:
		return InsufficientFundsCode
	case AuthenticationDenied:
		return AuthenticationDeniedCode
	}
	return ""
}

// Description says in one sentence what a token of the scenario does; empty
// for a value that is not in the vocabulary. It is the single source the
// documentation and the MCP surface read, so the vocabulary is written once.
func (s Scenario) Description() string {
	switch s {
	case Approve:
		return fmt.Sprintf("Authorizes normally: places a hold that stays capturable for %s.", hoursText(DefaultHoldValidity))
	case Decline:
		return fmt.Sprintf("Refuses every authorization for good: a final 4xx decline with code %s and no hold.", DeclineCode)
	case InsufficientFunds:
		return fmt.Sprintf("Refuses every authorization for good, like decline, but the payment method has no funds: a final 4xx decline with code %s and no hold.", InsufficientFundsCode)
	case AuthenticationDenied:
		return fmt.Sprintf("Refuses every authorization for good because the payer's authentication step (3-D Secure style) was denied: a final 4xx decline with code %s and no hold.", AuthenticationDeniedCode)
	case Timeout:
		return "Stalls every authorization for PROVIDER_TIMEOUT_DELAY and then fails transiently (5xx, no hold); a retry with the same Idempotency-Key stalls again."
	case ExpireEarly:
		return fmt.Sprintf("Authorizes, but the hold stays capturable only for %s: use it to exercise expiry, reauthorization and hold-expired.", hoursText(ExpireEarlyValidity))
	}
	return ""
}

func hoursText(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%d days", d/(24*time.Hour))
	}
	return d.String()
}

// MaxSuffixLen is the longest suffix a caller may choose for a token.
const MaxSuffixLen = 32

// maxSuffixDigits keeps a caller-chosen suffix from carrying card-number
// data: a PAN has 13-19 digits, so a suffix with more than 12 digits in total
// (separators or not) is refused.
const maxSuffixDigits = 12

// ValidateSuffix checks a caller-chosen token suffix: empty is fine (the bare
// scenario token); otherwise at most MaxSuffixLen characters of a-z, 0-9 and
// "-", with no more than 12 digits in total. It exists so the token a caller
// names can never carry card data and always reads back as its scenario.
func ValidateSuffix(suffix string) error {
	if len(suffix) > MaxSuffixLen {
		return shared.Validation("suffix is longer than %d characters", MaxSuffixLen)
	}
	digits := 0
	for _, r := range suffix {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r >= 'a' && r <= 'z', r == '-':
		default:
			return shared.Validation("suffix may only contain a-z, 0-9 and '-'")
		}
	}
	if digits > maxSuffixDigits {
		return shared.Validation("suffix may hold at most %d digits: a card number is never accepted, only a token", maxSuffixDigits)
	}
	return nil
}

// SuffixRule states, in words, what ValidateSuffix accepts.
func SuffixRule() string {
	return fmt.Sprintf("optional; at most %d characters of a-z, 0-9 and '-', with no more than %d digits in total (a card number is never accepted, only a token)",
		MaxSuffixLen, maxSuffixDigits)
}

// HoldValidity is how long a hold authorized under the scenario lasts.
func (s Scenario) HoldValidity() time.Duration {
	if s == ExpireEarly {
		return ExpireEarlyValidity
	}
	return DefaultHoldValidity
}

func looksLikeCardNumber(token string) bool {
	digits := 0
	for _, r := range token {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == ' ' || r == '-':
		default:
			return false
		}
	}
	return digits >= 13 && digits <= 19
}
