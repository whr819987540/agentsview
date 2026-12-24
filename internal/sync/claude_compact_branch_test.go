package sync

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
)

// claudeStoredBranch is what a sync stores for one session of a transcript.
type claudeStoredBranch struct {
	Messages     []string
	Outline      []string
	Rewound      string
	ForkPoint    string
	Parent       string
	Relationship string
	Output       int
	Linear       bool
}

func claudeStoredBranches(t *testing.T, fx *engineFixture, path string) map[string]claudeStoredBranch {
	t.Helper()
	ctx := t.Context()
	rows, err := fx.db.Reader().QueryContext(ctx, `
		SELECT id, COALESCE(rewound_inputs, ''), COALESCE(fork_point_uuid, ''),
			COALESCE(parent_session_id, ''), relationship_type, total_output_tokens,
			COALESCE(claude_linear_parse, -1)
		FROM sessions WHERE file_path = ? AND source_missing_at IS NULL`, path)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]claudeStoredBranch{}
	for rows.Next() {
		var id string
		var b claudeStoredBranch
		var linear int
		require.NoError(t, rows.Scan(&id, &b.Rewound, &b.ForkPoint, &b.Parent, &b.Relationship, &b.Output, &linear))
		b.Linear = linear == 1
		out[id] = b
	}
	require.NoError(t, rows.Err())
	for id, b := range out {
		msgs, err := fx.db.GetAllMessages(ctx, id)
		require.NoError(t, err)
		for i, m := range msgs {
			require.Equal(t, i, m.Ordinal, id)
			b.Messages = append(b.Messages, fmt.Sprintf("%s boundary=%t", m.Content, m.IsCompactBoundary))
		}
		outline, err := fx.db.GetInputOutline(ctx, id)
		require.NoError(t, err)
		for _, input := range outline {
			b.Outline = append(b.Outline, input.Content)
		}
		out[id] = b
	}
	return out
}

