package usecases

import (
	"context"

	"github.com/IQVO/payment-provider-simulator/internal/application/views"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
)

// IssueToken is the hosted-fields stand-in: it issues a payment-method token
// that names its test scenario. Tokens are self-describing, so nothing about
// them is stored besides the idempotent answer.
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
}

// Execute issues the token; an empty scenario means approve.
func (u IssueToken) Execute(ctx context.Context, in IssueTokenInput) (views.Answer, error) {
	sc, err := providertoken.ParseScenario(in.Scenario)
	if err != nil {
		return views.Answer{}, err
	}
	fp := fingerprint(string(sc))
	if in.Suffix != nil {
		if err := providertoken.ValidateSuffix(*in.Suffix); err != nil {
			return views.Answer{}, err
		}
		fp = fingerprint(string(sc), *in.Suffix)
	}
	return u.Once(ctx, "tokens", in.Key, fp, func(context.Context) (views.Answer, error) {
		suffix := ""
		if in.Suffix != nil {
			suffix = *in.Suffix
		} else {
			suffix = u.IDs.NewTokenSuffix()
		}
		return views.Answer{Kind: views.KindToken, Token: providertoken.Issue(sc, suffix), Scenario: string(sc)}, nil
	})
}
