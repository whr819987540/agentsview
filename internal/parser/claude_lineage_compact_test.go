package parser

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixtures below mirror a Claude Code 2.1.331 family in which the
// interactive session ran /compact, later ran /fork, and then handed off to
// the background. /compact writes a compact_boundary record with no
// parentUuid, followed by a summary whose session_id field names the
// compacting session. The /fork child and the handoff both copy the chain
// from that boundary, not from the conversation's first prompt, rewriting
// sessionId but keeping session_id.

const (
	cpOrigID = "d1d1d1d1-0000-4000-8000-000000000021"
	cpContID = "d2d2d2d2-0000-4000-8000-000000000022"
	cpForkID = "d3d3d3d3-0000-4000-8000-000000000023"
)

func cpBoundary(uuid, logicalParent, ts, sid, kind string) string {
	return fmt.Sprintf(
		`{"parentUuid":null,"logicalParentUuid":%q,"type":"system","subtype":"compact_boundary","content":"Conversation compacted","level":"info","compactMetadata":{"trigger":"manual"},"uuid":%q,"timestamp":%q,%s"sessionId":%q}`,
		logicalParent, uuid, ts, ptrKind(kind), sid,
	)
}

func cpSummary(uuid, parent, ts, sid, kind, sourceID string) string {
	sourceField := ""
	if sourceID != "" {
		sourceField = fmt.Sprintf(`"session_id":%q,`, sourceID)
	}
	return fmt.Sprintf(
		`{"parentUuid":%q,"type":"user","message":{"role":"user","content":"This session is being continued from a previous conversation that ran out of context."},"isVisibleInTranscriptOnly":true,"isCompactSummary":true,"uuid":%q,"timestamp":%q,%s%s"sessionId":%q}`,
		parent, uuid, ts, sourceField, ptrKind(kind), sid,
	)
}

// cpCompactedChain is the chain from the compact boundary through the
// second turn, as the compacting session wrote it or as a replay copied it.
func cpCompactedChain(sid, kind, summarySource string) []string {
	return []string{
		cpBoundary("cb", "a1", "2026-11-25T02:12:35Z", sid, kind),
		cpSummary("cs", "cb", "2026-11-25T02:12:31Z", sid, kind, summarySource),
		ptrUser("u2", "cs", "2026-11-25T03:00:00Z", sid, kind, "second question"),
		ptrAssistant("a2", "u2", "2026-11-25T03:10:00Z", sid, kind, "msg_2", "second answer"),
		ptrTurnEnd("t2", "a2", "2026-11-25T03:10:01Z", sid, kind),
	}
}

type cpFamilyOpts struct {
	// pointers writes orig's /fork command and continued-in records.
	pointers bool
	// summarySource is the session_id each compact summary carries.
	summarySource string
}

