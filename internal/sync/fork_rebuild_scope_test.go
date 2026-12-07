package sync

import (
	"testing"

	"go.kenn.io/agentsview/internal/db"
)

// scopeForkRebuildForTest declares the fork's full-rebuild data versions
// scoped, with nothing to reparse, for one test. Upstream tests of in-place
// upgrades assume every version after the one they start from is scoped;
// this fork leaves db.ForkRebuildDataVersion and its own later versions
// unscoped so that upgrading to them rebuilds the whole archive, which would
// replace the in-place upgrade the test exercises. The declaration swaps a package global, so a test that
// calls this must not call t.Parallel.
func scopeForkRebuildForTest(t *testing.T) {
	t.Helper()
	t.Cleanup(db.DeclareForkRebuildScopedForTest())
}
