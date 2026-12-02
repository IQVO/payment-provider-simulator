package mcp

import (
	"context"

	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
	"github.com/IQVO/payment-provider-simulator/internal/application/views"
)

// HoldReader is the read use case of GET /authorizations/{id}:
// usecases.GetAuthorization implements it. cmd/mcp wires it over the
// read-only Postgres pool, so the L1 tools cannot write whatever they call.
type HoldReader interface {
	Execute(ctx context.Context, id string) (views.Hold, error)
}

// TokenMinter is the use case of POST /tokens: usecases.IssueToken implements
// it. It is the ONLY write this adapter reaches (the L3 mint_test_token), and
// it runs under the Idempotency-Key semantics of the REST adapter.
type TokenMinter interface {
	Execute(ctx context.Context, in usecases.IssueTokenInput) (views.Answer, error)
}

var (
	_ HoldReader  = usecases.GetAuthorization{}
	_ TokenMinter = usecases.IssueToken{}
)

// Deps is everything the MCP tools need, injected by the composition root.
type Deps struct {
	GetAuthorization HoldReader
	IssueToken       TokenMinter
}
