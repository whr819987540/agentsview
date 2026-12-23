package db

import (
	"maps"

	"go.kenn.io/agentsview/internal/parser"
)

// ForkRebuildDataVersion is the first data version of the fork's latest
// upstream merge. It has no scope declaration, so upgrading to it rebuilds the
// whole archive (see dataVersion in db.go). Upstream owns every number below
// it, including 198-205, which this fork's earlier builds stamped for their
// own parser changes. The fork's own later versions are unscoped too.
const ForkRebuildDataVersion = 257

// DeclareForkRebuildScopedForTest declares every unscoped version from
// ForkRebuildDataVersion through the current data version scoped, with
// nothing to reparse, until the returned func restores the previous
// declarations. Upstream tests of in-place upgrades in other packages assume
// every version after the one they start from is scoped; the fork's full
// rebuild would replace the in-place upgrade they exercise. It swaps a
// package global, so a caller must not run in parallel with other tests.
// Production code must never call it.
func DeclareForkRebuildScopedForTest() (restore func()) {
	previous := dataVersionScopes
	scopes := maps.Clone(previous)
	for version := ForkRebuildDataVersion; version <= dataVersion; version++ {
		if _, ok := scopes[version]; !ok {
			scopes[version] = []parser.AgentType{}
		}
	}
	dataVersionScopes = scopes
	return func() { dataVersionScopes = previous }
}
