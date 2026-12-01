package parser

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// snapshotLine mirrors a Claude Code file-history-snapshot record: it carries
// no uuid and no top-level timestamp, only the snapshot's own timestamp and
// the id of the message it snapshots. A file that opens with a copy of its
// parent's history writes these for the copied turns too, with the parent's
// times, and sometimes for parent turns a rewind left out of the copy.
func snapshotLine(sid, messageID, ts string) string {
	return fmt.Sprintf(
		`{"type":"file-history-snapshot","messageId":%q,"snapshot":{"messageId":%q,"trackedFileBackups":{},"timestamp":%q},"isSnapshotUpdate":false,"sessionId":%q}`,
		messageID, messageID, ts, sid,
	)
}

func parseSnapshotBoundsFamily(
	t *testing.T, files map[string]string, id string,
) ParsedSession {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		require.NoError(t, os.WriteFile(
			filepath.Join(dir, name+".jsonl"), []byte(content), 0o644,
		))
	}
	results, _, err := claudeParseFile(
		t.Context(), filepath.Join(dir, id+".jsonl"), "my_app", "local",
		claudeParseOptions{siblingLineage: true},
	)
	require.NoError(t, err)
	require.Len(t, results, 1)
	return results[0].Session
}

// A session with a copied head starts at its own first record, not at the
// parent turns its file-history snapshots name. A file without a copy keeps
// every snapshot, so an original can still start at its first snapshot.
func TestClaudeSessionBoundsIgnoreSnapshotsOfCopiedTurns(t *testing.T) {
	t.Parallel()
	const (
		o = ptrOrigID
		c = ptrContID
	)
	orig := joinLines([]string{
		snapshotLine(o, "u1", "2026-11-25T01:49:59.900Z"),
		ptrUser("u1", "", "2026-11-25T01:50:00Z", o, "", "first question"),
		ptrAssistant("a1", "u1", "2026-11-25T01:51:00Z", o, "", "msg_1", "first answer"),
		snapshotLine(o, "u2", "2026-11-25T02:00:00.100Z"),
		ptrUser("u2", "a1", "2026-11-25T02:00:00Z", o, "", "second question"),
		ptrAssistant("a2", "u2", "2026-11-25T02:50:00Z", o, "", "msg_2", "second answer"),
		snapshotLine(o, "u9", "2026-11-25T02:52:00.100Z"),
		ptrUser("u9", "a2", "2026-11-25T02:52:00Z", o, "", "rewound question"),
		ptrContinuedIn("2026-11-25T02:53:20Z", o, c),
	})
	// The handoff copies the chain through a2: the user rewound past u9
	// before handing off, yet a snapshot still names it.
	cont := joinLines([]string{
		ptrUUIDLess("ai-title", "", c),
		snapshotLine(c, "u2", "2026-11-25T02:00:00.100Z"),
		snapshotLine(c, "u9", "2026-11-25T02:52:00.100Z"),
		snapshotLine(c, "u3", "2026-11-25T03:04:00.100Z"),
		ptrUser("u1", "", "2026-11-25T01:50:00Z", c, "bg", "first question"),
		ptrAssistant("a1", "u1", "2026-11-25T01:51:00Z", c, "bg", "msg_1", "first answer"),
		ptrUser("u2", "a1", "2026-11-25T02:00:00Z", c, "bg", "second question"),
		ptrAssistant("a2", "u2", "2026-11-25T02:50:00Z", c, "bg", "msg_2", "second answer"),
		ptrUser("u3", "a2", "2026-11-25T03:04:00Z", c, "bg", "third question"),
		ptrUUIDLess("api-request", "2026-11-25T03:04:01Z", c),
		ptrAssistant("a3", "u3", "2026-11-25T03:34:00Z", c, "bg", "msg_3", "third answer"),
	})
	branch := strings.Join([]string{
		snapshotLine("branched", "p1", "2024-01-01T10:00:00.100Z"),
		claudeForkedFromLine("user", "2024-01-01T10:00:00Z", "p1", "", "parent-sess", "old q1"),
		claudeForkedFromLine("assistant", "2024-01-01T10:00:01Z", "p2", "p1", "parent-sess", "old a1"),
		snapshotLine("branched", "g1", "2024-01-01T11:00:01.100Z"),
		ptrUser("g1", "p2", "2024-01-01T11:00:01Z", "branched", "", "branch q1"),
		ptrAssistant("g2", "g1", "2024-01-01T11:00:02Z", "branched", "", "msg_g", "branch a1"),
	}, "\n") + "\n"

	tests := []struct {
		name      string
		id        string
		wantStart string
		wantEnd   string
	}{
		{
			name: "background handoff", id: c,
			wantStart: "2026-11-25T03:04:00Z", wantEnd: "2026-11-25T03:34:00Z",
		},
		{
			name: "branch file", id: "branched",
			wantStart: "2024-01-01T11:00:01Z", wantEnd: "2024-01-01T11:00:02Z",
		},
		{
			name: "session without a copy", id: o,
			wantStart: "2026-11-25T01:49:59.9Z", wantEnd: "2026-11-25T02:53:20Z",
		},
	}
	files := map[string]string{o: orig, c: cont, "branched": branch}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sess := parseSnapshotBoundsFamily(t, files, tt.id)
			assert.Equal(t, tt.wantStart, sess.StartedAt.UTC().Format(time.RFC3339Nano))
			assert.Equal(t, tt.wantEnd, sess.EndedAt.UTC().Format(time.RFC3339Nano))
		})
	}
}