func claudeCleanImport(t *testing.T, content string) map[string]claudeStoredBranch {
	t.Helper()
	fx := newEngineFixture(t)
	defer fx.engine.Close()
	path := filepath.Join(fx.claudeDir, "proj", "fc.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	require.Zero(t, fx.engine.SyncAll(t.Context(), nil).Failed)
	return claudeStoredBranches(t, fx, path)
}

type claudeCompactRecord struct {
	uuid, parent, kind, text, logicalParent string
}

func (r claudeCompactRecord) line(second int) string {
	stamp := fmt.Sprintf("2024-01-01T10:%02d:%02dZ", second/60, second%60)
	parent := "null"
	if r.parent != "" {
		parent = fmt.Sprintf("%q", r.parent)
	}
	head := fmt.Sprintf(`"uuid":%q,"parentUuid":%s,"timestamp":%q,"sessionId":"fc"`, r.uuid, parent, stamp)
	switch r.kind {
	case "boundary":
		return fmt.Sprintf(`{"type":"system","subtype":"compact_boundary",%s,"logicalParentUuid":%q,"content":"Conversation compacted"}`, head, r.logicalParent)
	case "summary":
		return fmt.Sprintf(`{"type":"user","isCompactSummary":true,%s,"message":{"role":"user","content":%q}}`, head, r.text)
	case "attachment":
		return fmt.Sprintf(`{"type":"attachment",%s,"attachment":{"type":"compact_file_reference"}}`, head)
	case "duration":
		return fmt.Sprintf(`{"type":"system","subtype":"turn_duration",%s}`, head)
	case "reply":
		return fmt.Sprintf(`{"type":"assistant",%s,"requestId":"q-%s","message":{"id":"m-%s","role":"assistant","model":"claude-opus-4-1","content":[{"type":"text","text":%q}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":10}}}`, head, r.uuid, r.uuid, r.text)
	default:
		return fmt.Sprintf(`{"type":"user",%s,"message":{"role":"user","content":%q}}`, head, r.text)
	}
}

// claudeRewoundCompactRecords is a session that rewound past four turns,
// compacted, rewound once more, and compacted again.
func claudeRewoundCompactRecords() []claudeCompactRecord {
	var out []claudeCompactRecord
	turn := func(n int, parent string) string {
		u, a := fmt.Sprintf("u%d", n), fmt.Sprintf("a%d", n)
		out = append(out,
			claudeCompactRecord{uuid: u, parent: parent, kind: "prompt", text: "prompt " + u},
			claudeCompactRecord{uuid: a, parent: u, kind: "reply", text: "reply " + a},
		)
		return a
	}
	parent := ""
	for n := 1; n <= 5; n++ {
		parent = turn(n, parent)
	}
	turn(6, "a1")
	out = append(out,
		claudeCompactRecord{uuid: "td", parent: "a6", kind: "duration"},
		claudeCompactRecord{uuid: "cb", kind: "boundary", logicalParent: "td"},
		claudeCompactRecord{uuid: "cs", parent: "cb", kind: "summary", text: "summary one"},
		claudeCompactRecord{uuid: "at", parent: "cs", kind: "attachment"},
	)
	turn(7, "at")
	turn(8, "a7")
	turn(9, "a7")
	out = append(out,
		claudeCompactRecord{uuid: "cc", kind: "boundary", logicalParent: "a9"},
		claudeCompactRecord{uuid: "ct", parent: "cc", kind: "summary", text: "summary two"},
	)
	turn(10, "ct")
	return out
}

func claudeRecordLines(records []claudeCompactRecord) []string {
	lines := make([]string, len(records))
	for i, r := range records {
		lines[i] = r.line(i) + "\n"
	}
	return lines
}

// A session that rewound and then compacted keeps one copy of the abandoned
// branch: the fork, not the main session. Every record can arrive in its own
// sync, the boundary included, and the archive matches a clean import each time.
func TestClaudeCompactAfterRewindMatchesCleanImport(t *testing.T) {
	t.Parallel()
	lines := claudeRecordLines(claudeRewoundCompactRecords())
	fx := newEngineFixture(t)
	t.Cleanup(fx.engine.Close)
	path := filepath.Join(fx.claudeDir, "proj", "fc.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	for i, line := range lines {
		appendFile(t, path, line)
		fx.engine.SyncPaths([]string{path})
		require.Equal(t,
			claudeCleanImport(t, strings.Join(lines[:i+1], "")),
			claudeStoredBranches(t, fx, path),
			"after record %d", i,
		)
	}

	stored := claudeStoredBranches(t, fx, path)
	require.Len(t, stored, 2)
	assert.Equal(t, []string{
		"prompt u1 boundary=false", "reply a1 boundary=false",
		"prompt u6 boundary=false", "reply a6 boundary=false", "summary one boundary=true",
		"prompt u7 boundary=false", "reply a7 boundary=false",
		"prompt u9 boundary=false", "reply a9 boundary=false", "summary two boundary=true",
		"prompt u10 boundary=false", "reply a10 boundary=false",
	}, stored["fc"].Messages)
	assert.Equal(t, []string{"prompt u1", "prompt u6", "prompt u7", "prompt u9", "prompt u10"}, stored["fc"].Outline)
	assert.Contains(t, stored["fc"].Rewound, "prompt u8")
	assert.NotContains(t, stored["fc"].Rewound, "prompt u2")
	assert.Equal(t, 50, stored["fc"].Output)
	assert.Equal(t, []string{"prompt u2", "prompt u3", "prompt u4", "prompt u5"}, stored["fc-u2"].Outline)
	assert.Equal(t, "fc", stored["fc-u2"].Parent)
	assert.Equal(t, "a1", stored["fc-u2"].ForkPoint)
}

// An archive written before the parser followed logicalParentUuid holds a
// compacted session as one linear transcript. The first sync after the upgrade
// replaces it, also when that sync starts from an append.
func TestClaudeCompactUpgradeReplacesLinearSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	lines := claudeRecordLines(claudeRewoundCompactRecords())
	for _, appended := range []int{0, 2} {
		t.Run(fmt.Sprintf("appended=%d", appended), func(t *testing.T) {
			t.Parallel()
			fx := newEngineFixture(t)
			t.Cleanup(fx.engine.Close)
			path := filepath.Join(fx.claudeDir, "proj", "fc.jsonl")
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			// Boundaries without the link parse as before the upgrade.
			head := strings.Join(lines[:len(lines)-appended], "")
			old := strings.NewReplacer(`"logicalParentUuid":"td"`, `"logicalParentUuid":"--"`,
				`"logicalParentUuid":"a9"`, `"logicalParentUuid":"--"`).Replace(head)
			require.NoError(t, os.WriteFile(path, []byte(old), 0o600))
			require.Equal(t, 1, fx.engine.SyncAll(ctx, nil).Synced)
			before := claudeStoredBranches(t, fx, path)
			require.Len(t, before, 1)
			require.True(t, before["fc"].Linear)
			require.Len(t, before["fc"].Messages, (len(lines)-appended)-4)

			require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600))
			require.NoError(t, fx.db.Update(ctx, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE sessions SET data_version = ?, file_hash = ? WHERE id = 'fc'`,
					db.CurrentDataVersion()-1, "")
				return err
			}))
			fx.engine.SyncPaths([]string{path})
			assert.Equal(t, claudeCleanImport(t, strings.Join(lines, "")), claudeStoredBranches(t, fx, path))
		})
	}
}
