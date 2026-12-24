package parser

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/testjsonl"
)

// antigravityBrainTranscriptFixture is a four-entry plaintext brain
// transcript. Entry order in the file is deliberately not step order: the
// last two steps are written newest-first so the parse has to sort by
// step_index. step_index 2 is missing because a step that produces no entry
// leaves a gap, which real transcripts do.
const antigravityBrainTranscriptFixture = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-05-20T21:41:49Z","content":"list the files in the project"}
{"step_index":1,"source":"SYSTEM","type":"CONVERSATION_HISTORY","status":"DONE","created_at":"2026-05-20T21:41:50Z"}
{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-05-20T21:41:52Z","content":"there are three files","thinking":"the listing is short enough to answer directly"}
{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-05-20T21:41:51Z","tool_calls":[{"name":"list_dir","args":{"DirectoryPath":"/w/p","toolAction":"Listed directory","toolSummary":"p"}}]}
`

// antigravityBrainTranscriptShort is a two-entry transcript, used where a
// test needs to tell two roots' copies of one conversation apart by their
// message counts.
const antigravityBrainTranscriptShort = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-05-20T22:10:00Z","content":"same conversation, other tree"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-05-20T22:10:01Z","content":"answered"}
`

func newAntigravityProviderForRoots(t *testing.T, roots ...string) Provider {
	t.Helper()
	provider, ok := NewProvider(AgentAntigravity, ProviderConfig{
		Roots:   roots,
		Machine: "devbox",
	})
	require.True(t, ok, "construct antigravity provider")
	return provider
}

// parseAntigravitySources parses every discovered source and returns the
// sessions, so a test can count what a resync over the tree would store.
func parseAntigravitySources(
	t *testing.T, provider Provider, sources []SourceRef,
) []ParseResult {
	t.Helper()
	var results []ParseResult
	for _, source := range sources {
		outcome, err := provider.Parse(t.Context(), ParseRequest{
			Source: source, Machine: "devbox",
		})
		require.NoError(t, err, "parse %s", source.DisplayPath)
		for _, result := range outcome.Results {
			results = append(results, result.Result)
		}
	}
	return results
}

// TestAntigravityBrainTranscriptIsItsOwnSession pins the recovery this change
// exists for: a conversation whose conversations/<id>.pb stream is encrypted
// still has a plaintext transcript under brain/, and that transcript is the
// session when no conversations/<id>.db exists for the same id.
func TestAntigravityBrainTranscriptIsItsOwnSession(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	id := "04385df3-99c4-4772-81a9-24fb6508046a"
	path := testjsonl.WriteAntigravityBrainTranscript(
		t, root, id, antigravityBrainTranscriptFixture,
	)
	provider := newAntigravityProviderForRoots(t, root)

	sources, err := provider.Discover(t.Context())
	require.NoError(t, err, "Discover")
	require.Len(t, sources, 1, "one source for the transcript")
	assert.Equal(t, path, sources[0].DisplayPath, "source path")

	results := parseAntigravitySources(t, provider, sources)
	require.Len(t, results, 1, "one session")
	sess := results[0].Session
	msgs := results[0].Messages

	assert.Equal(t, path, sess.File.Path, "session file path")
	assert.Equal(t, 4, sess.MessageCount,
		"one message per transcript entry")
	require.Len(t, msgs, 4, "messages")
	assert.Equal(t, 1, sess.UserMessageCount, "user messages")
	assert.Equal(t, "antigravity:"+id, sess.ID,
		"the session id is shared with the database representation")

	// Ordered by step_index, not by the order the lines appear in the file.
	assert.Equal(t,
		[]RoleType{RoleUser, RoleSystem, RoleAssistant, RoleAssistant},
		[]RoleType{msgs[0].Role, msgs[1].Role, msgs[2].Role, msgs[3].Role},
		"roles in step order")
	assert.Equal(t, []int{0, 1, 2, 3},
		[]int{msgs[0].Ordinal, msgs[1].Ordinal, msgs[2].Ordinal, msgs[3].Ordinal},
		"ordinals")
	assert.Equal(t, new("list the files in the project"), msgs[0].DialogueText,
		"user prompt carries visible dialogue")
	assert.True(t, msgs[1].IsSystem, "the SYSTEM entry is a system message")
	assert.Nil(t, msgs[1].DialogueText, "system rows leave dialogue unset")

	assert.True(t, msgs[2].HasToolUse, "step 3 calls a tool")
	assert.Equal(t, new(""), msgs[2].DialogueText,
		"tool-only step records explicit empty dialogue")
	require.Len(t, msgs[2].ToolCalls, 1, "tool calls on step 3")
	assert.Equal(t, "list_dir", msgs[2].ToolCalls[0].ToolName, "tool name")
	assert.Contains(t, msgs[2].ToolCalls[0].InputJSON, "DirectoryPath",
		"tool arguments are kept")

	assert.True(t, msgs[3].HasThinking, "step 4 carries reasoning")
	assert.Equal(t, "the listing is short enough to answer directly",
		msgs[3].ThinkingText, "thinking text")
	assert.Equal(t, "there are three files", msgs[3].Content, "content")
	assert.Equal(t, new("there are three files"), msgs[3].DialogueText,
		"assistant reply keeps prose without thinking")

	assert.Equal(t, "2026-05-20T21:41:49Z",
		sess.StartedAt.UTC().Format("2006-01-02T15:04:05Z"), "started_at")
	assert.Equal(t, "2026-05-20T21:41:52Z",
		sess.EndedAt.UTC().Format("2006-01-02T15:04:05Z"), "ended_at")

	// The stored session resolves back to its own file, so a later sync pass
	// re-parses the transcript instead of losing it.
	raw := strings.TrimPrefix(sess.ID, antigravityIDPrefix)
	found, ok, err := provider.FindSource(t.Context(), FindSourceRequest{
		RawSessionID: raw,
	})
	require.NoError(t, err, "FindSource")
	require.True(t, ok, "FindSource found the transcript")
	assert.Equal(t, path, found.DisplayPath, "round-trip path")
}

func TestAntigravityBrainTranscriptSharesDBSession(t *testing.T) {
	t.Parallel()
	id := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

	dbOnly := t.TempDir()
	writeAntigravityIDEProviderFixture(t, dbOnly, id)
	dbOnlyProvider := newAntigravityProviderForRoots(t, dbOnly)
	baseline := parseAntigravitySources(t, dbOnlyProvider,
		mustDiscoverAntigravity(t, dbOnlyProvider),
	)
	require.Len(t, baseline, 1, "one session from the database alone")

	both := t.TempDir()
	writeAntigravityIDEProviderFixture(t, both, id)
	testjsonl.WriteAntigravityBrainTranscript(
		t, both, id, antigravityBrainTranscriptFixture,
	)
	provider := newAntigravityProviderForRoots(t, both)

	sources, err := provider.Discover(t.Context())
	require.NoError(t, err, "Discover")
	require.Len(t, sources, 1, "the database is the only source")
	assert.Equal(t, filepath.Join(both, "conversations", id+".db"),
		sources[0].DisplayPath, "source path")
	var streamed []SourceRef
	err = provider.(StreamingDiscoverer).DiscoverEach(t.Context(), func(source SourceRef) error {
		streamed = append(streamed, source)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, sources, streamed, "streaming discovery yields the database only once")

	results := parseAntigravitySources(t, provider, sources)
	require.Len(t, results, 1, "one session, not two")
	assert.Equal(t, baseline[0].Messages, results[0].Messages, "the database supplies the transcript")
	assert.Equal(t, baseline[0].Session.ID, results[0].Session.ID,
		"the session keeps its conversation id")
}

func mustDiscoverAntigravity(t *testing.T, provider Provider) []SourceRef {
	t.Helper()
	sources, err := provider.Discover(t.Context())
	require.NoError(t, err, "Discover")
	return sources
}

func TestAntigravityBrainTranscriptDiscoveryStreams(t *testing.T) {
	for _, sessions := range []int{8, 130} {
		t.Run(fmt.Sprintf("%d sessions", sessions), func(t *testing.T) {
			root := t.TempDir()
			for i := range sessions {
				testjsonl.WriteAntigravityBrainTranscript(t, root,
					fmt.Sprintf("00000000-0000-0000-0000-%012x", i), "{}\n")
			}
			provider := newAntigravityProviderForRoots(t, root)
			entriesRead := 0
			ctx := WithStreamingDiscoveryBufferObserver(t.Context(), func(buffered int) {
				entriesRead += buffered
			})
			count := 0
			err := provider.(StreamingDiscoverer).DiscoverEach(ctx, func(SourceRef) error {
				if count == 0 {
					require.Positive(t, entriesRead, "directory reads must be bounded and observed")
					assert.LessOrEqual(t, entriesRead, streamingDirectoryBatchSize,
						"yield the first transcript before reading the rest of the archive")
				}
				count++
				return nil
			})
			require.NoError(t, err)
			assert.Equal(t, sessions, count)
		})
	}
}

// TestAntigravityBrainChangedPathRouting pins where a write under brain/
// sends the sync. A brain/<id>/<file> artifact keeps routing to its database
// session exactly as before; a transcript routes to the database session when
// one exists and to itself when none does.
func TestAntigravityBrainChangedPathRouting(t *testing.T) {
	t.Run("artifact and transcript route to the database session", func(t *testing.T) {
		root := t.TempDir()
		id := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
		writeAntigravityIDEProviderFixture(t, root, id)
		transcript := testjsonl.WriteAntigravityBrainTranscript(
			t, root, id, antigravityBrainTranscriptFixture,
		)
		dbPath := filepath.Join(root, "conversations", id+".db")
		provider := newAntigravityProviderForRoots(t, root)

		for _, changed := range []string{
			filepath.Join(root, "brain", id, "plan.md"),
			transcript,
		} {
			sources, err := provider.SourcesForChangedPath(t.Context(),
				ChangedPathRequest{Path: changed, EventKind: "write"})
			require.NoError(t, err, "SourcesForChangedPath %s", changed)
			require.Len(t, sources, 1, "one source for %s", changed)
			assert.Equal(t, dbPath, sources[0].DisplayPath,
				"routing for %s", changed)
		}
	})

	t.Run("a transcript with no database routes to itself", func(t *testing.T) {
		root := t.TempDir()
		id := "68b6d305-c8a9-45b4-96c8-fbaff15fa2f3"
		transcript := testjsonl.WriteAntigravityBrainTranscript(
			t, root, id, antigravityBrainTranscriptFixture,
		)
		provider := newAntigravityProviderForRoots(t, root)

		sources, err := provider.SourcesForChangedPath(t.Context(),
			ChangedPathRequest{Path: transcript, EventKind: "write"})
		require.NoError(t, err, "SourcesForChangedPath")
		require.Len(t, sources, 1, "one source")
		assert.Equal(t, transcript, sources[0].DisplayPath, "routing")
	})

	t.Run("a deleted transcript still routes to itself", func(t *testing.T) {
		root := t.TempDir()
		id := "68b6d305-c8a9-45b4-96c8-fbaff15fa2f3"
		transcript := testjsonl.WriteAntigravityBrainTranscript(
			t, root, id, antigravityBrainTranscriptFixture,
		)
		require.NoError(t, os.Remove(transcript), "remove the transcript")
		provider := newAntigravityProviderForRoots(t, root)

		sources, err := provider.SourcesForChangedPath(t.Context(),
			ChangedPathRequest{Path: transcript, EventKind: "remove"})
		require.NoError(t, err, "SourcesForChangedPath")
		require.Len(t, sources, 1,
			"a delete must reach the parse so the session can be cleared")
		assert.Equal(t, transcript, sources[0].DisplayPath, "routing")

		outcome, err := provider.Parse(t.Context(), ParseRequest{
			Source: sources[0], Machine: "devbox",
		})
		require.NoError(t, err, "Parse")
		assert.Empty(t, outcome.Results, "no session for a removed transcript")
		assert.Equal(t, SkipNoSession, outcome.SkipReason, "skip reason")
	})

	t.Run("the brain watch plan includes the transcript", func(t *testing.T) {
		root := t.TempDir()
		provider := newAntigravityProviderForRoots(t, root)
		plan, err := provider.WatchPlan(t.Context())
		require.NoError(t, err, "WatchPlan")
		var globs []string
		for _, watch := range plan.Roots {
			if watch.Path == filepath.Join(root, "brain") {
				globs = watch.IncludeGlobs
			}
		}
		assert.Contains(t, globs, "transcript.jsonl",
			"the brain watch must see transcript writes")
	})
}

// Copies in different roots share the same conversation identity.
func TestAntigravityTwoRootsShareConversationID(t *testing.T) {
	t.Parallel()
	first := t.TempDir()
	second := t.TempDir()
	id := "68b6d305-c8a9-45b4-96c8-fbaff15fa2f3"
	firstPath := testjsonl.WriteAntigravityBrainTranscript(
		t, first, id, antigravityBrainTranscriptFixture,
	)
	secondPath := testjsonl.WriteAntigravityBrainTranscript(
		t, second, id, antigravityBrainTranscriptShort,
	)

	byPath := func(results []ParseResult) map[string]ParsedSession {
		out := make(map[string]ParsedSession, len(results))
		for _, result := range results {
			out[result.Session.File.Path] = result.Session
		}
		return out
	}

	provider := newAntigravityProviderForRoots(t, first, second)
	sources := mustDiscoverAntigravity(t, provider)
	require.Len(t, sources, 2, "one source per root")
	sessions := byPath(parseAntigravitySources(t, provider, sources))
	require.Len(t, sessions, 2, "one session per root")
	require.Contains(t, sessions, firstPath, "first root's session")
	require.Contains(t, sessions, secondPath, "second root's session")
	assert.Equal(t, sessions[firstPath].ID, sessions[secondPath].ID,
		"copies of one conversation must share their session id")
	assert.Equal(t, 4, sessions[firstPath].MessageCount, "first root messages")
	assert.Equal(t, 2, sessions[secondPath].MessageCount, "second root messages")

	// Same two sessions with the roots configured the other way round.
	reversed := newAntigravityProviderForRoots(t, second, first)
	reversedSessions := byPath(parseAntigravitySources(
		t, reversed, mustDiscoverAntigravity(t, reversed),
	))
	require.Len(t, reversedSessions, 2, "one session per root, reversed")
	assert.Equal(t, sessions[firstPath].ID, reversedSessions[firstPath].ID,
		"first root's session id depends on the walk order")
	assert.Equal(t, sessions[secondPath].ID, reversedSessions[secondPath].ID,
		"second root's session id depends on the walk order")
}

// TestAntigravityEncryptedStreamsStayUnstored is the guard on the recovery
// above. An AES-encrypted conversations/<id>.pb or implicit/<id>.pb with no
// key yields a session with no messages when a provider is pointed at it,
// and a session row is all the archive needs to call the file stored. So the
// count of Antigravity sessions over a tree of encrypted streams must not
// rise: only the plaintext transcript becomes a session.
func TestAntigravityEncryptedStreamsStayUnstored(t *testing.T) {
	t.Setenv("ANTIGRAVITY_KEY", "")
	root := t.TempDir()
	conversationID := "082b3e07-5c1b-4f4e-9a3e-7c5d2f1e8a90"
	implicitID := "e3afabb0-3561-4c2a-8b7f-1d9e4a6c2b83"
	transcriptID := "68b6d305-c8a9-45b4-96c8-fbaff15fa2f3"

	mustMkdir(t, filepath.Join(root, "conversations"))
	mustMkdir(t, filepath.Join(root, "implicit"))
	mustWrite(t, filepath.Join(root, "conversations", conversationID+".pb"),
		[]byte("encrypted-conversation-stream"))
	mustWrite(t, filepath.Join(root, "implicit", implicitID+".pb"),
		[]byte("encrypted-implicit-conversation"))
	transcript := testjsonl.WriteAntigravityBrainTranscript(
		t, root, transcriptID, antigravityBrainTranscriptFixture,
	)

	provider := newAntigravityProviderForRoots(t, root)
	sources := mustDiscoverAntigravity(t, provider)
	for _, source := range sources {
		assert.NotContains(t, source.DisplayPath, ".pb",
			"an encrypted stream was discovered as a source")
	}
	require.Len(t, sources, 1, "only the plaintext transcript is a source")
	assert.Equal(t, transcript, sources[0].DisplayPath, "source path")

	results := parseAntigravitySources(t, provider, sources)
	require.Len(t, results, 1, "one session, for the transcript only")
	assert.Equal(t, transcript, results[0].Session.File.Path, "session file")
	assert.Positive(t, results[0].Session.MessageCount,
		"the stored session has messages")

	// The changed-path route must not make a source of one either: a watch
	// event on an encrypted stream has nothing for this provider to store.
	for _, encrypted := range []string{
		filepath.Join(root, "conversations", conversationID+".pb"),
		filepath.Join(root, "implicit", implicitID+".pb"),
	} {
		changed, err := provider.SourcesForChangedPath(t.Context(),
			ChangedPathRequest{Path: encrypted, EventKind: "write"})
		require.NoError(t, err, "SourcesForChangedPath %s", encrypted)
		assert.Empty(t, changed, "encrypted stream routed to a source")
	}
}

func TestAntigravityBrainTranscriptPairsGenericToolResultsAndNormalizesArgs(t *testing.T) {
	root := t.TempDir()
	id := "11112222-3333-4444-5555-666677778888"
	transcript := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:00:00Z","content":"check notes and git status"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:01Z","thinking":"Inspect both.","tool_calls":[{"name":"read_file","args":{"Path":"\"/workspace/notes.md\"","StartLine":"1","EndLine":"10"}},{"name":"run_command","args":{"CommandLine":"\"git status -sb\"","WaitMsBeforeAsync":"5000","toolSummary":"\"Check git status\""}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-07T12:00:02Z","content":"Created At: 2026-12-07T04:00:01-08:00\nCompleted At: 2026-12-07T04:00:02-08:00\nShowing lines 1-2 of 2\n1: # Notes\n2: All green."}`,
		`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-07T12:00:03Z","content":"Created At: 2026-12-07T04:00:02-08:00\nCompleted At: 2026-12-07T04:00:03-08:00\nCreated At: 2026-12-07T04:00:02-08:00\nCompleted At: 2026-12-07T04:00:03-08:00\nCommand exited with code 0.\n\nCommand output:\n## main"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"CANCELED","created_at":"2026-12-07T12:00:04Z","content":"abandoned draft"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:05Z","content":"all checks passed"}`,
		`{"step_index":9,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-07T12:00:09Z","content":"unpaired generic output"}`,
	}, "\n") + "\n"

	path := testjsonl.WriteAntigravityBrainTranscript(t, root, id, transcript)
	sess, msgs, err := parseAntigravityBrainTranscriptSession(path, id, "proj", "devbox")
	require.NoError(t, err)

	// Step 4 duplicate is collapsed to its latest entry, leaving 6 entries
	// (1 user, 1 planner with 2 calls, 2 tool-result carriers, 1 final reply,
	// 1 unpaired standalone GENERIC).
	require.Len(t, msgs, 6)
	assert.Equal(t, 1, sess.UserMessageCount,
		"synthetic tool-result carriers must not inflate user message count")

	planner := msgs[1]
	assert.Equal(t, RoleAssistant, planner.Role)
	assert.Equal(t, "[Read: notes.md]\n[Bash: run_command]", planner.Content)
	require.Len(t, planner.ToolCalls, 2)
	assert.Equal(t, "brain:1:0", planner.ToolCalls[0].ToolUseID)
	assert.Equal(t, "brain:1:1", planner.ToolCalls[1].ToolUseID)

	decodeArgs := func(raw string) map[string]any {
		t.Helper()
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		var out map[string]any
		require.NoError(t, dec.Decode(&out))
		return out
	}

	readArgs := decodeArgs(planner.ToolCalls[0].InputJSON)
	assert.Equal(t, "/workspace/notes.md", readArgs["Path"])
	assert.Equal(t, json.Number("1"), readArgs["StartLine"])
	assert.Equal(t, json.Number("10"), readArgs["EndLine"])

	cmdArgs := decodeArgs(planner.ToolCalls[1].InputJSON)
	assert.Equal(t, "git status -sb", cmdArgs["CommandLine"])
	assert.Equal(t, json.Number("5000"), cmdArgs["WaitMsBeforeAsync"])
	assert.Equal(t, "Check git status", cmdArgs["toolSummary"])

	carrier0 := msgs[2]
	assert.Equal(t, RoleUser, carrier0.Role)
	assert.Empty(t, carrier0.Content)
	require.Len(t, carrier0.ToolResults, 1)
	assert.Equal(t, "brain:1:0", carrier0.ToolResults[0].ToolUseID)
	assert.Equal(t, "Showing lines 1-2 of 2\n1: # Notes\n2: All green.", carrier0.ToolResults[0].DecodedContent())

	carrier1 := msgs[3]
	assert.Equal(t, RoleUser, carrier1.Role)
	assert.Empty(t, carrier1.Content)
	require.Len(t, carrier1.ToolResults, 1)
	assert.Equal(t, "brain:1:1", carrier1.ToolResults[0].ToolUseID)
	assert.Equal(t, "Command exited with code 0.\n\nCommand output:\n## main", carrier1.ToolResults[0].DecodedContent())

	assert.Equal(t, RoleAssistant, msgs[4].Role)
	assert.Equal(t, "all checks passed", msgs[4].Content)

	assert.Equal(t, RoleAssistant, msgs[5].Role)
	assert.Equal(t, "unpaired generic output", msgs[5].Content)
}

func TestAntigravityCLIBrainTranscriptCoversInProgressDBSteps(t *testing.T) {
	tests := []struct {
		name           string
		trailingType   int
		trailingStatus int
		wantFidelity   string
		wantFirstReply string
	}{
		{
			name:           "trailing GENERATING planner step stays in full mode",
			trailingType:   15,
			trailingStatus: 8,
			wantFidelity:   TranscriptFidelityFull,
			wantFirstReply: "[Read: notes.md]",
		},
		{
			name:           "trailing RUNNING tool step stays in full mode",
			trailingType:   132,
			trailingStatus: 2,
			wantFidelity:   TranscriptFidelityFull,
			wantFirstReply: "[Read: notes.md]",
		},
		{
			name:           "trailing DONE step missing from brain falls back to summary",
			trailingType:   15,
			trailingStatus: 3,
			wantFidelity:   TranscriptFidelitySummary,
			wantFirstReply: "sqlite fallback planner reply",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			id := "22223333-4444-5555-6666-777788889999"
			dbPath := filepath.Join(root, "conversations", id+".db")
			require.NoError(t, os.MkdirAll(filepath.Dir(dbPath), 0o755))

			db, err := sql.Open("sqlite3", dbPath)
			require.NoError(t, err)
			defer db.Close()
			_, err = db.ExecContext(t.Context(), `
				CREATE TABLE steps (
					idx INTEGER PRIMARY KEY,
					step_type INTEGER NOT NULL DEFAULT 0,
					status INTEGER NOT NULL DEFAULT 0,
					step_payload BLOB
				);`)
			require.NoError(t, err)

			insertStep := func(idx, stepType, status int, text string) {
				t.Helper()
				payload := encodePB([]pbField{
					{num: 1, wire: pbWireVarint, varint: uint64(stepType)},
					{num: 4, wire: pbWireVarint, varint: uint64(status)},
					{num: 20, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireBytes, bytes: []byte(text)},
					})},
				})
				if stepType == 14 {
					payload = encodePB([]pbField{
						{num: 1, wire: pbWireVarint, varint: 14},
						{num: 4, wire: pbWireVarint, varint: uint64(status)},
						{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{
							{num: 2, wire: pbWireBytes, bytes: []byte(text)},
						})},
					})
				}
				_, err := db.ExecContext(t.Context(),
					"INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, ?, ?, ?)",
					idx, stepType, status, payload,
				)
				require.NoError(t, err)
			}
			insertStep(0, 14, 3, "read the notes file")
			insertStep(1, 15, 3, "sqlite fallback planner reply")
			insertStep(2, 132, 3, "sqlite fallback tool output")
			insertStep(3, tt.trailingType, tt.trailingStatus, "trailing step only in sqlite")
			require.NoError(t, db.Close())

			transcript := strings.Join([]string{
				`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:00:00Z","content":"read the notes file"}`,
				`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:01Z","tool_calls":[{"name":"read_file","args":{"Path":"\"/workspace/notes.md\""}}]}`,
				`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-07T12:00:02Z","content":"Created At: 2026-12-07T04:00:01-08:00\nCompleted At: 2026-12-07T04:00:02-08:00\n1: hello"}`,
			}, "\n") + "\n"
			testjsonl.WriteAntigravityBrainTranscript(t, root, id, transcript)

			sess, msgs, _, status, err := parseAntigravityCLITestSessionWithStatus(
				t, dbPath, "", "devbox",
			)
			require.NoError(t, err)
			assert.False(t, status.NeedsRetry)
			assert.Equal(t, tt.wantFidelity, sess.TranscriptFidelity)
			assert.Equal(t, 1, sess.UserMessageCount)
			require.GreaterOrEqual(t, len(msgs), 2)
			assert.Equal(t, tt.wantFirstReply, msgs[1].Content)
			if tt.wantFidelity == TranscriptFidelityFull {
				require.Len(t, msgs, 3)
				require.Len(t, msgs[2].ToolResults, 1)
				assert.Equal(t, "1: hello", msgs[2].ToolResults[0].DecodedContent())
			}
		})
	}
}

