package rawderive

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/parser"
)

func TestProviderParserHostedAntigravityCLI(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sqlite bool
		nested bool
	}{
		{name: "implicit/standalone"},
		{name: "implicit/T3 instance", nested: true},
		{name: "SQLite/standalone", sqlite: true},
		{name: "SQLite/T3 instance", sqlite: true, nested: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlite, nested := tc.sqlite, tc.nested
			configured := t.TempDir()
			root := configured
			if nested {
				configured = filepath.Join(configured, "providers", "antigravity")
				root = filepath.Join(configured, "aaaaaaaaaaaaaaaa", "antigravity-acp")
			}
			const id = "11111111-2222-3333-4444-555555555551"
			primary := filepath.Join(root, "implicit", id+".pb")
			if sqlite {
				primary = filepath.Join(root, "conversations", id+".db")
				require.NoError(t, os.MkdirAll(filepath.Dir(primary), 0o700))
				db, err := sql.Open("sqlite3", primary)
				require.NoError(t, err)
				_, err = db.ExecContext(t.Context(), `CREATE TABLE steps(idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, has_subtrajectory NUMERIC, metadata BLOB, error_details BLOB, permissions BLOB, task_details BLOB, render_info BLOB, step_payload BLOB, step_format INTEGER); INSERT INTO steps(idx,step_type,step_payload) VALUES (0,14,X'0001')`)
				require.NoError(t, err)
				require.NoError(t, db.Close())
				writePiDeriveFixture(t, filepath.Join(root, "conversations", id+".trajectory.json"), `{"trajectoryId":"traj","cascadeId":"`+id+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"STATUS_COMPLETED","metadata":{"createdAt":"2026-06-10T20:40:00Z"},"userInput":{"userResponse":"archive this conversation"}},{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"STATUS_COMPLETED","metadata":{"createdAt":"2026-06-10T20:41:00Z"},"plannerResponse":{"response":"archived","toolCalls":[{"name":"run_command","argumentsJson":"{\"command\":\"ls\"}","id":"tc-1"}]}}]}`)
			}
			if !sqlite {
				writePiDeriveFixture(t, primary, "synthetic encrypted placeholder")
			}
			writePiDeriveFixture(t, filepath.Join(root, "brain", id, "task.md"), "# Archive the conversation\nKeep the transcript available.")
			writePiDeriveFixture(t, filepath.Join(root, "history.jsonl"), `{"display":"archive this conversation","timestamp":1779000000000,"conversationId":"`+id+`"}`+"\n")
			summaries, err := sql.Open("sqlite3", filepath.Join(root, parser.AntigravitySummariesDBName))
			require.NoError(t, err)
			_, err = summaries.ExecContext(t.Context(), `PRAGMA journal_mode=WAL; CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY, workspace_uris TEXT, parent_conversation_id TEXT, title TEXT); INSERT INTO conversation_summaries VALUES (?, '["file:///work/summary-project"]', '11111111-2222-3333-4444-555555555552', 'Archive this session'), ('other', '["file:///work/other"]', '', 'Other title')`, id)
			require.NoError(t, err)
			t.Cleanup(func() { summaries.Close() })
			provider, ok := parser.NewProvider(parser.AgentAntigravityCLI, parser.ProviderConfig{Roots: []string{configured}, Machine: "collector"})
			require.True(t, ok)
			ordinary, err := provider.Discover(t.Context())
			require.NoError(t, err)
			require.Len(t, ordinary, 1)
			local, err := provider.Parse(parser.WithoutFilesystemProjectDiscovery(t.Context()), parser.ParseRequest{Source: ordinary[0]})
			require.NoError(t, err)
			require.Len(t, local.Results, 1)
			raw, err := parser.DiscoverRawCaptureSources(t.Context(), provider)
			require.NoError(t, err)
			require.Len(t, raw.Sources, 1)
			manifest, objects := manifestFromCapturePlan(t, parser.AgentAntigravityCLI, provider, raw.Sources[0])
			require.NoError(t, summaries.Close())
			require.NoError(t, os.RemoveAll(configured))
			hosted := derivePiManifest(t, manifest, objects)
			require.Len(t, hosted.Outcome.Results, 1)
			if sqlite {
				assert.True(t, hosted.Outcome.ForceReplace)
			}
			got := hosted.Outcome.Results[0].Result
			assert.Equal(t, local.Results[0].Result.Messages, got.Messages)
			assert.Equal(t, local.Results[0].Result.UsageEvents, got.UsageEvents)
			expected := local.Results[0].Result.Session
			assert.Equal(t, "summary_project", expected.Project)
			if sqlite {
				assert.Equal(t, "Archive this session", expected.SessionName)
			}
			assert.Equal(t, "antigravity-cli:11111111-2222-3333-4444-555555555552", expected.ParentSessionID)
			expected.Machine = got.Session.Machine
			expected.File = got.Session.File
			assert.Equal(t, expected, got.Session)
			assert.Equal(t, primary, got.Session.File.Path)
		})
	}
}

func TestProviderParserHostedAntigravityCLIMultiHopForkWorkspace(t *testing.T) {
	t.Parallel()
	const (
		rootID = "11111111-2222-4333-8444-5555555555a1"
		midID  = "11111111-2222-4333-8444-5555555555b2"
		leafID = "11111111-2222-4333-8444-5555555555c3"
	)
	encodeForkRef := func(parentID string, step byte) []byte {
		out := []byte{0x10, step, 0x28, 0x02, 0x32, byte(len(parentID))}
		return append(out, []byte(parentID)...)
	}
	writeConvDB := func(t *testing.T, root, id string, parentRef []byte) string {
		t.Helper()
		path := filepath.Join(root, "conversations", id+".db")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		db, err := sql.Open("sqlite3", path)
		require.NoError(t, err)
		defer db.Close()
		_, err = db.ExecContext(t.Context(), `CREATE TABLE steps(idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, has_subtrajectory NUMERIC, metadata BLOB, error_details BLOB, permissions BLOB, task_details BLOB, render_info BLOB, step_payload BLOB, step_format INTEGER); INSERT INTO steps(idx,step_type,step_payload) VALUES (0,14,X'0001')`)
		require.NoError(t, err)
		if parentRef != nil {
			_, err = db.ExecContext(t.Context(), `CREATE TABLE parent_references(idx INTEGER PRIMARY KEY, data BLOB); INSERT INTO parent_references(idx, data) VALUES (0, ?)`, parentRef)
			require.NoError(t, err)
		}
		return path
	}

	root := t.TempDir()
	writeConvDB(t, root, rootID, nil)
	writeConvDB(t, root, midID, encodeForkRef(rootID, 1))
	leafPath := writeConvDB(t, root, leafID, encodeForkRef(midID, 1))
	writePiDeriveFixture(t, filepath.Join(root, "conversations", leafID+".trajectory.json"), `{"trajectoryId":"traj","cascadeId":"`+leafID+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"STATUS_COMPLETED","metadata":{"createdAt":"2026-06-10T20:40:00Z"},"userInput":{"userResponse":"root prompt"}},{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"STATUS_COMPLETED","metadata":{"createdAt":"2026-06-10T20:41:00Z"},"plannerResponse":{"response":"root answer"}},{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"STATUS_COMPLETED","metadata":{"createdAt":"2026-06-10T20:42:00Z"},"userInput":{"userResponse":"leaf question"}},{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"STATUS_COMPLETED","metadata":{"createdAt":"2026-06-10T20:43:00Z"},"plannerResponse":{"response":"leaf answer"}}]}`)

	// Only rootID carries a workspace entry; midID and leafID have none.
	summaries, err := sql.Open("sqlite3", filepath.Join(root, parser.AntigravitySummariesDBName))
	require.NoError(t, err)
	_, err = summaries.ExecContext(t.Context(), `CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY, workspace_uris TEXT, parent_conversation_id TEXT, title TEXT); INSERT INTO conversation_summaries VALUES (?, '["file:///work/multi-hop-demo"]', '', 'Root session')`, rootID)
	require.NoError(t, err)
	require.NoError(t, summaries.Close())

	provider, ok := parser.NewProvider(parser.AgentAntigravityCLI, parser.ProviderConfig{Roots: []string{root}, Machine: "collector"})
	require.True(t, ok)

	ordinary, err := provider.Discover(t.Context())
	require.NoError(t, err)
	var leafOrdinary parser.SourceRef
	for _, s := range ordinary {
		if s.DisplayPath == leafPath {
			leafOrdinary = s
			break
		}
	}
	require.Equal(t, leafPath, leafOrdinary.DisplayPath)
	local, err := provider.Parse(parser.WithoutFilesystemProjectDiscovery(t.Context()), parser.ParseRequest{Source: leafOrdinary})
	require.NoError(t, err)
	require.Len(t, local.Results, 1)
	assert.Equal(t, "multi_hop_demo", local.Results[0].Result.Session.Project)

	raw, err := parser.DiscoverRawCaptureSources(t.Context(), provider)
	require.NoError(t, err)
	var leafRaw parser.SourceRef
	for _, s := range raw.Sources {
		if s.Key == leafPath {
			leafRaw = s
			break
		}
	}
	require.Equal(t, leafPath, leafRaw.Key)

	manifest, objects := manifestFromCapturePlan(t, parser.AgentAntigravityCLI, provider, leafRaw)
	require.NoError(t, os.RemoveAll(root))

	hosted := derivePiManifest(t, manifest, objects)
	require.Len(t, hosted.Outcome.Results, 1)
	got := hosted.Outcome.Results[0].Result
	assert.Equal(t, "antigravity-cli:"+leafID, got.Session.ID)
	assert.Equal(t, "antigravity-cli:"+midID, got.Session.ParentSessionID)
	assert.Equal(t, parser.RelFork, got.Session.RelationshipType)
	assert.Equal(t, "multi_hop_demo", got.Session.Project)
	assert.Equal(t, "/work/multi-hop-demo", got.Session.Cwd)
	assert.Equal(t, local.Results[0].Result.Messages, got.Messages)
}

