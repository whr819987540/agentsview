package sync_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/sync"
)

// Parser version 198 required a fork's brain transcript to log the steps
// the fork copied from its parent. The CLI starts that transcript at the
// fork's first own step, so every fork fell back to the summary-mode SQLite
// decode. The upgrade must reparse the unchanged fork source and keep its
// identity and place in the parent.
func TestAntigravityCLIForkBrainTranscriptUpgradeReparsesUnchangedSource(t *testing.T) {
	t.Parallel()
	const (
		parentID        = "a1a1a1a1-0000-4000-8000-000000000001"
		childID         = "c2c2c2c2-0000-4000-8000-000000000002"
		parentSessionID = "antigravity-cli:" + parentID
		childSessionID  = "antigravity-cli:" + childID
		previousVersion = 198
	)
	type step struct {
		stepType int
		text     string
	}
	parentSteps := []step{
		{14, "parent first prompt about the build"},
		{15, "parent first answer about the build"},
		{14, "parent second prompt about the tests"},
		{15, "parent second answer about the tests"},
	}
	childSteps := append(slices.Clone(parentSteps),
		step{14, "child prompt that branches away"},
		step{15, "child answer on the new branch"})

	root := t.TempDir()
	convDir := filepath.Join(root, "conversations")
	require.NoError(t, os.MkdirAll(convDir, 0o755))
	writeConversation := func(id string, steps []step, refs [][]byte) {
		t.Helper()
		path := filepath.Join(convDir, id+".db")
		copyAntigravityCLITestSchemaTemplate(t, path)
		conn := openAntigravityCLITestDB(t, path)
		defer conn.Close()
		_, err := conn.ExecContext(t.Context(), `CREATE TABLE parent_references (
			idx integer, data blob, PRIMARY KEY (idx))`)
		require.NoError(t, err)
		for i, ref := range refs {
			_, err := conn.ExecContext(t.Context(),
				`INSERT INTO parent_references (idx, data) VALUES (?, ?)`,
				i, ref)
			require.NoError(t, err)
		}
		for i, s := range steps {
			insertAntigravityCLIStep(t, conn, i, s.stepType, s.text)
		}
	}
	// writeBrainTranscript logs steps[from:] at their own indexes, with text
	// that tells the brain decode apart from the SQLite one.
	writeBrainTranscript := func(id string, steps []step, from int) {
		t.Helper()
		var b strings.Builder
		for i, s := range steps[from:] {
			source, kind := "USER_EXPLICIT", "USER_INPUT"
			if s.stepType == 15 {
				source, kind = "MODEL", "PLANNER_RESPONSE"
			}
			line, err := json.Marshal(map[string]any{
				"step_index": from + i, "source": source, "type": kind,
				"status": "DONE", "created_at": fmt.Sprintf("2026-12-01T10:00:%02dZ", from+i),
				"content": "logged " + s.text,
			})
			require.NoError(t, err)
			b.Write(line)
			b.WriteByte('\n')
		}
		path := filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript.jsonl")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o600))
	}
	writeConversation(parentID, parentSteps, nil)
	writeBrainTranscript(parentID, parentSteps, 0)
	writeConversation(childID, childSteps,
		[][]byte{antigravityCLIForkReference(parentID, 3)})
	// The CLI starts a fork's brain transcript at its first own step.
	writeBrainTranscript(childID, childSteps, len(parentSteps))

	archivePath := filepath.Join(t.TempDir(), "archive.db")
	database, err := db.Open(t.Context(), archivePath)
	require.NoError(t, err)
	config := sync.EngineConfig{
		AgentDirs: map[parser.AgentType][]string{parser.AgentAntigravityCLI: {root}},
		Machine:   "local",
	}
	engine := sync.NewEngine(t.Context(), database, config)
	require.Equal(t, 2, engine.SyncAll(t.Context(), nil).Synced)
	before, err := database.GetSessionFull(t.Context(), childSessionID)
	require.NoError(t, err)
	require.Equal(t, parser.TranscriptFidelityFull, before.TranscriptFidelity)
	hashBefore, ok := database.GetSessionFileHash(t.Context(), childSessionID)
	require.True(t, ok)
	want := antigravityCLIMessageContents(fetchMessages(t, database, childSessionID))
	require.Equal(t, []string{
		"logged child prompt that branches away",
		"logged child answer on the new branch",
	}, want)
	engine.Close()
	require.NoError(t, database.Close())

	// Model an archive version 198 wrote: the fork stored from the
	// summary-mode SQLite decode, and the source files untouched.
	archive, err := sql.Open("sqlite3", archivePath)
	require.NoError(t, err)
	for i, s := range childSteps[len(parentSteps):] {
		_, err = archive.ExecContext(t.Context(),
			"UPDATE messages SET content = ?, content_length = ? WHERE session_id = ? AND ordinal = ?",
			s.text, len(s.text), childSessionID, i)
		require.NoError(t, err)
	}
	_, err = archive.ExecContext(t.Context(), "UPDATE sessions SET data_version = ?", previousVersion)
	require.NoError(t, err)
	_, err = archive.ExecContext(t.Context(),
		"UPDATE sessions SET transcript_fidelity = ? WHERE id = ?",
		parser.TranscriptFidelitySummary, childSessionID)
	require.NoError(t, err)
	_, err = archive.ExecContext(t.Context(), "PRAGMA user_version = 198")
	require.NoError(t, err)
	require.NoError(t, archive.Close())

	assert.Nil(t, db.ScopedDataVersionProviders(previousVersion, db.CurrentDataVersion()),
		"the fork's versions rebuild the whole archive, as agentsview switch expects")
	reopened, err := db.OpenIsolated(t.Context(), archivePath)
	require.NoError(t, err)
	defer func() { require.NoError(t, reopened.Close()) }()
	require.Equal(t, []string{
		"child prompt that branches away",
		"child answer on the new branch",
	}, antigravityCLIMessageContents(fetchMessages(t, reopened, childSessionID)))
	require.True(t, reopened.NeedsResync(), "the parser change must reach unchanged sources")
	upgraded := sync.NewEngine(t.Context(), reopened, config)
	defer upgraded.Close()
	stats, err := upgraded.SyncThenRun(t.Context(), false, nil, func(full bool) error {
		assert.True(t, full, "startup must select a full resync without an explicit request")
		return nil
	})
	require.NoError(t, err)
	require.False(t, stats.Aborted)
	require.Zero(t, stats.Failed)
	assert.False(t, reopened.NeedsResync())

	assert.Equal(t, want, antigravityCLIMessageContents(fetchMessages(t, reopened, childSessionID)))
	after, err := reopened.GetSessionFull(t.Context(), childSessionID)
	require.NoError(t, err)
	assert.Equal(t, parser.TranscriptFidelityFull, after.TranscriptFidelity)
	assert.Equal(t, before.ID, after.ID)
	assert.Equal(t, before.FilePath, after.FilePath)
	require.NotNil(t, after.ParentSessionID)
	assert.Equal(t, parentSessionID, *after.ParentSessionID)
	assert.Equal(t, "fork", after.RelationshipType)
	hashAfter, ok := reopened.GetSessionFileHash(t.Context(), childSessionID)
	require.True(t, ok)
	assert.Equal(t, hashBefore, hashAfter)
	assert.Equal(t, db.CurrentDataVersion(), reopened.GetSessionDataVersion(t.Context(), childSessionID))
	forkPoint, err := reopened.GetSessionForkPoint(t.Context(), childSessionID)
	require.NoError(t, err)
	assert.Equal(t, parentID+":3", forkPoint)
	placement, ok, err := reopened.LocateBranch(t.Context(), parentSessionID, forkPoint, "")
	require.NoError(t, err)
	require.True(t, ok, "the fork point names a stored parent message")
	assert.Equal(t, 3, placement.AfterOrdinal)
	page, err := reopened.ListSessions(t.Context(), db.SessionFilter{Limit: 10, IncludeChildren: true})
	require.NoError(t, err)
	assert.Len(t, page.Sessions, 2, "the upgrade must not create duplicate sessions")
}