// TestAntigravityCLIBrainTranscriptFillsErrorSteps covers the two ways the
// Antigravity CLI leaves an error step's text out of the brain transcript:
// a quota rejection raised before any model execution gets no line at all,
// and a failed API request inside an execution gets an empty SYSTEM line.
// Either gap used to fail coverage and store the whole conversation from the
// SQLite decode in summary mode. An unlogged step without a creation time
// cannot be placed among the logged steps, so it still fails coverage.
func TestAntigravityCLIBrainTranscriptFillsErrorSteps(t *testing.T) {
	const (
		userError  = "Individual quota reached. Resets in 2h53m25s."
		modelError = "RESOURCE_EXHAUSTED (code 429): Individual quota reached."
	)
	errorAt := time.Date(2026, 12, 7, 12, 0, 2, 0, time.UTC)
	tests := []struct {
		name string
		// errorLine is the brain transcript line for the error step, or
		// "" when the CLI logged none.
		errorLine string
		// untimed leaves the creation time out of the SQLite error step.
		untimed      bool
		wantFidelity string
	}{
		{
			name:         "quota error the CLI did not log",
			wantFidelity: TranscriptFidelityFull,
		},
		{
			name:         "API error the CLI logged without text",
			errorLine:    `{"step_index":2,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"DONE","created_at":"2026-12-07T12:00:02Z"}`,
			wantFidelity: TranscriptFidelityFull,
		},
		{
			name:         "unlogged error without a creation time stays in summary mode",
			untimed:      true,
			wantFidelity: TranscriptFidelitySummary,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			id := "33334444-5555-6666-7777-888899990000"
			dbPath := filepath.Join(root, "conversations", id+".db")
			require.NoError(t, os.MkdirAll(filepath.Dir(dbPath), 0o755))

			db, err := sql.Open("sqlite3", dbPath)
			require.NoError(t, err)
			defer db.Close()
			_, err = db.ExecContext(t.Context(), `
				CREATE TABLE steps (
					idx INTEGER PRIMARY KEY,
					step_type INTEGER NOT NULL DEFAULT 0,
					status INTEGER NOT NULL DEFAULT 0,
					step_payload BLOB
				);`)
			require.NoError(t, err)

			insertStep := func(idx, stepType int, payload []byte) {
				t.Helper()
				_, err := db.ExecContext(t.Context(),
					"INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, ?, 3, ?)",
					idx, stepType, payload,
				)
				require.NoError(t, err)
			}
			userStep := func(text string) []byte {
				return encodePB([]pbField{
					{num: 1, wire: pbWireVarint, varint: 14},
					{num: 4, wire: pbWireVarint, varint: 3},
					{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 2, wire: pbWireBytes, bytes: []byte(text)},
					})},
				})
			}
			plannerStep := func(text string) []byte {
				return encodePB([]pbField{
					{num: 1, wire: pbWireVarint, varint: 15},
					{num: 4, wire: pbWireVarint, varint: 3},
					{num: 20, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireBytes, bytes: []byte(text)},
					})},
				})
			}
			// The error step's layout follows a real quota rejection:
			// metadata (5) holds the creation time, and the error message
			// (24) holds the user-facing and model-facing texts in its
			// error details (3).
			errorFields := []pbField{
				{num: 1, wire: pbWireVarint, varint: 17},
				{num: 4, wire: pbWireVarint, varint: 3},
				{num: 5, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 1, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireVarint, varint: uint64(errorAt.Unix())},
					})},
				})},
				{num: 24, wire: pbWireBytes, bytes: encodePB([]pbField{
					{num: 3, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireBytes, bytes: []byte(userError)},
						{num: 2, wire: pbWireBytes, bytes: []byte(modelError)},
					})},
				})},
			}
			if tt.untimed {
				errorFields = slices.Delete(errorFields, 2, 3)
			}
			errorStep := encodePB(errorFields)
			insertStep(0, 14, userStep("summarize the notes"))
			insertStep(1, 15, plannerStep("sqlite fallback first reply"))
			insertStep(2, 17, errorStep)
			insertStep(3, 14, userStep("continue"))
			insertStep(4, 15, plannerStep("sqlite fallback second reply"))
			require.NoError(t, db.Close())

			lines := []string{
				`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:00:00Z","content":"summarize the notes"}`,
				`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:01Z","content":"brain first reply"}`,
			}
			if tt.errorLine != "" {
				lines = append(lines, tt.errorLine)
			}
			lines = append(lines,
				`{"step_index":3,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:00:03Z","content":"continue"}`,
				`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:04Z","content":"brain second reply"}`,
			)
			testjsonl.WriteAntigravityBrainFullTranscript(
				t, root, id, strings.Join(lines, "\n")+"\n",
			)

			sess, msgs, _, status, err := parseAntigravityCLITestSessionWithStatus(
				t, dbPath, "", "devbox",
			)
			require.NoError(t, err)
			assert.False(t, status.NeedsRetry)
			assert.Equal(t, tt.wantFidelity, sess.TranscriptFidelity)
			assert.Equal(t, 2, sess.UserMessageCount)
			if tt.wantFidelity != TranscriptFidelityFull {
				return
			}
			require.Len(t, msgs, 5)
			assert.Equal(t, "brain first reply", msgs[1].Content)
			assert.Equal(t, "brain second reply", msgs[4].Content)

			errMsg := msgs[2]
			assert.Equal(t, RoleSystem, errMsg.Role)
			assert.True(t, errMsg.IsSystem)
			assert.Equal(t, "ERROR_MESSAGE", errMsg.SourceType)
			assert.Contains(t, errMsg.Content, userError)
			assert.Contains(t, errMsg.Content, modelError)
			assert.Equal(t, len(errMsg.Content), errMsg.ContentLength)
			assert.True(t, errorAt.Equal(errMsg.Timestamp),
				"error timestamp %v, want %v", errMsg.Timestamp, errorAt)
		})
	}
}