func TestProviderParserHostedAntigravityCLIMultiHopForkWALAndMaxHops(t *testing.T) {
	t.Parallel()
	// Exact maxAntigravityForkHops (8) chain: hop0 (root) <- hop1 <- ... <- hop8 (leaf).
	// Intermediate ancestors hop7 and hop1 hold their parent_references rows ONLY in
	// uncheckpointed SQLite WAL files, which Materializer must make readable inside
	// the read-only materialization directory.
	ids := []string{
		"11111111-2222-4333-8444-5555555555d0",
		"11111111-2222-4333-8444-5555555555d1",
		"11111111-2222-4333-8444-5555555555d2",
		"11111111-2222-4333-8444-5555555555d3",
		"11111111-2222-4333-8444-5555555555d4",
		"11111111-2222-4333-8444-5555555555d5",
		"11111111-2222-4333-8444-5555555555d6",
		"11111111-2222-4333-8444-5555555555d7",
		"11111111-2222-4333-8444-5555555555d8",
	}
	encodeForkRef := func(parentID string, step byte) []byte {
		out := []byte{0x10, step, 0x28, 0x02, 0x32, byte(len(parentID))}
		return append(out, []byte(parentID)...)
	}
	createBaseDB := func(t *testing.T, root, id string) string {
		t.Helper()
		path := filepath.Join(root, "conversations", id+".db")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		db, err := sql.Open("sqlite3", path)
		require.NoError(t, err)
		defer db.Close()
		_, err = db.ExecContext(t.Context(), `CREATE TABLE steps(idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, has_subtrajectory NUMERIC, metadata BLOB, error_details BLOB, permissions BLOB, task_details BLOB, render_info BLOB, step_payload BLOB, step_format INTEGER); INSERT INTO steps(idx,step_type,step_payload) VALUES (0,14,X'0001'); CREATE TABLE parent_references(idx INTEGER PRIMARY KEY, data BLOB)`)
		require.NoError(t, err)
		return path
	}

	root := t.TempDir()
	var openWALs []*sql.DB
	closeWALs := func() {
		for _, db := range openWALs {
			_ = db.Close()
		}
		openWALs = nil
	}
	t.Cleanup(closeWALs)

	// hop0 has no parent_references rows.
	createBaseDB(t, root, ids[0])
	for i := 1; i < len(ids); i++ {
		path := createBaseDB(t, root, ids[i])
		ref := encodeForkRef(ids[i-1], 1)
		if i == 1 || i == 7 {
			// Write parent_references ONLY into an uncheckpointed -wal file.
			walDB, err := sql.Open("sqlite3", path)
			require.NoError(t, err)
			openWALs = append(openWALs, walDB)
			_, err = walDB.ExecContext(t.Context(), `PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;`)
			require.NoError(t, err)
			_, err = walDB.ExecContext(t.Context(), `INSERT INTO parent_references(idx, data) VALUES (0, ?)`, ref)
			require.NoError(t, err)
			info, err := os.Stat(path + "-wal")
			require.NoError(t, err)
			require.Positive(t, info.Size())
			continue
		}
		db, err := sql.Open("sqlite3", path)
		require.NoError(t, err)
		_, err = db.ExecContext(t.Context(), `INSERT INTO parent_references(idx, data) VALUES (0, ?)`, ref)
		require.NoError(t, err)
		require.NoError(t, db.Close())
	}
	leafID := ids[len(ids)-1]
	leafPath := filepath.Join(root, "conversations", leafID+".db")
	writePiDeriveFixture(t, filepath.Join(root, "conversations", leafID+".trajectory.json"), `{"trajectoryId":"traj","cascadeId":"`+leafID+`","steps":[{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"STATUS_COMPLETED","metadata":{"createdAt":"2026-06-10T20:40:00Z"},"userInput":{"userResponse":"root prompt"}},{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"STATUS_COMPLETED","metadata":{"createdAt":"2026-06-10T20:41:00Z"},"plannerResponse":{"response":"root answer"}},{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"STATUS_COMPLETED","metadata":{"createdAt":"2026-06-10T20:42:00Z"},"userInput":{"userResponse":"eight-hop question"}},{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"STATUS_COMPLETED","metadata":{"createdAt":"2026-06-10T20:43:00Z"},"plannerResponse":{"response":"eight-hop answer"}}]}`)

	summaries, err := sql.Open("sqlite3", filepath.Join(root, parser.AntigravitySummariesDBName))
	require.NoError(t, err)
	_, err = summaries.ExecContext(t.Context(), `CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY, workspace_uris TEXT, parent_conversation_id TEXT, title TEXT); INSERT INTO conversation_summaries VALUES (?, '["file:///work/wal-eight-hop-demo"]', '', 'Root session')`, ids[0])
	require.NoError(t, err)
	require.NoError(t, summaries.Close())

	provider, ok := parser.NewProvider(parser.AgentAntigravityCLI, parser.ProviderConfig{Roots: []string{root}, Machine: "collector"})
	require.True(t, ok)

	ordinary, err := provider.Discover(t.Context())
	require.NoError(t, err)
	var leafOrdinary parser.SourceRef
	for _, s := range ordinary {
		if s.DisplayPath == leafPath {
			leafOrdinary = s
			break
		}
	}
	require.Equal(t, leafPath, leafOrdinary.DisplayPath)
	local, err := provider.Parse(parser.WithoutFilesystemProjectDiscovery(t.Context()), parser.ParseRequest{Source: leafOrdinary})
	require.NoError(t, err)
	require.Len(t, local.Results, 1)
	assert.Equal(t, "wal_eight_hop_demo", local.Results[0].Result.Session.Project)

	raw, err := parser.DiscoverRawCaptureSources(t.Context(), provider)
	require.NoError(t, err)
	var leafRaw parser.SourceRef
	for _, s := range raw.Sources {
		if s.Key == leafPath {
			leafRaw = s
			break
		}
	}
	require.Equal(t, leafPath, leafRaw.Key)

	manifest, objects := manifestFromCapturePlan(t, parser.AgentAntigravityCLI, provider, leafRaw)
	closeWALs()
	require.NoError(t, os.RemoveAll(root))

	hosted := derivePiManifest(t, manifest, objects)
	require.Len(t, hosted.Outcome.Results, 1)
	got := hosted.Outcome.Results[0].Result
	assert.Equal(t, "antigravity-cli:"+leafID, got.Session.ID)
	assert.Equal(t, "antigravity-cli:"+ids[7], got.Session.ParentSessionID)
	assert.Equal(t, parser.RelFork, got.Session.RelationshipType)
	assert.Equal(t, "wal_eight_hop_demo", got.Session.Project)
	assert.Equal(t, "/work/wal-eight-hop-demo", got.Session.Cwd)
	assert.Equal(t, local.Results[0].Result.Messages, got.Messages)
}
