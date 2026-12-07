package db

import (
	"testing"

	"go.kenn.io/agentsview/internal/parser"
)

func InstallDataVersionScopesForTest(scopes map[int][]parser.AgentType) func() {
	previous := dataVersionScopes
	dataVersionScopes = scopes
	return func() { dataVersionScopes = previous }
}

// ScopeForkRebuildForTest declares the fork's unscoped data versions
// scoped, with nothing to reparse, for one test. Upstream tests of in-place upgrades and
// schema repairs assume every version after the one they start from is
// scoped; the fork's full rebuild would replace the in-place upgrade they
// exercise. Do not call it from parallel tests: it swaps a package global.
func ScopeForkRebuildForTest(t *testing.T) {
	t.Helper()
	t.Cleanup(DeclareForkRebuildScopedForTest())
}