func TestAntigravityBrainTranscriptPrefersFullOverCompact(t *testing.T) {
	const (
		compactBody = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T10:00:00Z","content":"summarize the 3-arm benchmark"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T10:00:05Z","content":"| arm | tok/s | p50 |\n|---|---:|---:|\n| arm_a | 82.9 | 17.0 |\n| arm_b | 82.4 \n<truncated 128 bytes>\n Summary complete.","truncated_fields":["content"]}
`
		fullBody = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T10:00:00Z","content":"summarize the 3-arm benchmark"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T10:00:05Z","content":"| arm | tok/s | p50 |\n|---|---:|---:|\n| arm_a | 82.9 | 17.0 |\n| arm_b | 82.4 | 27.0 |\n| arm_c | 83.5 | 17.9 |\n\nSummary complete."}
`
		wantFullReply = "| arm | tok/s | p50 |\n|---|---:|---:|\n| arm_a | 82.9 | 17.0 |\n| arm_b | 82.4 | 27.0 |\n| arm_c | 83.5 | 17.9 |\n\nSummary complete."
	)

	t.Run("antigravity-cli prefers transcript_full.jsonl over truncated transcript.jsonl", func(t *testing.T) {
		root := t.TempDir()
		id := "33334444-5555-6666-7777-888899990000"
		dbPath := filepath.Join(root, "conversations", id+".db")
		require.NoError(t, os.MkdirAll(filepath.Dir(dbPath), 0o755))

		conn, err := sql.Open("sqlite3", dbPath)
		require.NoError(t, err)
		defer conn.Close()
		_, err = conn.ExecContext(t.Context(), `
			CREATE TABLE steps (
				idx INTEGER PRIMARY KEY,
				step_type INTEGER NOT NULL DEFAULT 0,
				status INTEGER NOT NULL DEFAULT 0,
				step_payload BLOB
			);`)
		require.NoError(t, err)
		for _, row := range []struct {
			idx      int
			stepType int
			text     string
		}{
			{0, 14, "summarize the 3-arm benchmark"},
			{1, 15, "sqlite fallback reply"},
		} {
			var payload []byte
			if row.stepType == 14 {
				payload = encodePB([]pbField{
					{num: 1, wire: pbWireVarint, varint: 14},
					{num: 4, wire: pbWireVarint, varint: 3},
					{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 2, wire: pbWireBytes, bytes: []byte(row.text)},
					})},
				})
			} else {
				payload = encodePB([]pbField{
					{num: 1, wire: pbWireVarint, varint: 15},
					{num: 4, wire: pbWireVarint, varint: 3},
					{num: 20, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireBytes, bytes: []byte(row.text)},
					})},
				})
			}
			_, err = conn.ExecContext(t.Context(),
				"INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, ?, 3, ?)",
				row.idx, row.stepType, payload,
			)
			require.NoError(t, err)
		}
		require.NoError(t, conn.Close())

		testjsonl.WriteAntigravityBrainTranscript(t, root, id, compactBody)
		beforeInfo, err := AntigravityCLIFileInfo(dbPath)
		require.NoError(t, err)

		fullPath := testjsonl.WriteAntigravityBrainFullTranscript(t, root, id, fullBody)
		afterInfo, err := AntigravityCLIFileInfo(dbPath)
		require.NoError(t, err)
		assert.NotEqual(t, beforeInfo.Size(), afterInfo.Size(),
			"adding transcript_full.jsonl must change the composite file size")

		sess, msgs, _, status, err := parseAntigravityCLITestSessionWithStatus(
			t, dbPath, "", "devbox",
		)
		require.NoError(t, err)
		assert.False(t, status.NeedsRetry)
		assert.Equal(t, TranscriptFidelityFull, sess.TranscriptFidelity)
		require.Len(t, msgs, 2)
		assert.Equal(t, wantFullReply, msgs[1].Content)

		provider, ok := NewProvider(AgentAntigravityCLI, ProviderConfig{
			Roots: []string{root}, Machine: "devbox",
		})
		require.True(t, ok)

		changed, err := provider.SourcesForChangedPath(t.Context(),
			ChangedPathRequest{Path: fullPath, EventKind: "write"})
		require.NoError(t, err)
		require.Len(t, changed, 1)
		assert.Equal(t, dbPath, changed[0].DisplayPath)

		plan, err := provider.WatchPlan(t.Context())
		require.NoError(t, err)
		var globs []string
		for _, watch := range plan.Roots {
			if watch.Path == filepath.Join(root, "brain") {
				globs = watch.IncludeGlobs
			}
		}
		assert.Contains(t, globs, "transcript_full.jsonl")
		assert.Contains(t, globs, "transcript.jsonl")
	})

	t.Run("antigravity-cli falls back to transcript.jsonl when transcript_full.jsonl is empty", func(t *testing.T) {
		root := t.TempDir()
		id := "44445555-6666-7777-8888-999900001111"
		dbPath := filepath.Join(root, "conversations", id+".db")
		require.NoError(t, os.MkdirAll(filepath.Dir(dbPath), 0o755))

		conn, err := sql.Open("sqlite3", dbPath)
		require.NoError(t, err)
		defer conn.Close()
		_, err = conn.ExecContext(t.Context(), `
			CREATE TABLE steps (
				idx INTEGER PRIMARY KEY,
				step_type INTEGER NOT NULL DEFAULT 0,
				status INTEGER NOT NULL DEFAULT 0,
				step_payload BLOB
			);`)
		require.NoError(t, err)
		for _, row := range []struct {
			idx      int
			stepType int
			text     string
		}{
			{0, 14, "summarize the 3-arm benchmark"},
			{1, 15, "sqlite fallback reply"},
		} {
			var payload []byte
			if row.stepType == 14 {
				payload = encodePB([]pbField{
					{num: 1, wire: pbWireVarint, varint: 14},
					{num: 4, wire: pbWireVarint, varint: 3},
					{num: 19, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 2, wire: pbWireBytes, bytes: []byte(row.text)},
					})},
				})
			} else {
				payload = encodePB([]pbField{
					{num: 1, wire: pbWireVarint, varint: 15},
					{num: 4, wire: pbWireVarint, varint: 3},
					{num: 20, wire: pbWireBytes, bytes: encodePB([]pbField{
						{num: 1, wire: pbWireBytes, bytes: []byte(row.text)},
					})},
				})
			}
			_, err = conn.ExecContext(t.Context(),
				"INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, ?, 3, ?)",
				row.idx, row.stepType, payload,
			)
			require.NoError(t, err)
		}
		require.NoError(t, conn.Close())

		testjsonl.WriteAntigravityBrainTranscript(t, root, id, compactBody)
		testjsonl.WriteAntigravityBrainFullTranscript(t, root, id, "")

		sess, msgs, _, status, err := parseAntigravityCLITestSessionWithStatus(
			t, dbPath, "", "devbox",
		)
		require.NoError(t, err)
		assert.False(t, status.NeedsRetry)
		assert.Equal(t, TranscriptFidelityFull, sess.TranscriptFidelity)
		require.Len(t, msgs, 2)
		assert.Contains(t, msgs[1].Content, "<truncated 128 bytes>")
	})

	t.Run("antigravity IDE standalone session prefers transcript_full.jsonl without duplicates", func(t *testing.T) {
		root := t.TempDir()
		id := "55556666-7777-8888-9999-000011112222"
		compactPath := testjsonl.WriteAntigravityBrainTranscript(t, root, id, compactBody)
		fullPath := testjsonl.WriteAntigravityBrainFullTranscript(t, root, id, fullBody)
		provider := newAntigravityProviderForRoots(t, root)

		sources, err := provider.Discover(t.Context())
		require.NoError(t, err)
		require.Len(t, sources, 1, "both transcript files must yield a single session source")
		assert.Equal(t, fullPath, sources[0].DisplayPath)

		var streamed []SourceRef
		err = provider.(StreamingDiscoverer).DiscoverEach(t.Context(), func(source SourceRef) error {
			streamed = append(streamed, source)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, sources, streamed)

		results := parseAntigravitySources(t, provider, sources)
		require.Len(t, results, 1)
		require.Len(t, results[0].Messages, 2)
		assert.Equal(t, wantFullReply, results[0].Messages[1].Content)

		found, ok, err := provider.FindSource(t.Context(), FindSourceRequest{RawSessionID: id})
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, fullPath, found.DisplayPath)

		gotRoot, ok := AntigravitySessionRoot(fullPath)
		require.True(t, ok)
		assert.Equal(t, root, gotRoot)

		// Watch events on either file route canonically to transcript_full.jsonl.
		for _, changed := range []string{fullPath, compactPath} {
			routed, err := provider.SourcesForChangedPath(t.Context(),
				ChangedPathRequest{Path: changed, EventKind: "write"})
			require.NoError(t, err)
			require.Len(t, routed, 1)
			assert.Equal(t, fullPath, routed[0].DisplayPath, "changed=%s", changed)
		}

		// Removing transcript_full.jsonl falls back to transcript.jsonl.
		require.NoError(t, os.Remove(fullPath))
		routedAfterRemove, err := provider.SourcesForChangedPath(t.Context(),
			ChangedPathRequest{Path: fullPath, EventKind: "remove"})
		require.NoError(t, err)
		require.Len(t, routedAfterRemove, 1)
		assert.Equal(t, compactPath, routedAfterRemove[0].DisplayPath)

		plan, err := provider.WatchPlan(t.Context())
		require.NoError(t, err)
		var globs []string
		for _, watch := range plan.Roots {
			if watch.Path == filepath.Join(root, "brain") {
				globs = watch.IncludeGlobs
			}
		}
		assert.Contains(t, globs, "transcript_full.jsonl")
		assert.Contains(t, globs, "transcript.jsonl")
	})

	t.Run("antigravity IDE DB session folds transcript_full.jsonl and tracks its fingerprint", func(t *testing.T) {
		root := t.TempDir()
		id := "66667777-8888-9999-0000-111122223333"
		writeAntigravityIDEProviderFixture(t, root, id)
		dbPath := filepath.Join(root, "conversations", id+".db")
		testjsonl.WriteAntigravityBrainTranscript(t, root, id, compactBody)
		beforeInfo, err := AntigravityFileInfo(dbPath)
		require.NoError(t, err)

		fullPath := testjsonl.WriteAntigravityBrainFullTranscript(t, root, id, fullBody)
		afterInfo, err := AntigravityFileInfo(dbPath)
		require.NoError(t, err)
		assert.NotEqual(t, beforeInfo.Size(), afterInfo.Size())

		provider := newAntigravityProviderForRoots(t, root)
		changed, err := provider.SourcesForChangedPath(t.Context(),
			ChangedPathRequest{Path: fullPath, EventKind: "write"})
		require.NoError(t, err)
		require.Len(t, changed, 1)
		assert.Equal(t, dbPath, changed[0].DisplayPath)

		results := parseAntigravitySources(t, provider, mustDiscoverAntigravity(t, provider))
		require.Len(t, results, 1)
		var contents []string
		for _, m := range results[0].Messages {
			contents = append(contents, m.Content)
		}
		assert.Contains(t, contents, wantFullReply)
		for _, c := range contents {
			assert.NotContains(t, c, "<truncated 128 bytes>")
		}
	})

	t.Run("antigravity-cli container watch plan includes transcript_full.jsonl", func(t *testing.T) {
		container := filepath.Join(t.TempDir(), ".t3", "userdata", "providers", "antigravity")
		require.NoError(t, os.MkdirAll(container, 0o755))
		watch := antigravityCLIContainerWatchRoot(container)
		assert.Contains(t, watch.IncludeGlobs, "transcript_full.jsonl")
		assert.Contains(t, watch.IncludeGlobs, "transcript.jsonl")
	})
}

