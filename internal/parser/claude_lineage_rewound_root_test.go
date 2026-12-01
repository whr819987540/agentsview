package parser

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixtures below mirror a Claude Code 2.1.332 family whose interactive
// session was rewound to its first prompt before any reply: the user sent a
// prompt, pressed Esc, and sent a corrected one. The corrected prompt has no
// parentUuid, so the transcript holds two roots and its first chain entry is
// the abandoned prompt. A later handoff or /fork copies only the live branch,
// so the copy starts at the second root and shares no first entry with the
// session it came from. Copied records rewrite sessionId but keep the
// session_id field their writer stamped on assistant records.

const (
	rrOrigID = "e1e1e1e1-0000-4000-8000-000000000031"
	rrContID = "e2e2e2e2-0000-4000-8000-000000000032"
	rrForkID = "e3e3e3e3-0000-4000-8000-000000000033"
)

// rrAssistant is an assistant record. writer, when set, is the session_id
// field naming the session that wrote the record.
func rrAssistant(uuid, parent, ts, sid, kind, msgID, text, writer string) string {
	writerField := ""
	if writer != "" {
		writerField = fmt.Sprintf(`"session_id":%q,`, writer)
	}
	return fmt.Sprintf(
		`{"type":"assistant","uuid":%q,"parentUuid":%q,"timestamp":%q,%s%s"sessionId":%q,"message":{"id":%q,"content":[{"type":"text","text":%q}],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		uuid, parent, ts, writerField, ptrKind(kind), sid, msgID, text,
	)
}

// rrLiveChain is the branch the original kept after the rewind, from its
// second root through the second turn, as the original wrote it or as a
// replay copied it.
func rrLiveChain(sid, kind, writer string) []string {
	return []string{
		ptrUser("u1", "", "2026-11-27T04:05:49Z", sid, kind, "first question"),
		rrAssistant("a1", "u1", "2026-11-27T04:06:30Z", sid, kind, "msg_1", "first answer", writer),
		ptrTurnEnd("t1", "a1", "2026-11-27T04:06:31Z", sid, kind),
		ptrUser("u2", "t1", "2026-11-27T06:18:27Z", sid, kind, "second question"),
		rrAssistant("a2", "u2", "2026-11-27T06:20:00Z", sid, kind, "msg_2", "second answer", writer),
		ptrTurnEnd("t2", "a2", "2026-11-27T06:20:01Z", sid, kind),
	}
}

type rrFamilyOpts struct {
	// pointers writes orig's /fork command and continued-in records.
	pointers bool
	// writerIDs stamps session_id on assistant records.
	writerIDs bool
}

// rrFamily writes the rewound family:
//
//	orig  interactive, an abandoned first prompt, its replacement, a second
//	      turn, then /fork and a handoff
//	cont  the handoff of orig, copied from the second root, one new turn
//	fork  the /fork child of orig, copied from the second root, one new turn
func rrFamily(t *testing.T, opts rrFamilyOpts) map[string]string {
	t.Helper()
	const (
		o = rrOrigID
		c = rrContID
		f = rrForkID
	)
	writer := func(id string) string {
		if opts.writerIDs {
			return id
		}
		return ""
	}
	origLines := []string{
		ptrUser("u0", "", "2026-11-27T04:05:36Z", o, "", "first question with a typo"),
		ptrAttachment("x0", "u0", "2026-11-27T04:05:36Z", o, "", "skill_listing"),
	}
	origLines = append(origLines, rrLiveChain(o, "", writer(o))...)
	origLines = append(origLines, ptrUUIDLess("last-prompt", "", o))
	if opts.pointers {
		origLines = append(origLines, ptrForkCommand(
			"oc1", "oc2", "oc3", "t2", "2026-11-30T02:10:00Z", o, "", f,
		)...)
		origLines = append(origLines, ptrContinuedIn("2026-11-30T02:17:25Z", o, c))
	}
	cont := joinLines(
		[]string{ptrUUIDLess("ai-title", "", c)},
		rrLiveChain(c, "bg", writer(o)),
	)
	contTurnParent := "t2"
	if opts.pointers {
		cont += joinLines(ptrForkCommand(
			"oc1", "oc2", "oc3", "t2", "2026-11-30T02:10:00Z", c, "bg", f,
		))
		contTurnParent = "oc3"
	}
	cont += joinLines([]string{
		ptrUser("u3", contTurnParent, "2026-11-30T03:05:56Z", c, "bg", "third question"),
		ptrUUIDLess("api-request", "2026-11-30T03:05:57Z", c),
		rrAssistant("a3", "u3", "2026-11-30T03:10:00Z", c, "bg", "msg_3", "third answer", writer(c)),
	})
	fork := joinLines(
		rrLiveChain(f, "bg", writer(o)),
		ptrForkSource("fs", "t2", "2026-11-30T02:10:00Z", f),
		[]string{
			ptrUser("u4", "fs", "2026-11-30T02:11:00Z", f, "bg", "fourth question"),
			rrAssistant("a4", "u4", "2026-11-30T02:12:00Z", f, "bg", "msg_4", "fourth answer", writer(f)),
		},
	)

	dir := t.TempDir()
	paths := map[string]string{}
	for id, content := range map[string]string{
		o: joinLines(origLines), c: cont, f: fork,
	} {
		path := filepath.Join(dir, id+".jsonl")
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		paths[id] = path
	}
	return paths
}

// A handoff or /fork child of a session rewound to its first prompt starts
// at the replacement prompt, so it shares no first entry with the session it
// came from. The session_id its copied records keep still names that
// session as the parent, with or without the continued-in and /fork records.
func TestClaudeReplayOfRewoundRootLinksToSource(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		pointers    bool
		id          string
		wantRel     RelationshipType
		wantPrompts []string
		wantStart   string
	}{
		{
			name: "handoff named by continued-in", pointers: true,
			id: rrContID, wantRel: RelContinuation,
			wantPrompts: []string{"third question"},
			wantStart:   "2026-11-30T03:05:56Z",
		},
		{
			name: "fork named by the /fork command", pointers: true,
			id: rrForkID, wantRel: RelFork,
			wantPrompts: []string{"fourth question"},
			wantStart:   "2026-11-30T02:10:00Z",
		},
		{
			name: "handoff without pointers", pointers: false,
			id: rrContID, wantRel: RelContinuation,
			wantPrompts: []string{"third question"},
			wantStart:   "2026-11-30T03:05:56Z",
		},
		{
			name: "fork without pointers", pointers: false,
			id: rrForkID, wantRel: RelFork,
			wantPrompts: []string{"fourth question"},
			wantStart:   "2026-11-30T02:10:00Z",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			paths := rrFamily(t, rrFamilyOpts{
				pointers: tt.pointers, writerIDs: true,
			})
			results, excluded, err := claudeParseFile(
				t.Context(), paths[tt.id], "my_app", "local",
				claudeParseOptions{siblingLineage: true},
			)
			require.NoError(t, err)
			assert.Empty(t, excluded)
			require.Len(t, results, 1)
			sess := results[0].Session
			assert.Equal(t, rrOrigID, sess.ParentSessionID)
			assert.Equal(t, tt.wantRel, sess.RelationshipType)
			assert.Equal(t, tt.wantPrompts, userContents(results[0].Messages))
			wantStart, err := time.Parse(time.RFC3339, tt.wantStart)
			require.NoError(t, err)
			assert.True(t, wantStart.Equal(sess.StartedAt),
				"started at %s, want %s", sess.StartedAt, wantStart)
		})
	}
}

// Without session_id on the copied records, nothing names the rewound
// original, and the handoff keeps the status quo: no parent among the
// siblings that share its root, because the /fork child it names is its
// own child.
func TestClaudeReplayOfRewoundRootWithoutWriterFailsOpen(t *testing.T) {
	t.Parallel()
	paths := rrFamily(t, rrFamilyOpts{pointers: true})
	results, _, err := claudeParseFile(
		t.Context(), paths[rrContID], "my_app", "local",
		claudeParseOptions{siblingLineage: true},
	)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Empty(t, results[0].Session.ParentSessionID)
	assert.Equal(t, RelNone, results[0].Session.RelationshipType)
}

func TestClaudeLineageCaptureIncludesRewoundSource(t *testing.T) {
	t.Parallel()
	paths := rrFamily(t, rrFamilyOpts{pointers: true, writerIDs: true})
	siblings, err := claudeLineageCaptureSiblings(t.Context(), paths[rrContID])
	require.NoError(t, err)
	assert.ElementsMatch(t,
		[]string{paths[rrOrigID], paths[rrForkID]}, siblings,
	)
}

func TestClaudeCopySourceID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		writerIDs bool
		id        string
		want      string
	}{
		{name: "handoff copy", writerIDs: true, id: rrContID, want: rrOrigID},
		{name: "fork copy", writerIDs: true, id: rrForkID, want: rrOrigID},
		{name: "original names itself", writerIDs: true, id: rrOrigID},
		{name: "copy without writer ids", writerIDs: false, id: rrContID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			paths := rrFamily(t, rrFamilyOpts{
				pointers: true, writerIDs: tt.writerIDs,
			})
			got, err := claudeCopySourceID(t.Context(), paths[tt.id])
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// After /clear, a background process starts a new transcript but keeps
// stamping the session it started as in session_id. That session is then a
// candidate, but it shares no records with the new transcript, so no parent
// is linked.
func TestClaudeCopySourceWithoutSharedRecordsFailsOpen(t *testing.T) {
	t.Parallel()
	const (
		prev    = "e4e4e4e4-0000-4000-8000-000000000034"
		cleared = "e5e5e5e5-0000-4000-8000-000000000035"
	)
	dir := t.TempDir()
	files := map[string]string{
		prev: joinLines([]string{
			ptrUser("p1", "", "2026-11-28T01:00:00Z", prev, "bg", "earlier question"),
			rrAssistant("p2", "p1", "2026-11-28T01:01:00Z", prev, "bg", "msg_p", "earlier answer", prev),
		}),
		cleared: joinLines([]string{
			ptrUser("c1", "", "2026-11-28T01:30:28Z", cleared, "bg", "new question"),
			rrAssistant("c2", "c1", "2026-11-28T01:31:00Z", cleared, "bg", "msg_c", "new answer", prev),
		}),
	}
	for id, content := range files {
		require.NoError(t, os.WriteFile(
			filepath.Join(dir, id+".jsonl"), []byte(content), 0o644,
		))
	}
	path := filepath.Join(dir, cleared+".jsonl")
	source, err := claudeCopySourceID(t.Context(), path)
	require.NoError(t, err)
	require.Equal(t, prev, source)

	results, _, err := claudeParseFile(
		t.Context(), path, "my_app", "local", claudeParseOptions{siblingLineage: true},
	)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Empty(t, results[0].Session.ParentSessionID)
	assert.Equal(t, RelNone, results[0].Session.RelationshipType)
	assert.Equal(t, []string{"new question"}, userContents(results[0].Messages))
}