// cpFamily writes the compacted family:
//
//	orig  interactive, one turn, /compact, a second turn, then /fork and a
//	      handoff
//	cont  the handoff of orig, copied from the boundary, one new turn
//	fork  the /fork child of orig, copied from the boundary, one new turn
func cpFamily(t *testing.T, opts cpFamilyOpts) map[string]string {
	t.Helper()
	const (
		o = cpOrigID
		c = cpContID
		f = cpForkID
	)
	origLines := []string{
		ptrUser("u1", "", "2026-11-24T04:02:50Z", o, "", "first question"),
		ptrAssistant("a1", "u1", "2026-11-24T04:10:00Z", o, "", "msg_1", "first answer"),
		ptrUUIDLess("last-prompt", "", o),
	}
	origLines = append(origLines, cpCompactedChain(o, "", opts.summarySource)...)
	if opts.pointers {
		origLines = append(origLines, ptrForkCommand(
			"oc1", "oc2", "oc3", "t2", "2026-11-26T02:57:48Z", o, "", f,
		)...)
		origLines = append(origLines, ptrContinuedIn("2026-11-26T02:57:49Z", o, c))
	}
	cont := joinLines(
		[]string{ptrUUIDLess("ai-title", "", c)},
		cpCompactedChain(c, "bg", opts.summarySource),
	)
	contTurnParent := "t2"
	if opts.pointers {
		cont += joinLines(ptrForkCommand(
			"oc1", "oc2", "oc3", "t2", "2026-11-26T02:57:48Z", c, "bg", f,
		))
		contTurnParent = "oc3"
	}
	cont += joinLines([]string{
		ptrUser("u3", contTurnParent, "2026-11-26T03:00:00Z", c, "bg", "third question"),
		ptrUUIDLess("api-request", "2026-11-26T03:00:01Z", c),
		ptrAssistant("a3", "u3", "2026-11-26T03:05:00Z", c, "bg", "msg_3", "third answer"),
	})
	fork := joinLines(
		cpCompactedChain(f, "bg", opts.summarySource),
		ptrForkSource("fs", "t2", "2026-11-26T02:57:48Z", f),
		[]string{
			ptrUser("u4", "fs", "2026-11-26T03:01:00Z", f, "bg", "fourth question"),
			ptrAssistant("a4", "u4", "2026-11-26T03:06:00Z", f, "bg", "msg_4", "fourth answer"),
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

// A handoff or /fork child of a compacted session starts at the boundary,
// so it shares no root with the session that compacted. The summary's
// session_id still names that session as the parent, with or without the
// continued-in and /fork records.
func TestClaudeReplayOfCompactedSessionLinksToCompactingSession(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		pointers    bool
		id          string
		wantRel     RelationshipType
		wantPrompts []string
	}{
		{
			name: "handoff named by continued-in", pointers: true,
			id: cpContID, wantRel: RelContinuation,
			wantPrompts: []string{"third question"},
		},
		{
			name: "fork named by the /fork command", pointers: true,
			id: cpForkID, wantRel: RelFork,
			wantPrompts: []string{"fourth question"},
		},
		{
			name: "handoff without pointers", pointers: false,
			id: cpContID, wantRel: RelContinuation,
			wantPrompts: []string{"third question"},
		},
		{
			name: "fork without pointers", pointers: false,
			id: cpForkID, wantRel: RelFork,
			wantPrompts: []string{"fourth question"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			paths := cpFamily(t, cpFamilyOpts{
				pointers: tt.pointers, summarySource: cpOrigID,
			})
			results, excluded, err := claudeParseFile(
				t.Context(), paths[tt.id], "my_app", "local",
				claudeParseOptions{siblingLineage: true},
			)
			require.NoError(t, err)
			assert.Empty(t, excluded)
			require.Len(t, results, 1)
			sess := results[0].Session
			assert.Equal(t, cpOrigID, sess.ParentSessionID)
			assert.Equal(t, tt.wantRel, sess.RelationshipType)
			assert.Equal(t, tt.wantPrompts, userContents(results[0].Messages))
		})
	}
}

// Without a session_id in the summary, the boundary names no source, and
// the handoff keeps the status quo: no parent among the siblings that share
// its root, because the /fork child it names is its own child.
func TestClaudeReplayOfCompactedSessionWithoutSourceFailsOpen(t *testing.T) {
	t.Parallel()
	paths := cpFamily(t, cpFamilyOpts{pointers: true})
	results, _, err := claudeParseFile(
		t.Context(), paths[cpContID], "my_app", "local",
		claudeParseOptions{siblingLineage: true},
	)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Empty(t, results[0].Session.ParentSessionID)
	assert.Equal(t, RelNone, results[0].Session.RelationshipType)
}

func TestClaudeLineageCaptureIncludesCompactingSession(t *testing.T) {
	t.Parallel()
	paths := cpFamily(t, cpFamilyOpts{pointers: true, summarySource: cpOrigID})
	siblings, err := claudeLineageCaptureSiblings(t.Context(), paths[cpContID])
	require.NoError(t, err)
	assert.ElementsMatch(t,
		[]string{paths[cpOrigID], paths[cpForkID]}, siblings,
	)
}

func TestClaudeSniffHeadReadsCompactSource(t *testing.T) {
	t.Parallel()
	paths := cpFamily(t, cpFamilyOpts{pointers: true, summarySource: cpOrigID})
	tests := []struct {
		name       string
		id         string
		wantRoot   string
		wantSource string
	}{
		{name: "replay from a boundary", id: cpForkID, wantRoot: "cb", wantSource: cpOrigID},
		{name: "replay with head records", id: cpContID, wantRoot: "cb", wantSource: cpOrigID},
		{name: "session that compacted mid-chain", id: cpOrigID, wantRoot: "u1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sniff, err := claudeSniffHead(t.Context(), paths[tt.id])
			require.NoError(t, err)
			assert.True(t, sniff.ok)
			assert.Equal(t, tt.wantRoot, sniff.rootUUID)
			assert.Equal(t, tt.wantSource, sniff.compactSourceID)
		})
	}
}