// The compact transcript.jsonl writes every argument value as a JSON literal
// inside a string; transcript_full.jsonl and older compact logs write plain
// JSON, where a string holding JSON text is the text the agent sent.
func TestAntigravityBrainTranscriptToolArgsFollowFileEncoding(t *testing.T) {
	const id = "11112222-3333-4444-5555-666677779999"
	tests := []struct {
		name  string
		write func(t *testing.T, root, id, body string) string
		args  string
		want  string
	}{
		{
			name:  "full transcript keeps JSON file content as text",
			write: testjsonl.WriteAntigravityBrainFullTranscript,
			args:  `{"Path":"/w/package.json","Content":"{\n  \"name\": \"x\"\n}\n","Overwrite":true}`,
			want:  `{"Path":"/w/package.json","Content":"{\n  \"name\": \"x\"\n}\n","Overwrite":true}`,
		},
		{
			name:  "full transcript keeps a quoted phrase and its siblings",
			write: testjsonl.WriteAntigravityBrainFullTranscript,
			args:  `{"Query":"\"exact phrase\"","Tag":"123","Flag":"true"}`,
			want:  `{"Query":"\"exact phrase\"","Tag":"123","Flag":"true"}`,
		},
		{
			name:  "compact transcript unwraps every value once",
			write: testjsonl.WriteAntigravityBrainTranscript,
			args:  `{"Path":"\"/w/package.json\"","Content":"\"{\\\"name\\\": \\\"x\\\"}\"","Overwrite":"true","Lines":"[1,2]"}`,
			want:  `{"Path":"/w/package.json","Content":"{\"name\": \"x\"}","Overwrite":true,"Lines":[1,2]}`,
		},
		{
			name:  "compact transcript unwraps the values beside a truncated one",
			write: testjsonl.WriteAntigravityBrainTranscript,
			args:  `{"Path":"\"/w/notes.md\"","Content":"\"# Notes<truncated 900 bytes>","Overwrite":"true"}`,
			want:  `{"Path":"/w/notes.md","Content":"\"# Notes<truncated 900 bytes>","Overwrite":true}`,
		},
		{
			name:  "older compact transcript with plain values stays as logged",
			write: testjsonl.WriteAntigravityBrainTranscript,
			args:  `{"Path":"/w/package.json","Content":"{\"name\": \"x\"}","Tag":"123"}`,
			want:  `{"Path":"/w/package.json","Content":"{\"name\": \"x\"}","Tag":"123"}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:00:00Z","content":"write the file"}` + "\n" +
				`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:01Z","tool_calls":[{"name":"write_file","args":` + tc.args + `}]}` + "\n"
			path := tc.write(t, t.TempDir(), id, body)

			_, msgs, err := parseAntigravityBrainTranscriptSession(path, id, "proj", "devbox")
			require.NoError(t, err)
			require.Len(t, msgs, 2)
			require.Len(t, msgs[1].ToolCalls, 1)
			assert.JSONEq(t, tc.want, msgs[1].ToolCalls[0].InputJSON)
		})
	}
}

