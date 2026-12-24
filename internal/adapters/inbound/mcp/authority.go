package mcp

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Agentic Standard v2 (AS-1): every tool this server registers declares
// exactly one authority level in its Meta under authorityMetaKey
// (docs/adr/0020). The levels are the strings L1..L4: L1 reads facts, L2 is a
// read-only recommendation, L3 mutates state, L4 is an autonomous write with
// no human gate. This server is read-only by construction (docs/adr/0006):
// every tool is L1, nothing here recommends and NO ADR grants L3 or L4, so
// only the one level in use is declared as a constant — the repo's unused
// checker fails on dead ones.
const (
	// authorityMetaKey is the tools/list _meta key carrying a tool's level.
	authorityMetaKey = "com.warehouse/authority"
	// authorityL1 reads facts and changes nothing.
	authorityL1 = "L1"
)

// authorityMeta is the Meta a tool registers to declare its authority level.
// The level is a declaration for callers and reviewers, not access control:
// the surface stays unauthenticated like REST (fleet-wide revert 2026-09-11).
func authorityMeta(level string) mcp.Meta { return mcp.Meta{authorityMetaKey: level} }
