package usecases

import (
	"context"

	"github.com/IQVO/payment-provider-simulator/internal/application/views"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// IssueToken is the hosted-fields stand-in: it issues a payment-method token
// that names its test scenario. Tokens are self-describing, so nothing about
// them is stored besides the idempotent answer, with one exception: a token
// minted with limits (a delegated test token, ADR 0007) has a limits record
// keyed by the token string.
type IssueToken struct{ Deps }

// IssueTokenInput is the request body of POST /tokens.
type IssueTokenInput struct {
	Key      string
	Scenario string
	// Suffix, when non-nil, is the caller-chosen tail of the token (empty
	// means the bare scenario token, tok_<scenario>) and no id is drawn: the
	// MCP mint path, whose token is a pure function of its arguments. Nil is
	// the REST path, which asks the ID generator for a unique tail.
	Suffix *string
	// Limits, when non-nil, mints a delegated test token: the limits are
	// recorded with the token and enforced by authorize, reauthorize and
	// capture. Nil is today's token, without any limit.
	Limits *providertoken.Limits
}

// Execute issues the token; an empty scenario means approve.
func (u IssueToken) Execute(ctx context.Context, in IssueTokenInput) (views.Answer, error) {
	sc, err := providertoken.ParseScenario(in.Scenario)
	if err != nil {
		return views.Answer{}, err
	}
	fp, err := mintFingerprint(sc, in)
	if err != nil {
		return views.Answer{}, err
	}
	return u.Once(ctx, "tokens", in.Key, fp, func(ctx context.Context) (views.Answer, error) {
		suffix := ""
		if in.Suffix != nil {
			suffix = *in.Suffix
		} else {
			suffix = u.IDs.NewTokenSuffix()
		}
		return u.mint(ctx, providertoken.Issue(sc, suffix), sc, in.Limits)
	})
}

// mintFingerprint validates what is refused before the key is claimed (a bad
// suffix, limits that make no sense) and fingerprints the request. Without
// limits it is the fingerprint every token request had before ADR 0007.
func mintFingerprint(sc providertoken.Scenario, in IssueTokenInput) (string, error) {
	fp := fingerprint(string(sc))
	if in.Suffix != nil {
		if err := providertoken.ValidateSuffix(*in.Suffix); err != nil {
			return "", err
		}
		fp = fingerprint(string(sc), *in.Suffix)
	}
	if in.Limits != nil {
		if err := in.Limits.Validate(); err != nil {
			return "", err
		}
		if sc.Outcome() != providertoken.OutcomeHold {
			return "", shared.Validation("limits only apply to a scenario that places a hold (approve or expire-early), not %s", sc)
		}
		fp += fingerprint(*in.Limits)
	}
	return fp, nil
}

// mint answers the token and, for a delegated one, records its limits. The
// first mint of a token fixes its limits: the same limits return the same
// token with the first expiry, other limits (or none) are refused.
func (u IssueToken) mint(ctx context.Context, token string, sc providertoken.Scenario, limits *providertoken.Limits) (views.Answer, error) {
	out := views.Answer{Kind: views.KindToken, Token: token, Scenario: string(sc)}
	recorded, found, err := u.TokenLimits.Get(ctx, token)
	if err != nil {
		return views.Answer{}, err
	}
	if limits == nil {
		if found {
			return views.Answer{}, shared.Validation("token %s was minted with limits: mint it again with the same limits", token)
		}
		return out, nil
	}
	d := recorded
	if !found {
		fresh, err := providertoken.NewDelegation(token, *limits, u.Clock.Now())
		if err != nil {
			return views.Answer{}, err
		}
		if d, err = u.TokenLimits.PutIfAbsent(ctx, fresh); err != nil {
			return views.Answer{}, err
		}
	}
	if d.Limits != *limits {
		return views.Answer{}, shared.Validation("token %s was already minted with other limits: a token's limits are fixed by its first mint", token)
	}
	out.Limits = limitsView(d)
	return out, nil
}

func limitsView(d providertoken.Delegation) *views.TokenLimits {
	return &views.TokenLimits{
		Currency: d.Limits.Currency, MaxAmountMinor: d.Limits.MaxAmountMinor,
		ExpiresInSeconds: d.Limits.ExpiresInSeconds, ExpiresAt: d.ExpiresAt,
	}
}