// TestRenderAntigravityBrainToolOutputs pins how tool outputs, which the brain
// logs as MODEL steps, pair with their calls: in call order, with IDs derived
// from the step. An output with no pending call keeps its text.
func TestRenderAntigravityBrainToolOutputs(t *testing.T) {
	planner := antigravityBrainTranscriptEntry{
		stepIndex: 3, hasStepIndex: true, source: "MODEL", stepType: "PLANNER_RESPONSE",
		toolCalls: []ParsedToolCall{
			{ToolName: "read_file", Category: "Read"},
			{ToolName: "run_command", Category: "Bash"},
		},
	}
	typed := func(idx int64, stepType, text string) antigravityBrainTranscriptEntry {
		return antigravityBrainTranscriptEntry{
			stepIndex: idx, hasStepIndex: true, source: "MODEL", stepType: stepType, status: "DONE",
			content: "Created At: 2026-11-30T20:43:42Z\nCompleted At: 2026-11-30T20:43:43Z\n" + text,
		}
	}
	output := func(idx int64, text string) antigravityBrainTranscriptEntry {
		return typed(idx, "GENERIC", text)
	}
	tests := []struct {
		name        string
		entries     []antigravityBrainTranscriptEntry
		wantCalls   []string
		wantResults [][2]string // tool use ID, output text
		wantProse   []string    // content of messages without tool results
	}{
		{
			name:        "every call logged an output pairs in call order",
			entries:     []antigravityBrainTranscriptEntry{planner, output(4, "file text"), output(5, "exit 0")},
			wantCalls:   []string{"brain:3:0", "brain:3:1"},
			wantResults: [][2]string{{"brain:3:0", "file text"}, {"brain:3:1", "exit 0"}},
			wantProse:   []string{"[Read: read_file]\n[Bash: run_command]"},
		},
		{
			name:        "typed tool output pairs like a generic one",
			entries:     []antigravityBrainTranscriptEntry{planner, typed(4, "VIEW_FILE", "file text"), typed(5, "RUN_COMMAND", "exit 0")},
			wantCalls:   []string{"brain:3:0", "brain:3:1"},
			wantResults: [][2]string{{"brain:3:0", "file text"}, {"brain:3:1", "exit 0"}},
			wantProse:   []string{"[Read: read_file]\n[Bash: run_command]"},
		},
		{
			name:        "a call without an output does not take the next call's",
			entries:     []antigravityBrainTranscriptEntry{planner, output(5, "exit 0")},
			wantCalls:   []string{"brain:3:0", "brain:3:1"},
			wantResults: [][2]string{{"brain:3:1", "exit 0"}},
			wantProse:   []string{"[Read: read_file]\n[Bash: run_command]"},
		},
		{
			name:        "a gap in the log keeps call order when every output is there",
			entries:     []antigravityBrainTranscriptEntry{planner, output(5, "file text"), output(6, "exit 0")},
			wantCalls:   []string{"brain:3:0", "brain:3:1"},
			wantResults: [][2]string{{"brain:3:0", "file text"}, {"brain:3:1", "exit 0"}},
			wantProse:   []string{"[Read: read_file]\n[Bash: run_command]"},
		},
		{
			name:      "output without a pending call stays visible",
			entries:   []antigravityBrainTranscriptEntry{output(4, "stray output")},
			wantProse: []string{"stray output"},
		},
		{
			name: "thinking-only model turn has empty dialogue",
			entries: []antigravityBrainTranscriptEntry{{
				stepIndex: 6, source: "MODEL", stepType: "PLANNER_RESPONSE", status: "DONE",
				thinking: "internal reasoning only",
			}},
			wantProse: []string{""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			steps := renderAntigravityBrainTranscriptSteps(tt.entries)
			var calls []string
			var results [][2]string
			var prose []string
			for _, step := range steps {
				assert.Equal(t, new(""), step.msg.DialogueText,
					"tool-only, tool-output, and thinking-only steps have no visible dialogue")
				for _, call := range step.msg.ToolCalls {
					calls = append(calls, call.ToolUseID)
				}
				for _, result := range step.msg.ToolResults {
					assert.Equal(t, RoleUser, step.msg.Role)
					assert.Empty(t, step.msg.Content)
					results = append(results, [2]string{result.ToolUseID, result.DecodedContent()})
				}
				if len(step.msg.ToolResults) == 0 {
					prose = append(prose, step.msg.Content)
				}
			}
			assert.Equal(t, tt.wantCalls, calls)
			assert.Equal(t, tt.wantResults, results)
			assert.Equal(t, tt.wantProse, prose)
		})
	}
}

