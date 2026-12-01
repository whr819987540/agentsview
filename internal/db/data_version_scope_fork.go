package db

import (
	"maps"

	"go.kenn.io/agentsview/internal/parser"
)

// ForkRebuildDataVersion is the data version this fork leaves without a
// scope declaration, so that upgrading to it rebuilds the whole archive (see
// dataVersion in db.go).
const ForkRebuildDataVersion = 198

// DeclareForkRebuildScopedForTest declares ForkRebuildDataVersion scoped,
// with nothing to reparse, until the returned func restores the previous
// declarations. Upstream tests of in-place upgrades in other packages assume
// every version after the one they start from is scoped; the fork's full
// rebuild would replace the in-place upgrade they exercise. It swaps a
// package global, so a caller must not run in parallel with other tests.
// Production code must never call it.
func DeclareForkRebuildScopedForTest() (restore func()) {
	previous := dataVersionScopes
	scopes := maps.Clone(previous)
	scopes[ForkRebuildDataVersion] = []parser.AgentType{}
	dataVersionScopes = scopes
	return func() { dataVersionScopes = previous }
}
