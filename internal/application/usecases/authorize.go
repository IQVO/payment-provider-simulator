package usecases

import (
	"context"
	"errors"
	"time"

	"github.com/IQVO/payment-provider-simulator/internal/application/views"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providerauth"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// Authorize places a hold on the payment method a token stands for. The
// token's scenario decides the outcome: approve and expire-early place a hold,
// decline, insufficient-funds and authentication-denied answer a final decline
// (each with its own code), timeout stalls and fails transiently. A token
// minted with limits (ADR 0007) is checked after the scenario: a hold above
// its maximum amount, in another currency or after its expiry is the final
// decline TOKEN_LIMIT_EXCEEDED.
type Authorize struct{ Deps }

// AuthorizeInput is the request body of POST /authorizations.
type AuthorizeInput struct {
	Key                string
	AmountMinor        int64
	Currency           string
	PaymentMethodToken string
	Reference          string
}

// Execute implements the use case.
func (u Authorize) Execute(ctx context.Context, in AuthorizeInput) (views.Answer, error) {
	sc, err := providertoken.ScenarioOf(in.PaymentMethodToken)
	if err != nil {
		return views.Answer{}, err
	}
	if sc == providertoken.Timeout {
		if err := u.stall(ctx); err != nil {
			return views.Answer{}, err
		}
		return views.Answer{}, ErrProviderTimeout
	}
	fp := fingerprint(in.AmountMinor, in.Currency, in.PaymentMethodToken, in.Reference)
	return u.Once(ctx, "authorize", in.Key, fp, func(ctx context.Context) (views.Answer, error) {
		if sc.Outcome() == providertoken.OutcomeDeclined {
			if err := validateAmount(in.AmountMinor); err != nil {
				return views.Answer{}, err
			}
			return views.Answer{Kind: views.KindDeclined, Code: sc.DeclineCode()}, nil
		}
		now := u.Clock.Now()
		a, err := providerauth.Authorize(u.IDs.NewHoldID(), sc, in.Reference, in.Currency, in.AmountMinor, now)
		if err != nil {
			return views.Answer{}, err
		}
		decline, limited, err := u.checkLimits(ctx, in.PaymentMethodToken, in.AmountMinor, in.Currency, now)
		if err != nil || decline != nil {
			return deref(decline), err
		}
		if limited {
			a.BindLimitToken(in.PaymentMethodToken)
		}
		if err := u.Authorizations.Save(ctx, a); err != nil {
			return views.Answer{}, err
		}
		return holdAnswer(a), nil
	})
}

func validateAmount(amountMinor int64) error {
	if amountMinor <= 0 {
		return shared.Validation("amountMinor must be positive")
	}
	return nil
}

func holdAnswer(a *providerauth.Authorization) views.Answer {
	return views.Answer{
		Kind: views.KindHold, ID: string(a.ID()), ExpiresAt: a.ExpiresAt(),
		AmountMinor: a.HeldMinor(), Currency: a.Currency(),
	}
}

// checkLimits applies the limits recorded for token, if any, to a request for
// amountMinor in currency at now. limited says the token has limits; decline
// is the final TOKEN_LIMIT_EXCEEDED answer (the offending limit named in its
// detail) when the request breaks them, nil when it is within them.
func (d Deps) checkLimits(ctx context.Context, token string, amountMinor int64, currency string, now time.Time) (decline *views.Answer, limited bool, err error) {
	if token == "" {
		return nil, false, nil
	}
	delegation, found, err := d.TokenLimits.Get(ctx, token)
	if err != nil || !found {
		return nil, false, err
	}
	err = delegation.Check(amountMinor, currency, now)
	var exceeded *providertoken.LimitExceeded
	switch {
	case err == nil:
		return nil, true, nil
	case errors.As(err, &exceeded):
		return &views.Answer{Kind: views.KindDeclined, Code: providertoken.LimitExceededCode, Detail: exceeded.Detail}, true, nil
	default:
		return nil, true, err
	}
}

// deref is the zero Answer for a nil one: the value a refusal returns.
func deref(a *views.Answer) views.Answer {
	if a == nil {
		return views.Answer{}
	}
	return *a
}