// TestAntigravityBrainTranscriptMarksFailedToolOutputs pins that a tool step
// the brain logged with status ERROR keeps that outcome when no database step
// records it. The engine stores an outcome only for a result with a Source.
func TestAntigravityBrainTranscriptMarksFailedToolOutputs(t *testing.T) {
	t.Parallel()
	const (
		id         = "0a0a0a0a-1111-4222-8333-444444444444"
		transcript = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:00:00Z","content":"read both files"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:01Z","tool_calls":[{"name":"view_file","args":{"AbsolutePath":"/w/a.go"}},{"name":"view_file","args":{"AbsolutePath":"/w/b.go"}}]}
{"step_index":2,"source":"MODEL","type":"GENERIC","status":"ERROR","created_at":"2026-12-07T12:00:02Z","content":"Created At: 2026-12-07T12:00:02Z\nCompleted At: 2026-12-07T12:00:02Z\nfile /w/a.go does not exist"}
{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-07T12:00:03Z","content":"Created At: 2026-12-07T12:00:03Z\nCompleted At: 2026-12-07T12:00:03Z\npackage b"}
{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:04Z","content":"Only b.go exists."}
`
	)
	tests := []struct {
		name  string
		parse func(t *testing.T) []ParsedMessage
	}{
		{
			name: "IDE conversation without a database",
			parse: func(t *testing.T) []ParsedMessage {
				t.Helper()
				root := t.TempDir()
				testjsonl.WriteAntigravityBrainTranscript(t, root, id, transcript)
				provider := newAntigravityProviderForRoots(t, root)
				sources, err := provider.Discover(t.Context())
				require.NoError(t, err)
				results := parseAntigravitySources(t, provider, sources)
				require.Len(t, results, 1)
				return results[0].Messages
			},
		},
		{
			name: "CLI conversation in a legacy encrypted stream",
			parse: func(t *testing.T) []ParsedMessage {
				t.Helper()
				path := antigravityCLIBrainFixture{
					pb: true, transcript: transcript,
				}.write(t, id)
				_, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
				require.NoError(t, err)
				return msgs
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var results []ParsedToolResult
			for _, msg := range tt.parse(t) {
				results = append(results, msg.ToolResults...)
			}
			require.Len(t, results, 2)
			assert.Equal(t, "file /w/a.go does not exist", results[0].DecodedContent())
			assert.Equal(t, "errored", results[0].Status)
			assert.Equal(t, "tool_result", results[0].Source)
			assert.Equal(t, "package b", results[1].DecodedContent())
			assert.Empty(t, results[1].Status)
			assert.Equal(t, "tool_result", results[1].Source)
		})
	}
}

// TestAntigravityBrainTranscriptRewindDropsAbandonedTail pins that the prompt a
// rewind resumes with ends the branch logged from its step on, for a
// conversation that has no database to show which steps are current.
func TestAntigravityBrainTranscriptRewindDropsAbandonedTail(t *testing.T) {
	t.Parallel()
	const id = "0b0b0b0b-1111-4222-8333-444444444444"
	root := t.TempDir()
	testjsonl.WriteAntigravityBrainFullTranscript(t, root, id,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:00:00Z","content":"question one"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:00:01Z","content":"answer one"}
{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:01:00Z","content":"abandoned question two"}
{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:01:01Z","content":"abandoned answer two"}
{"step_index":4,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:02:00Z","content":"abandoned question three"}
{"step_index":5,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:02:01Z","content":"abandoned answer three"}
{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T12:03:00Z","content":"new question"}
{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T12:03:01Z","content":"new answer"}
`)
	provider := newAntigravityProviderForRoots(t, root)
	sources, err := provider.Discover(t.Context())
	require.NoError(t, err)
	results := parseAntigravitySources(t, provider, sources)
	require.Len(t, results, 1)
	assert.Equal(t,
		[]string{"question one", "answer one", "new question", "new answer"},
		agyForkContents(results[0].Messages))
	assert.Equal(t, 2, results[0].Session.UserMessageCount)
}

// TestAntigravityCLIBrainTranscriptRewindClearsUnloggedSteps pins that a line
// of an abandoned branch does not stand in for a step of the new branch the
// CLI logged nothing for, such as a quota error raised outside an execution.
func TestAntigravityCLIBrainTranscriptRewindClearsUnloggedSteps(t *testing.T) {
	t.Parallel()
	const (
		id        = "0c0c0c0c-1111-4222-8333-444444444444"
		quotaText = "Individual quota reached."
		// The database starts at 2026-05-17T06:40:00Z.
		epoch = 1779000000
	)
	path := antigravityCLIBrainFixture{
		setupDB: agTestInsertSteps(
			agTestUserStep(epoch+600, "new question"),
			agTestErrorStep(epoch+601, quotaText),
			agTestUserStep(epoch+700, "continue"),
			agTestPlannerStep(epoch+701, "new answer", ""),
		),
		transcript: `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-05-17T06:40:00Z","content":"old question"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-05-17T06:40:01Z","content":"abandoned answer"}
{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-05-17T06:50:00Z","content":"new question"}
{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-05-17T06:51:40Z","content":"continue"}
{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-05-17T06:51:41Z","content":"new answer"}
`,
	}.write(t, id)
	sess, msgs, err := parseAntigravityCLITestSession(t, path, "", "m")
	require.NoError(t, err)
	assert.Equal(t, TranscriptFidelityFull, sess.TranscriptFidelity)
	require.Len(t, msgs, 4)
	assert.Equal(t, "new question", msgs[0].Content)
	assert.Contains(t, msgs[1].Content, quotaText)
	assert.Equal(t, RoleSystem, msgs[1].Role)
	assert.Equal(t, "continue", msgs[2].Content)
	assert.Equal(t, "new answer", msgs[3].Content)
}
