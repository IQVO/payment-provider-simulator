package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	inboundmcp "github.com/IQVO/payment-provider-simulator/internal/adapters/inbound/mcp"
	"github.com/IQVO/payment-provider-simulator/internal/adapters/outbound/memory"
	"github.com/IQVO/payment-provider-simulator/internal/application/usecases"
)

// now is the fixture's fixed "now".
var now = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

// harness is a connected in-memory MCP client over the real server wired to
// the real use cases over the in-memory test doubles, exactly as cmd/mcp wires
// them (minus Postgres). The write use cases of the REST adapter exist ONLY
// here, to seed holds the way POST /authorizations would; the MCP surface
// itself reaches none of them.
type harness struct {
	session *sdk.ClientSession
	deps    usecases.Deps
	clock   *memory.Clock
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	store := memory.NewStore()
	clock := memory.NewClock(now)
	d := usecases.Deps{
		UoW: memory.NewUnitOfWork(store), Authorizations: memory.NewAuthorizations(store), TokenLimits: memory.NewTokenLimits(store),
		Idempotency: memory.NewIdempotency(store), Clock: clock, IDs: &memory.IDs{},
	}
	// The MCP side gets NO id generator: its only write mints a token that is a
	// pure function of its arguments, so reaching the generator would panic.
	mcpDeps := d
	mcpDeps.IDs = nil
	return &harness{
		session: connectSession(t, serverDeps(mcpDeps)),
		deps:    d, clock: clock,
	}
}

func serverDeps(d usecases.Deps) inboundmcp.Deps {
	return inboundmcp.Deps{GetAuthorization: usecases.GetAuthorization{Deps: d}, IssueToken: usecases.IssueToken{Deps: d}}
}

func connectSession(t *testing.T, deps inboundmcp.Deps) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	serverSession, err := inboundmcp.NewServer(deps).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	client := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// seedHold places a hold of amount EUR under the approve scenario through the
// REST write use case and returns its id.
func (h *harness) seedHold(t *testing.T, key string, amount int64) string {
	return h.seedHoldWith(t, key, "tok_approve", amount)
}

func (h *harness) seedHoldWith(t *testing.T, key, token string, amount int64) string {
	t.Helper()
	a, err := usecases.Authorize{Deps: h.deps}.Execute(context.Background(), usecases.AuthorizeInput{
		Key: key, AmountMinor: amount, Currency: "EUR", PaymentMethodToken: token, Reference: "cs-1",
	})
	if err != nil {
		t.Fatalf("seed authorize: %v", err)
	}
	return a.ID
}

// call invokes a tool and fails the test on a TRANSPORT/protocol error;
// tool-level failures come back as res.IsError.
func call(t *testing.T, session *sdk.ClientSession, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: transport/protocol error (want a tool result): %v", name, err)
	}
	return res
}

// ok calls a tool, requires success, and returns its structured content.
func (h *harness) ok(t *testing.T, name string, args map[string]any) map[string]any {
	t.Helper()
	res := call(t, h.session, name, args)
	if res.IsError {
		t.Fatalf("%s returned a tool error: %s", name, text(res))
	}
	sc, isMap := res.StructuredContent.(map[string]any)
	if !isMap {
		t.Fatalf("%s: structured content = %#v, want an object", name, res.StructuredContent)
	}
	// go-sdk 1.9 decodes the structured content with json.Number; the tests
	// compare numbers as float64, like any JSON client of the wire format
	out := map[string]any{}
	raw, err := json.Marshal(sc)
	if err != nil {
		t.Fatalf("%s: re-marshal structured content: %v", name, err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: re-decode structured content: %v", name, err)
	}
	return out
}

// failWith calls a tool and requires an isError result whose text starts with
// the slug want.
func failWith(t *testing.T, session *sdk.ClientSession, name string, args map[string]any, want string) {
	t.Helper()
	res := call(t, session, name, args)
	if !res.IsError {
		t.Fatalf("%s: expected an isError tool result, got %#v", name, res.StructuredContent)
	}
	if got := text(res); !strings.HasPrefix(got, want+": ") {
		t.Fatalf("%s: error text %q does not start with %q", name, got, want+": ")
	}
}

func text(res *sdk.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, isText := c.(*sdk.TextContent); isText {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}
