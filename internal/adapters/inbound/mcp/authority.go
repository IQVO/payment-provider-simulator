package mcp

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Authority levels (Agentic Standard v2, AS-1). Every registered tool declares
// exactly one of these in its Meta under authorityMetaKey; the fleet rule is
// .claude/rules/fleet/agent-authority.md. This surface has two L1 reads
// (list_scenarios, explain_payment) and one L3 write (mint_test_token).
// L2 and L4 are declared but unused on purpose: the fleet's pinned declaration
// shape is the SAME const ladder in every repo.
const (
	// authorityMetaKey is the tools/list _meta key carrying a tool's level.
	authorityMetaKey = "com.warehouse/authority"
	// authorityL1 reads facts and changes nothing.
	authorityL1 = "L1"
	// authorityL2 is a pure recommendation: computes a proposal, changes nothing.
	authorityL2 = "L2" //nolint:unused // fleet-pinned shape; no L2 tool on this surface
	// authorityL3 mutates state; a human approves the call, the caller is accountable.
	authorityL3 = "L3"
	// authorityL4 mutates state inside an envelope an ADR of this context
	// grants; no such ADR exists here.
	authorityL4 = "L4" //nolint:unused // fleet-pinned shape; no L4 tool on this surface
)

// authorityMeta is the Meta a tool registers to declare its authority level.
func authorityMeta(level string) mcp.Meta {
	return mcp.Meta{authorityMetaKey: level}
}
