package db

import (
	"maps"
	"testing"

	"go.kenn.io/agentsview/internal/parser"
)

var TranscriptContainsForTest = transcriptContains

func InstallDataVersionScopesForTest(scopes map[int][]parser.AgentType) func() {
	previous, previousSession, previousUsageOnly, previousUsageOnlyProviders := dataVersionScopes, dataVersionSessionScopes, dataVersionUsageOnlyScopes, dataVersionUsageOnlyProviders
	dataVersionScopes = scopes
	dataVersionSessionScopes = nil
	dataVersionUsageOnlyScopes = nil
	dataVersionUsageOnlyProviders = nil
	return func() {
		dataVersionScopes, dataVersionSessionScopes, dataVersionUsageOnlyScopes, dataVersionUsageOnlyProviders = previous, previousSession, previousUsageOnly, previousUsageOnlyProviders
	}
}

// EmptyDataVersionScopesAfterForTest keeps the real scopes and conditions but
// makes every version after the given one reparse nothing, so a test of one
// version's scope does not break when a later version is added.
func EmptyDataVersionScopesAfterForTest(version int) func() {
	previous, previousUsageOnlyProviders := dataVersionScopes, dataVersionUsageOnlyProviders
	scopes := maps.Clone(dataVersionScopes)
	usageOnlyProviders := maps.Clone(dataVersionUsageOnlyProviders)
	for later := version + 1; later <= dataVersion; later++ {
		scopes[later] = []parser.AgentType{}
		delete(usageOnlyProviders, later)
	}
	dataVersionScopes = scopes
	dataVersionUsageOnlyProviders = usageOnlyProviders
	return func() {
		dataVersionScopes = previous
		dataVersionUsageOnlyProviders = previousUsageOnlyProviders
	}
}

func InstallDataVersionSessionScopesForTest(scopes map[int]string) func() {
	previous := dataVersionSessionScopes
	dataVersionSessionScopes = scopes
	return func() { dataVersionSessionScopes = previous }
}

// ScopeForkRebuildForTest declares the fork's unscoped data versions scoped,
// with nothing to reparse, for one test. Upstream tests of in-place upgrades
// and schema repairs assume every version after the one they start from is
// scoped; the fork's full rebuild would replace the in-place upgrade they
// exercise. A test that calls it must not call t.Parallel, even where
// upstream's version of the test does: it swaps a package global.
func ScopeForkRebuildForTest(t *testing.T) {
	t.Helper()
	t.Cleanup(DeclareForkRebuildScopedForTest())
}
