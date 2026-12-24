package mcp

import (
	"context"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/application/views"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// maxIdempotencyKeyLen is the longest Idempotency-Key the REST adapter takes.
const maxIdempotencyKeyLen = 128

type mintInput struct {
	Scenario       string       `json:"scenario" jsonschema:"the scenario the token selects (see list_scenarios): approve, decline, timeout, expire-early, insufficient-funds or authentication-denied"`
	Suffix         string       `json:"suffix,omitempty" jsonschema:"optional tail that makes the token your own, e.g. saga-7 gives tok_decline_saga-7; omitted means the bare tok_<scenario>; a-z, 0-9 and '-' only, at most 32 characters and 12 digits"`
	Limits         *limitsInput `json:"limits,omitempty" jsonschema:"optional limits that make this a delegated test token (like a Stripe shared payment token): authorize, reauthorize and capture refuse what breaks them with the final decline TOKEN_LIMIT_EXCEEDED. Only for the scenarios that place a hold (approve, expire-early). Omitted means no limits, today's token"`
	IdempotencyKey string       `json:"idempotencyKey" jsonschema:"1-128 printable ASCII characters; send a fresh key for a new request and the SAME key when retrying the same request: a retry returns the first answer, the same key with other arguments is refused"`
}

// limitsInput is the optional `limits` argument, the same shape as the
// `limits` member of POST /tokens.
type limitsInput struct {
	Currency         string `json:"currency,omitempty" jsonschema:"optional ISO 4217 code, three upper-case letters, e.g. BRL: the only currency the token may be used in"`
	MaxAmountMinor   int64  `json:"maxAmountMinor,omitempty" jsonschema:"optional integer, in minor units (5000 is 50.00): the largest amount one authorization, reauthorization or capture may ask; needs currency"`
	ExpiresInSeconds int64  `json:"expiresInSeconds,omitempty" jsonschema:"optional integer, 1 to 2678400 (31 days): how long after the mint the token stays usable"`
}

// limitsView is what the mint answers about the limits it recorded.
type limitsView struct {
	Currency         string     `json:"currency,omitempty"`
	MaxAmountMinor   int64      `json:"maxAmountMinor,omitempty"`
	ExpiresInSeconds int64      `json:"expiresInSeconds,omitempty"`
	ExpiresAt        *time.Time `json:"expiresAt,omitempty"`
}

type mintView struct {
	Token    string      `json:"token"`
	Scenario string      `json:"scenario"`
	Suffix   string      `json:"suffix,omitempty"`
	Outcome  string      `json:"outcome"`
	Limits   *limitsView `json:"limits,omitempty"`
	Replayed bool        `json:"replayed"`
}

func (d Deps) registerMintTestToken(server *mcp.Server) {
	closedWorld, notDestructive := false, false
	addTool(server, &mcp.Tool{
		Name: "mint_test_token",
		Description: "Mint a deterministic test payment-method token tok_<scenario>[_<suffix>] for a scenario (approve, decline, timeout, expire-early, insufficient-funds or authentication-denied; " +
			"see list_scenarios). The token is a pure function of the scenario and the optional suffix, built by the same constructor as POST /tokens, " +
			"so every authorization with it ends the same way. Optional limits (currency, maxAmountMinor, expiresInSeconds) make it a delegated test token: " +
			"they are recorded under the token, so authorize, reauthorize and capture refuse a request above the maximum, in another currency or after the expiry " +
			"with the final decline TOKEN_LIMIT_EXCEEDED naming the limit; the first mint of a token fixes its limits and minting it again with other limits is refused " +
			"with validation-failed. Only tokens exist here: a card number is never accepted, and a suffix that could carry " +
			"one is refused. Needs an idempotencyKey: retry with the same key and arguments to get the same token (replayed=true), the same key with " +
			"other arguments is refused with idempotency-key-reused. An unknown scenario fails with validation-failed. L3: a person approves the call.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &notDestructive, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL3),
	}, d.mintTestToken)
}

func (d Deps) mintTestToken(ctx context.Context, in mintInput) (mintView, error) {
	if err := validateIdempotencyKey(in.IdempotencyKey); err != nil {
		return mintView{}, mapError(ctx, err)
	}
	if in.Scenario == "" {
		return mintView{}, mapError(ctx, shared.Validation("scenario is required: one of %s", scenarioList()))
	}
	// A refused scenario or suffix is answered before the key is claimed (the
	// use case validates both first), so a refused request leaves the key free.
	if _, err := providertoken.ParseScenario(in.Scenario); err != nil {
		return mintView{}, mapError(ctx, err)
	}
	input := usecases.IssueTokenInput{Key: in.IdempotencyKey, Scenario: in.Scenario, Suffix: &in.Suffix}
	if in.Limits != nil {
		input.Limits = &providertoken.Limits{Currency: in.Limits.Currency, MaxAmountMinor: in.Limits.MaxAmountMinor, ExpiresInSeconds: in.Limits.ExpiresInSeconds}
	}
	answer, err := d.IssueToken.Execute(ctx, input)
	if err != nil {
		return mintView{}, mapError(ctx, err)
	}
	sc, err := providertoken.ParseScenario(answer.Scenario)
	if err != nil {
		return mintView{}, mapError(ctx, err)
	}
	return mintView{Token: answer.Token, Scenario: answer.Scenario, Suffix: in.Suffix, Outcome: string(sc.Outcome()), Limits: limitsOf(answer.Limits), Replayed: answer.Replayed}, nil
}

func limitsOf(l *views.TokenLimits) *limitsView {
	if l == nil {
		return nil
	}
	out := &limitsView{Currency: l.Currency, MaxAmountMinor: l.MaxAmountMinor, ExpiresInSeconds: l.ExpiresInSeconds}
	if !l.ExpiresAt.IsZero() {
		out.ExpiresAt = &l.ExpiresAt
	}
	return out
}

// validateIdempotencyKey applies the rule of the REST Idempotency-Key header:
// 1-128 printable ASCII characters (an empty key is the use case's own
// idempotency-key-required refusal).
func validateIdempotencyKey(key string) error {
	if key == "" {
		return usecases.ErrIdempotencyKeyRequired
	}
	if len(key) > maxIdempotencyKeyLen {
		return errKeyInvalid
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] > 0x7e {
			return errKeyInvalid
		}
	}
	return nil
}

func scenarioList() string {
	names := make([]string, 0, len(providertoken.All()))
	for _, sc := range providertoken.All() {
		names = append(names, string(sc))
	}
	return strings.Join(names, ", ")
}
