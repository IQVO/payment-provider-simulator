package providertoken

import (
	"errors"
	"fmt"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// LimitExceededCode is the code of the final decline an authorization,
// reauthorization or capture gets when it breaks the limits its token was
// minted with (ADR 0007).
const LimitExceededCode = "TOKEN_LIMIT_EXCEEDED"

// MaxExpiresInSeconds bounds the lifetime a token can be minted with (31 days).
const MaxExpiresInSeconds int64 = 31 * 24 * 60 * 60

// The limits a Delegation can break, named in the decline detail.
const (
	LimitExpiresAt      = "expiresAt"
	LimitCurrency       = "currency"
	LimitMaxAmountMinor = "maxAmountMinor"
)

// ErrTokenLimitExceeded marks a request that breaks a token's limits. The
// concrete error is a *LimitExceeded naming the offending limit.
var ErrTokenLimitExceeded = errors.New("token limit exceeded")

// LimitExceeded is the refusal of a request against a Delegation: Limit is the
// name of the limit that was broken (LimitExpiresAt, LimitCurrency or
// LimitMaxAmountMinor), Detail says in words what the limit and the request
// were.
type LimitExceeded struct {
	Limit  string
	Detail string
}

func (e *LimitExceeded) Error() string { return e.Detail }

// Is makes errors.Is(err, ErrTokenLimitExceeded) hold for any LimitExceeded.
func (e *LimitExceeded) Is(target error) bool { return target == ErrTokenLimitExceeded }

// Limits are what a delegated test token may be used for, supplied when the
// token is minted (the shape of Stripe's shared-payment-token usage limits).
// Each member is optional, but a limits object is never empty, and an amount
// ceiling needs the currency it is expressed in.
type Limits struct {
	// Currency is the ISO 4217 code the token may be used in; empty means any.
	Currency string
	// MaxAmountMinor is the largest amount, in minor units, one authorization,
	// reauthorization or capture may ask; zero means no ceiling.
	MaxAmountMinor int64
	// ExpiresInSeconds is how long after the mint the token stays usable; zero
	// means it never expires.
	ExpiresInSeconds int64
}

// IsZero reports whether no limit is set.
func (l Limits) IsZero() bool { return l == Limits{} }

// Validate checks the limits as supplied by a caller.
func (l Limits) Validate() error {
	if l.IsZero() {
		return shared.Validation("limits must set at least one of currency, maxAmountMinor and expiresInSeconds")
	}
	if l.Currency != "" && !validCurrency(l.Currency) {
		return shared.Validation("limits.currency %q is not a three-letter upper-case ISO 4217 code", l.Currency)
	}
	if l.MaxAmountMinor < 0 {
		return shared.Validation("limits.maxAmountMinor must be positive")
	}
	if l.MaxAmountMinor > 0 && l.Currency == "" {
		return shared.Validation("limits.maxAmountMinor needs limits.currency: an amount in minor units means nothing without its currency")
	}
	if l.ExpiresInSeconds < 0 || l.ExpiresInSeconds > MaxExpiresInSeconds {
		return shared.Validation("limits.expiresInSeconds must be between 1 and %d", MaxExpiresInSeconds)
	}
	return nil
}

func validCurrency(c string) bool {
	if len(c) != 3 {
		return false
	}
	for _, r := range c {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// Delegation is the record of a token minted with limits. It is keyed by the
// token string itself (the token id), so the token stays a pure function of
// (scenario, suffix) and the limits live beside it.
type Delegation struct {
	// Token is the token id: the full token string, tok_<scenario>[_<suffix>].
	Token  string
	Limits Limits
	// MintedAt is the instant the limits were recorded.
	MintedAt time.Time
	// ExpiresAt is MintedAt plus Limits.ExpiresInSeconds; zero without expiry.
	ExpiresAt time.Time
}

// NewDelegation records the limits of a token minted at now. The scenario of
// the token must place a hold: a decline or timeout token never reaches an
// amount, so limits on it would never be enforced.
func NewDelegation(token string, l Limits, now time.Time) (Delegation, error) {
	if err := l.Validate(); err != nil {
		return Delegation{}, err
	}
	sc, err := ScenarioOf(token)
	if err != nil {
		return Delegation{}, err
	}
	if sc.Outcome() != OutcomeHold {
		return Delegation{}, shared.Validation("limits only apply to a scenario that places a hold (approve or expire-early), not %s", sc)
	}
	d := Delegation{Token: token, Limits: l, MintedAt: now}
	if l.ExpiresInSeconds > 0 {
		d.ExpiresAt = now.Add(time.Duration(l.ExpiresInSeconds) * time.Second)
	}
	return d, nil
}

// Check applies the limits to a request for amountMinor in currency at now. It
// returns nil, or a *LimitExceeded naming the first limit broken, in this
// order: expiry, currency, amount.
func (d Delegation) Check(amountMinor int64, currency string, now time.Time) error {
	if !d.ExpiresAt.IsZero() && !now.Before(d.ExpiresAt) {
		return &LimitExceeded{Limit: LimitExpiresAt, Detail: fmt.Sprintf(
			"the payment method token is past its limit %s: it expired at %s, the request is at %s",
			LimitExpiresAt, d.ExpiresAt.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))}
	}
	if d.Limits.Currency != "" && currency != d.Limits.Currency {
		return &LimitExceeded{Limit: LimitCurrency, Detail: fmt.Sprintf(
			"the payment method token breaks its limit %s: it is limited to %s, the request is in %s",
			LimitCurrency, d.Limits.Currency, currency)}
	}
	if d.Limits.MaxAmountMinor > 0 && amountMinor > d.Limits.MaxAmountMinor {
		return &LimitExceeded{Limit: LimitMaxAmountMinor, Detail: fmt.Sprintf(
			"the payment method token breaks its limit %s: it is limited to %d minor units, the request asks for %d",
			LimitMaxAmountMinor, d.Limits.MaxAmountMinor, amountMinor)}
	}
	return nil
}
