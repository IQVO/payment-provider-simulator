// Package mcp is the inbound Model Context Protocol adapter: it exposes the
// payment provider simulator to developers and test agents as a second driving
// adapter over the same application-layer use cases the REST adapter uses. It
// is built on the official MCP Go SDK and served over Streamable HTTP only.
//
// Per docs/adr/0006-mcp-surface-for-test-agents.md the surface is three tools:
// list_scenarios and explain_payment (L1, read-only) and mint_test_token (L3,
// the one write: it issues a deterministic token under the Idempotency-Key
// semantics of POST /tokens). Authorizing, capturing, voiding, reducing,
// reauthorizing and refunding stay on REST: the surface never touches a hold.
// governance_test.go fails the build on a write seam referenced from this
// package. It depends inward on the application layer and the domain only,
// never on an outbound adapter or the REST adapter. The composition root
// (cmd/mcp) wires concrete repositories into the use cases. There is no auth
// of any kind (fleet-wide revert 2026-09-11): access control is the
// in-cluster ClusterIP boundary. Only tokens travel, never a card number.
package mcp

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serverName and serverVersion identify this server in the MCP initialize
// handshake.
const (
	serverName    = "payment-provider-simulator-mcp"
	serverVersion = "1.0.0"
)

// instructions is what an MCP client is told about this server at initialize.
const instructions = "Payment Provider Simulator of the retail network: the stand-in for the external payment provider, for developers and test agents. " +
	"Money never moves and only test tokens exist. A payment-method token tok_<scenario>[_<suffix>] names its scenario, so an authorization with it ends " +
	"the same way every time. Read the vocabulary with list_scenarios (approve, decline, timeout, expire-early, insufficient-funds, authentication-denied: what each does, the hold validity, the " +
	"decline code). Explain one authorization with explain_payment (its hold, then each capture and refund in order and the reauthorization that replaced " +
	"it, with the remaining amount). Mint a token with mint_test_token (L3, a person approves it; needs an idempotencyKey; the token is a pure function of " +
	"the scenario and the optional suffix; optional limits on currency, maximum amount and expiry make it a delegated test token that authorize, reauthorize and capture enforce). Authorizing, capturing, voiding, reducing, reauthorizing and refunding are REST operations of the simulator " +
	"and are not offered here."

// NewServer builds the MCP server for this bounded context with every tool
// registered.
func NewServer(deps Deps) *mcp.Server {
	server := mcp.NewServer(
		&mcp.Implementation{Name: serverName, Version: serverVersion},
		&mcp.ServerOptions{Instructions: instructions},
	)
	deps.registerTools(server)
	return server
}

// Handler returns the Streamable HTTP handler for the MCP server.
func Handler(server *mcp.Server) http.Handler {
	// Stateless (Agentic Standard v2, AS-4): no Mcp-Session-Id is issued, so
	// the server also answers the 2026-07-28 revision's per-request
	// handshake (server/discover) while legacy initialize clients keep
	// working. Nothing here relies on cross-call session state.
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true},
	)
}
