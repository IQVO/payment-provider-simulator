package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// registerTools adds the three tools: list_scenarios and explain_payment are
// L1 reads, mint_test_token is the one L3 write (docs/adr/0006). The
// annotation literals are inlined per tool so the fleet's static authority
// sensor can read them; the level is declared under com.warehouse/authority.
func (d Deps) registerTools(server *mcp.Server) {
	d.registerListScenarios(server)
	d.registerExplainPayment(server)
	d.registerMintTestToken(server)
}

// addTool registers one tool. A handler error is returned to the SDK as the
// handler's error, which the SDK turns into an isError tool result (never a
// transport/protocol failure), carrying the error text.
func addTool[In, Out any](
	server *mcp.Server,
	tool *mcp.Tool,
	handle func(context.Context, In) (Out, error),
) {
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, err := handle(ctx, in)
		if err != nil {
			var zero Out
			return nil, zero, err
		}
		return nil, out, nil
	})
}
