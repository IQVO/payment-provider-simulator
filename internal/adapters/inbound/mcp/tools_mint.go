package mcp

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
	"github.com/IQVO/payment-provider-simulator/internal/domain/shared"
)

// maxIdempotencyKeyLen is the longest Idempotency-Key the REST adapter takes.
const maxIdempotencyKeyLen = 128

type mintInput struct {
	Scenario       string `json:"scenario" jsonschema:"the scenario the token selects: approve, decline, timeout or expire-early (see list_scenarios)"`
	Suffix         string `json:"suffix,omitempty" jsonschema:"optional tail that makes the token your own, e.g. saga-7 gives tok_decline_saga-7; omitted means the bare tok_<scenario>; a-z, 0-9 and '-' only, at most 32 characters and 12 digits"`
	IdempotencyKey string `json:"idempotencyKey" jsonschema:"1-128 printable ASCII characters; send a fresh key for a new request and the SAME key when retrying the same request: a retry returns the first answer, the same key with other arguments is refused"`
}

type mintView struct {
	Token    string `json:"token"`
	Scenario string `json:"scenario"`
	Suffix   string `json:"suffix,omitempty"`
	Outcome  string `json:"outcome"`
	Replayed bool   `json:"replayed"`
}

func (d Deps) registerMintTestToken(server *mcp.Server) {
	closedWorld, notDestructive := false, false
	addTool(server, &mcp.Tool{
		Name: "mint_test_token",
		Description: "Mint a deterministic test payment-method token tok_<scenario>[_<suffix>] for a scenario (approve, decline, timeout or expire-early; " +
			"see list_scenarios). The token is a pure function of the scenario and the optional suffix, built by the same constructor as POST /tokens, " +
			"so every authorization with it ends the same way. Only tokens exist here: a card number is never accepted, and a suffix that could carry " +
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
	answer, err := d.IssueToken.Execute(ctx, usecases.IssueTokenInput{Key: in.IdempotencyKey, Scenario: in.Scenario, Suffix: &in.Suffix})
	if err != nil {
		return mintView{}, mapError(ctx, err)
	}
	sc, err := providertoken.ParseScenario(answer.Scenario)
	if err != nil {
		return mintView{}, mapError(ctx, err)
	}
	return mintView{Token: answer.Token, Scenario: answer.Scenario, Suffix: in.Suffix, Outcome: string(sc.Outcome()), Replayed: answer.Replayed}, nil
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
