package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/IQVO/payment-provider-simulator/internal/domain/providertoken"
)

// noInput is the input of a tool without arguments.
type noInput struct{}

// scenarioView is one entry of the scenario vocabulary, read from the domain
// (providertoken) at call time: nothing here restates the table.
type scenarioView struct {
	Name                string `json:"name"`
	Outcome             string `json:"outcome"`
	Description         string `json:"description"`
	ExampleToken        string `json:"exampleToken"`
	HoldValiditySeconds *int64 `json:"holdValiditySeconds,omitempty"`
	DeclineCode         string `json:"declineCode,omitempty"`
}

type scenariosView struct {
	Format     string         `json:"tokenFormat"`
	SuffixRule string         `json:"suffixRule"`
	Scenarios  []scenarioView `json:"scenarios"`
}

func (d Deps) registerListScenarios(server *mcp.Server) {
	closedWorld := false
	addTool(server, &mcp.Tool{
		Name: "list_scenarios",
		Description: "List the deterministic test scenarios of the payment provider simulator: a payment-method token tok_<scenario>[_<suffix>] names " +
			"its scenario, so a token always behaves the same way. Per scenario: its outcome (hold, declined or timeout), what it does, an example " +
			"token, the hold validity in seconds for the scenarios that place a hold and the decline code for the one that declines. Also the token " +
			"format and the rule a chosen suffix follows. Read-only; takes no arguments.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listScenarios)
}

func (Deps) listScenarios(_ context.Context, _ noInput) (scenariosView, error) {
	out := scenariosView{
		Format:     "tok_<scenario>[_<suffix>]",
		SuffixRule: providertoken.SuffixRule(),
	}
	for _, sc := range providertoken.All() {
		v := scenarioView{
			Name: string(sc), Outcome: string(sc.Outcome()), Description: sc.Description(), ExampleToken: providertoken.Issue(sc, ""),
		}
		if sc.Outcome() == providertoken.OutcomeHold {
			seconds := int64(sc.HoldValidity().Seconds())
			v.HoldValiditySeconds = &seconds
		}
		if sc.Outcome() == providertoken.OutcomeDeclined {
			v.DeclineCode = providertoken.DeclineCode
		}
		out.Scenarios = append(out.Scenarios, v)
	}
	return out, nil
}
