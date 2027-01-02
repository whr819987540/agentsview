package service_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/service"
	"go.kenn.io/agentsview/internal/sync"
	"go.kenn.io/agentsview/internal/testjsonl"
)

// Thread and rollout IDs are UUIDv7 values whose first 48 bits hold the
// creation time in milliseconds, as Codex writes them.
const (
	codexForkRootID   = "019f3278-b7c0-7000-8000-000000000001" // 2026-07-05T13:30:00Z
	codexForkParentID = "019f328e-b0c0-7000-8000-000000000002" // 2026-07-05T13:54:00Z
	codexForkChildID  = "019f329f-fa88-7000-8000-000000000003" // 2026-07-05T14:12:53Z
	codexForkPageID   = "019f3283-b440-7000-8000-000000000004" // 2026-07-05T13:42:00Z
)

// codexForkRollouts syncs rollouts written to one Codex root and reads fork
// context through the service.
type codexForkRollouts struct {
	root     string
	database *db.DB
	engine   *sync.Engine
	svc      service.SessionService
}

func newCodexForkRollouts(t *testing.T) *codexForkRollouts {
	t.Helper()
	r := &codexForkRollouts{root: t.TempDir(), database: dbtest.OpenTestDB(t)}
	r.engine = sync.NewEngine(t.Context(), r.database, sync.EngineConfig{
		AgentDirs: map[parser.AgentType][]string{parser.AgentCodex: {r.root}},
		Machine:   "local",
	})
	t.Cleanup(r.engine.Close)
	r.svc = service.NewDirectBackend(r.database, r.engine)
	return r
}

func (r *codexForkRollouts) write(t *testing.T, key string, lines ...string) string {
	t.Helper()
	dir := filepath.Join(r.root, "2026", "07", "05")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, "rollout-2026-07-05T13-00-00-"+key+".jsonl")
	require.NoError(t, os.WriteFile(path, []byte(testjsonl.JoinJSONL(lines...)), 0o600))
	return path
}

func (r *codexForkRollouts) context(t *testing.T, id string) []string {
	t.Helper()
	r.engine.SyncAll(t.Context(), nil)
	list, err := r.svc.Messages(t.Context(), "codex:"+id, service.MessageFilter{
		IncludeForkContext: true, Limit: 50,
	})
	require.NoError(t, err)
	return messageContents(list.Messages)
}

// codexPagedLines numbers records the way a paginated rollout does. A forked
// rollout goes on counting from the end of its history_base.
func codexPagedLines(first int, lines ...string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = fmt.Sprintf(`{"ordinal":%d,%s`, first+i, line[1:])
	}
	return out
}

func codexPagedMeta(id, ts string, extra map[string]any) string {
	fields := map[string]any{"history_mode": "paginated", "timestamp": ts}
	maps.Copy(fields, extra)
	return testjsonl.CodexSessionMetaWithFieldsJSON(id, "/tmp", "user", ts, fields)
}

func codexHistoryBase(rollout string, end int) map[string]any {
	return map[string]any{"thread_id": rollout, "end_ordinal_exclusive": end}
}

// codexTurn is one turn: its context, a prompt, and an answer.
func codexTurn(turnID, ts, text string) []string {
	return []string{
		testjsonl.CodexTurnContextWithIDJSON("gpt-5.5", turnID, ts),
		testjsonl.CodexMsgJSON("user", text+" question", ts),
		testjsonl.CodexMsgJSON("assistant", text+" answer", ts),
	}
}

func joinLines(groups ...[]string) []string {
	var out []string
	for _, group := range groups {
		out = append(out, group...)
	}
	return out
}

// codexPagedRoot is a paginated thread with three turns: ordinals 1-3, 4-6,
// and 7-9.
func codexPagedRoot() []string {
	return codexPagedLines(0, joinLines(
		[]string{codexPagedMeta(codexForkRootID, "2026-07-05T13:30:00Z", nil)},
		codexTurn("019f3278-b7c0-7000-8000-0000000000a1", "2026-07-05T13:30:00Z", "first"),
		codexTurn("019f327d-4ba0-7000-8000-0000000000a2", "2026-07-05T13:35:00Z", "second"),
		codexTurn("019f3281-df80-7000-8000-0000000000a3", "2026-07-05T13:40:00Z", "third"),
	)...)
}

func codexChildTurn() []string {
	return codexTurn("019f32e6-94c0-7000-8000-0000000000af", "2026-07-05T15:30:00Z", "child")
}

// A paginated fork copies nothing: its history_base names the rollout it
// continues and the first record it does not inherit.
func TestCodexPaginatedForkContextEndsAtHistoryBase(t *testing.T) {
	t.Parallel()
	r := newCodexForkRollouts(t)
	r.write(t, codexForkRootID, codexPagedRoot()...)
	r.write(t, codexForkChildID, codexPagedLines(4, joinLines(
		[]string{codexPagedMeta(codexForkChildID, "2026-07-05T14:12:53Z", map[string]any{
			"forked_from_id": codexForkRootID, "history_base": codexHistoryBase(codexForkRootID, 4),
		})},
		codexChildTurn(),
	)...)...)

	assert.Equal(t, []string{
		"first question", "first answer",
		"codex:" + codexForkRootID,
		"child question", "child answer",
	}, r.context(t, codexForkChildID))
}

// Without the parent's rollout, the fork's creation time bounds what it can
// have inherited. Its first message can come much later.
func TestCodexPaginatedForkContextWithoutParentRollout(t *testing.T) {
	t.Parallel()
	r := newCodexForkRollouts(t)
	parentPath := r.write(t, codexForkRootID, codexPagedLines(0, joinLines(
		[]string{codexPagedMeta(codexForkRootID, "2026-07-05T13:30:00Z", nil)},
		codexTurn("019f3278-b7c0-7000-8000-0000000000a1", "2026-07-05T13:30:00Z", "first"),
		codexTurn("019f32c4-d808-7000-8000-0000000000a4", "2026-07-05T14:53:09Z", "later"),
	)...)...)
	r.write(t, codexForkChildID, codexPagedLines(4, joinLines(
		[]string{codexPagedMeta(codexForkChildID, "2026-07-05T14:12:53Z", map[string]any{
			"forked_from_id": codexForkRootID, "history_base": codexHistoryBase(codexForkRootID, 4),
		})},
		codexChildTurn(),
	)...)...)
	r.engine.SyncAll(t.Context(), nil)
	require.NoError(t, os.Remove(parentPath))

	assert.Equal(t, []string{
		"first question", "first answer",
		"codex:" + codexForkRootID,
		"child question", "child answer",
	}, r.context(t, codexForkChildID))
}

// A fork taken inside the history its parent inherited names the
// grandparent's rollout, so none of the parent's own turns belong to it.
func TestCodexPaginatedForkContextFromInheritedHistory(t *testing.T) {
	t.Parallel()
	r := newCodexForkRollouts(t)
	r.write(t, codexForkRootID, codexPagedRoot()...)
	r.write(t, codexForkParentID, codexPagedLines(7, joinLines(
		[]string{codexPagedMeta(codexForkParentID, "2026-07-05T13:54:00Z", map[string]any{
			"forked_from_id": codexForkRootID, "history_base": codexHistoryBase(codexForkRootID, 7),
		})},
		codexTurn("019f3290-8580-7000-8000-0000000000a5", "2026-07-05T13:56:00Z", "parent"),
	)...)...)
	r.write(t, codexForkChildID, codexPagedLines(4, joinLines(
		[]string{codexPagedMeta(codexForkChildID, "2026-07-05T14:12:53Z", map[string]any{
			"forked_from_id": codexForkParentID, "history_base": codexHistoryBase(codexForkRootID, 4),
		})},
		codexChildTurn(),
	)...)...)

	assert.Equal(t, []string{
		"first question", "first answer",
		"codex:" + codexForkParentID,
		"child question", "child answer",
	}, r.context(t, codexForkChildID))
	assert.Equal(t, []string{
		"first question", "first answer", "second question", "second answer",
		"codex:" + codexForkRootID,
		"parent question", "parent answer",
	}, r.context(t, codexForkParentID))
}

// Forking a thread after thread/revert names the revert page's rollout. The
// page itself continues an earlier rollout, without the turns the user undid.
func TestCodexPaginatedForkContextFromRevertPage(t *testing.T) {
	t.Parallel()
	r := newCodexForkRollouts(t)
	r.write(t, codexForkRootID, codexPagedRoot()...)
	r.write(t, codexForkRootID+"_"+codexForkPageID, codexPagedLines(4, joinLines(
		[]string{codexPagedMeta(codexForkRootID, "2026-07-05T13:42:00Z", map[string]any{
			"history_base": codexHistoryBase(codexForkRootID, 4),
		})},
		codexTurn("019f3284-9ea0-7000-8000-0000000000a6", "2026-07-05T13:43:00Z", "redo"),
		codexTurn("019f3286-7360-7000-8000-0000000000a7", "2026-07-05T13:45:00Z", "after"),
	)...)...)
	r.write(t, codexForkChildID, codexPagedLines(8, joinLines(
		[]string{codexPagedMeta(codexForkChildID, "2026-07-05T14:12:53Z", map[string]any{
			"forked_from_id": codexForkRootID, "history_base": codexHistoryBase(codexForkPageID, 8),
		})},
		codexChildTurn(),
	)...)...)

	assert.Equal(t, []string{
		"first question", "first answer", "redo question", "redo answer",
		"codex:" + codexForkRootID,
		"child question", "child answer",
	}, r.context(t, codexForkChildID))
}

// A paginated fork taken before the first turn has no history_base and
// inherits nothing.
func TestCodexPaginatedForkContextBeforeFirstTurn(t *testing.T) {
	t.Parallel()
	r := newCodexForkRollouts(t)
	r.write(t, codexForkRootID, codexPagedRoot()...)
	r.write(t, codexForkChildID, codexPagedLines(0, joinLines(
		[]string{codexPagedMeta(codexForkChildID, "2026-07-05T14:12:53Z", map[string]any{
			"forked_from_id": codexForkRootID,
		})},
		codexChildTurn(),
	)...)...)

	assert.Equal(t, []string{"child question", "child answer"}, r.context(t, codexForkChildID))
}

// codexCompactedParent is a legacy thread that compacted its first two turns
// and then took a third.
func codexCompactedParent(ts string) []string {
	return joinLines(
		[]string{testjsonl.CodexSessionMetaJSON(codexForkRootID, "/tmp", "user", ts)},
		codexTurn("019f3278-b7c0-7000-8000-0000000000a1", ts, "first"),
		[]string{`{"type":"compacted","timestamp":"` + ts + `","payload":{"message":"summary"}}`},
		codexTurn("019f327d-4ba0-7000-8000-0000000000a2", ts, "second"),
	)
}

// A fork that copied its history ends where the copy ends, even when the
// parent compacted before that and took more turns before the fork was made.
func TestCodexCopiedForkContextAfterCompaction(t *testing.T) {
	t.Parallel()
	r := newCodexForkRollouts(t)
	r.write(t, codexForkRootID, joinLines(
		codexCompactedParent("2026-07-05T13:30:00Z"),
		codexTurn("019f3281-df80-7000-8000-0000000000a3", "2026-07-05T13:40:00Z", "third"),
	)...)
	r.write(t, codexForkChildID, joinLines(
		[]string{testjsonl.CodexForkedSessionMetaJSON(codexForkChildID, codexForkRootID, "/tmp", "user", "2026-07-05T14:12:53Z")},
		codexCompactedParent("2026-07-05T14:12:53Z"),
		codexChildTurn(),
	)...)

	assert.Equal(t, []string{
		"first question", "first answer", "summary", "second question", "second answer",
		"codex:" + codexForkRootID,
		"child question", "child answer",
	}, r.context(t, codexForkChildID))
}

// When the copy no longer matches the parent's stored rows, the fork's
// creation time still keeps out what the parent did afterwards.
func TestCodexCopiedForkContextMismatchStopsAtCreation(t *testing.T) {
	t.Parallel()
	r := newCodexForkRollouts(t)
	r.write(t, codexForkRootID, joinLines(
		codexCompactedParent("2026-07-05T13:30:00Z"),
		codexTurn("019f32c4-d808-7000-8000-0000000000a4", "2026-07-05T14:53:09Z", "later"),
	)...)
	r.write(t, codexForkChildID, joinLines(
		[]string{
			testjsonl.CodexForkedSessionMetaJSON(codexForkChildID, codexForkRootID, "/tmp", "user", "2026-07-05T14:12:53Z"),
			testjsonl.CodexSessionMetaJSON(codexForkRootID, "/tmp", "user", "2026-07-05T14:12:53Z"),
		},
		codexTurn("019f3278-b7c0-7000-8000-0000000000a1", "2026-07-05T14:12:53Z", "reworded"),
		codexChildTurn(),
	)...)

	assert.Equal(t, []string{
		"first question", "first answer", "summary", "second question", "second answer",
		"codex:" + codexForkRootID,
		"child question", "child answer",
	}, r.context(t, codexForkChildID))
}

// A rollback leaves hidden usage rows where the removed turn was: in the
// parent when the parent was rolled back, in the copy when the fork was.
// Neither changes which messages the fork inherited.
func TestCodexCopiedForkContextAfterRollback(t *testing.T) {
	t.Parallel()
	spent := func(ts string, output int) []string {
		return []string{testjsonl.CodexTokenCountJSON(ts, 100, output, 0)}
	}
	first := func(ts string) []string {
		return joinLines(codexTurn("019f3278-b7c0-7000-8000-0000000000a1", ts, "first"), spent(ts, 1))
	}
	second := func(ts string) []string {
		return joinLines(codexTurn("019f327d-4ba0-7000-8000-0000000000a2", ts, "second"), spent(ts, 2))
	}
	third := joinLines(codexTurn("019f3281-df80-7000-8000-0000000000a3", "2026-07-05T13:40:00Z", "third"), spent("2026-07-05T13:40:00Z", 3))
	rollBack := func(ts string) []string { return []string{testjsonl.CodexThreadRolledBackJSON(ts, 1)} }
	const parentTime, forkTime = "2026-07-05T13:30:00Z", "2026-07-05T14:12:53Z"
	for name, tt := range map[string]struct{ parent, copied [][]string }{
		"fork rolled back a copied turn": {
			parent: [][]string{first(parentTime), second(parentTime)},
			copied: [][]string{first(forkTime), second(forkTime), rollBack(forkTime)},
		},
		"parent rolled back before the fork": {
			parent: [][]string{first(parentTime), second(parentTime), rollBack(parentTime), third},
			copied: [][]string{first(forkTime), second(forkTime), rollBack(forkTime)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCodexForkRollouts(t)
			parentMeta := func(ts string) []string {
				return []string{testjsonl.CodexSessionMetaJSON(codexForkRootID, "/tmp", "user", ts)}
			}
			r.write(t, codexForkRootID, joinLines(append([][]string{parentMeta(parentTime)}, tt.parent...)...)...)
			r.write(t, codexForkChildID, joinLines(
				[]string{testjsonl.CodexForkedSessionMetaJSON(codexForkChildID, codexForkRootID, "/tmp", "user", forkTime)},
				parentMeta(forkTime), joinLines(tt.copied...), codexChildTurn(),
			)...)

			var shown []string
			for _, content := range r.context(t, codexForkChildID) {
				if content != "" {
					shown = append(shown, content)
				}
			}
			assert.Equal(t, []string{
				"first question", "first answer",
				"codex:" + codexForkRootID,
				"child question", "child answer",
			}, shown)
		})
	}
}

func TestCodexCopiedForkContextWithUnpairedSubagentNotification(t *testing.T) {
	t.Parallel()
	r := newCodexForkRollouts(t)
	notification := `<subagent_notification>{"agent_id":"019c9c96-6ee7-77c0-ba4c-380f844289d5","status":{"completed":"background finished"}}</subagent_notification>`
	copiedPrefix := func(ts string) []string {
		return joinLines(
			[]string{testjsonl.CodexSessionMetaJSON(codexForkRootID, "/tmp", "user", ts)},
			codexTurn("019f3278-b7c0-7000-8000-0000000000a1", ts, "first"),
			[]string{testjsonl.CodexMsgJSON("user", notification, ts)},
			codexTurn("019f327d-4ba0-7000-8000-0000000000a2", ts, "second"),
		)
	}
	r.write(t, codexForkRootID, joinLines(
		copiedPrefix("2026-07-05T13:30:00Z"),
		codexTurn("019f3281-df80-7000-8000-0000000000a3", "2026-07-05T13:40:00Z", "after"),
	)...)
	r.write(t, codexForkChildID, joinLines(
		[]string{testjsonl.CodexForkedSessionMetaJSON(codexForkChildID, codexForkRootID, "/tmp", "user", "2026-07-05T14:12:53Z")},
		copiedPrefix("2026-07-05T14:12:53Z"),
		codexChildTurn(),
	)...)

	assert.Equal(t, []string{
		"first question", "first answer", "background finished", "second question", "second answer",
		"codex:" + codexForkRootID,
		"child question", "child answer",
	}, r.context(t, codexForkChildID))
}

func TestCodexFormatAgentsForkContextAndHistoryBase(t *testing.T) {
	t.Parallel()
	agents := []struct {
		agent  parser.AgentType
		prefix string
	}{
		{parser.AgentTraeX, "traex:"},
		{parser.AgentAugureCode, "augure-code:"},
		{parser.AgentInterpreter, "open-interpreter:"},
	}
	for _, tc := range agents {
		t.Run(string(tc.agent)+"/paginated_revert_page", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			database := dbtest.OpenTestDB(t)
			engine := sync.NewEngine(t.Context(), database, sync.EngineConfig{
				AgentDirs: map[parser.AgentType][]string{tc.agent: {root}},
				Machine:   "local",
			})
			t.Cleanup(engine.Close)
			svc := service.NewDirectBackend(database, engine)
			writeRollout := func(key string, lines ...string) {
				dir := filepath.Join(root, "2026", "07", "05")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				path := filepath.Join(dir, "rollout-2026-07-05T13-00-00-"+key+".jsonl")
				require.NoError(t, os.WriteFile(path, []byte(testjsonl.JoinJSONL(lines...)), 0o600))
			}

			writeRollout(codexForkRootID, codexPagedRoot()...)
			writeRollout(codexForkRootID+"_"+codexForkPageID, codexPagedLines(4, joinLines(
				[]string{codexPagedMeta(codexForkRootID, "2026-07-05T13:42:00Z", map[string]any{
					"history_base": codexHistoryBase(codexForkRootID, 4),
				})},
				codexTurn("019f3284-9ea0-7000-8000-0000000000a6", "2026-07-05T13:43:00Z", "redo"),
				codexTurn("019f3286-7360-7000-8000-0000000000a7", "2026-07-05T13:45:00Z", "after"),
			)...)...)
			writeRollout(codexForkChildID, codexPagedLines(8, joinLines(
				[]string{codexPagedMeta(codexForkChildID, "2026-07-05T14:12:53Z", map[string]any{
					"forked_from_id": codexForkRootID, "history_base": codexHistoryBase(codexForkPageID, 8),
				})},
				codexChildTurn(),
			)...)...)

			engine.SyncAll(t.Context(), nil)
			list, err := svc.Messages(t.Context(), tc.prefix+codexForkChildID, service.MessageFilter{
				IncludeForkContext: true, Limit: 50,
			})
			require.NoError(t, err)
			assert.Equal(t, []string{
				"first question", "first answer", "redo question", "redo answer",
				tc.prefix + codexForkRootID,
				"child question", "child answer",
			}, messageContents(list.Messages))
		})

		t.Run(string(tc.agent)+"/copied_fork_trims_post_fork_parent_turns", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			database := dbtest.OpenTestDB(t)
			engine := sync.NewEngine(t.Context(), database, sync.EngineConfig{
				AgentDirs: map[parser.AgentType][]string{tc.agent: {root}},
				Machine:   "local",
			})
			t.Cleanup(engine.Close)
			svc := service.NewDirectBackend(database, engine)
			writeRollout := func(key string, lines ...string) {
				dir := filepath.Join(root, "2026", "07", "05")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				path := filepath.Join(dir, "rollout-2026-07-05T13-00-00-"+key+".jsonl")
				require.NoError(t, os.WriteFile(path, []byte(testjsonl.JoinJSONL(lines...)), 0o600))
			}

			writeRollout(codexForkRootID, joinLines(
				codexCompactedParent("2026-07-05T13:30:00Z"),
				codexTurn("019f3281-df80-7000-8000-0000000000a3", "2026-07-05T13:40:00Z", "third"),
			)...)
			writeRollout(codexForkChildID, joinLines(
				[]string{testjsonl.CodexForkedSessionMetaJSON(codexForkChildID, codexForkRootID, "/tmp", "user", "2026-07-05T14:12:53Z")},
				codexCompactedParent("2026-07-05T14:12:53Z"),
				codexChildTurn(),
			)...)

			engine.SyncAll(t.Context(), nil)
			list, err := svc.Messages(t.Context(), tc.prefix+codexForkChildID, service.MessageFilter{
				IncludeForkContext: true, Limit: 50,
			})
			require.NoError(t, err)
			assert.Equal(t, []string{
				"first question", "first answer", "summary", "second question", "second answer",
				tc.prefix + codexForkRootID,
				"child question", "child answer",
			}, messageContents(list.Messages))
		})
	}
}

func TestCodexCopiedForkContextWithTrailingUnpairedSubagentNotification(t *testing.T) {
	t.Parallel()
	r := newCodexForkRollouts(t)
	notification := `<subagent_notification>{"agent_id":"019c9c96-6ee7-77c0-ba4c-380f844289d5","status":{"completed":"trailing finished"}}</subagent_notification>`
	copiedPrefix := func(ts string) []string {
		return joinLines(
			[]string{testjsonl.CodexSessionMetaJSON(codexForkRootID, "/tmp", "user", ts)},
			codexTurn("019f3278-b7c0-7000-8000-0000000000a1", ts, "first"),
			[]string{testjsonl.CodexMsgJSON("user", notification, ts)},
		)
	}
	r.write(t, codexForkRootID, joinLines(
		copiedPrefix("2026-07-05T13:30:00Z"),
		codexTurn("019f3281-df80-7000-8000-0000000000a3", "2026-07-05T13:40:00Z", "after"),
	)...)
	r.write(t, codexForkChildID, joinLines(
		[]string{testjsonl.CodexForkedSessionMetaJSON(codexForkChildID, codexForkRootID, "/tmp", "user", "2026-07-05T14:12:53Z")},
		copiedPrefix("2026-07-05T14:12:53Z"),
		codexChildTurn(),
	)...)

	assert.Equal(t, []string{
		"first question", "first answer", "trailing finished",
		"codex:" + codexForkRootID,
		"child question", "child answer",
	}, r.context(t, codexForkChildID))
}

func TestCodexFormatAgentsRemoteHostPrefixedHistoryBase(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent  parser.AgentType
		prefix string
	}{
		{parser.AgentTraeX, "traex:"},
		{parser.AgentAugureCode, "augure-code:"},
		{parser.AgentInterpreter, "open-interpreter:"},
	} {
		t.Run(string(tc.agent), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			database := dbtest.OpenTestDB(t)
			svc := service.NewDirectBackend(database, nil)
			writeRollout := func(key string, lines ...string) string {
				dir := filepath.Join(root, "2026", "07", "05")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				path := filepath.Join(dir, "rollout-2026-07-05T13-00-00-"+key+".jsonl")
				require.NoError(t, os.WriteFile(path, []byte(testjsonl.JoinJSONL(lines...)), 0o600))
				return path
			}

			rootPath := writeRollout(codexForkRootID, codexPagedRoot()...)
			pagePath := writeRollout(codexForkRootID+"_"+codexForkPageID, codexPagedLines(4, joinLines(
				[]string{codexPagedMeta(codexForkRootID, "2026-07-05T13:42:00Z", map[string]any{
					"history_base": codexHistoryBase(codexForkRootID, 4),
				})},
				codexTurn("019f3284-9ea0-7000-8000-0000000000a6", "2026-07-05T13:43:00Z", "redo"),
				codexTurn("019f3286-7360-7000-8000-0000000000a7", "2026-07-05T13:45:00Z", "after"),
			)...)...)
			childPath := writeRollout(codexForkChildID, codexPagedLines(8, joinLines(
				[]string{codexPagedMeta(codexForkChildID, "2026-07-05T14:12:53Z", map[string]any{
					"forked_from_id": codexForkRootID, "history_base": codexHistoryBase(codexForkPageID, 8),
				})},
				codexChildTurn(),
			)...)...)

			const host = "remote~"
			rootID := host + tc.prefix + codexForkRootID
			pageID := host + tc.prefix + codexForkRootID + "_" + codexForkPageID
			childID := host + tc.prefix + codexForkChildID

			seedSession := func(id, parent, rel, filePath, startedAt string, msgs []db.Message) {
				var parentPtr *string
				if parent != "" {
					parentPtr = new(parent)
				}
				require.NoError(t, database.UpsertSession(t.Context(), db.Session{
					ID:               id,
					Project:          "demo",
					Machine:          "remote",
					Agent:            string(tc.agent),
					ParentSessionID:  parentPtr,
					RelationshipType: rel,
					FilePath:         new(filePath),
					StartedAt:        new(startedAt),
					EndedAt:          new(startedAt),
					MessageCount:     len(msgs),
				}))
				require.NoError(t, database.InsertMessages(t.Context(), msgs))
			}

			seedSession(rootID, "", "", rootPath, "2026-07-05T13:30:00Z", []db.Message{
				{SessionID: rootID, Ordinal: 0, Role: "user", Content: "first question", ContentLength: 14, Timestamp: "2026-07-05T13:30:00Z"},
				{SessionID: rootID, Ordinal: 1, Role: "assistant", Content: "first answer", ContentLength: 12, Timestamp: "2026-07-05T13:30:00Z"},
				{SessionID: rootID, Ordinal: 2, Role: "user", Content: "second question", ContentLength: 15, Timestamp: "2026-07-05T13:35:00Z"},
				{SessionID: rootID, Ordinal: 3, Role: "assistant", Content: "second answer", ContentLength: 13, Timestamp: "2026-07-05T13:35:00Z"},
			})
			seedSession(pageID, rootID, "continuation", pagePath, "2026-07-05T13:42:00Z", []db.Message{
				{SessionID: pageID, Ordinal: 0, Role: "user", Content: "redo question", ContentLength: 13, Timestamp: "2026-07-05T13:43:00Z"},
				{SessionID: pageID, Ordinal: 1, Role: "assistant", Content: "redo answer", ContentLength: 11, Timestamp: "2026-07-05T13:43:00Z"},
				{SessionID: pageID, Ordinal: 2, Role: "user", Content: "after question", ContentLength: 14, Timestamp: "2026-07-05T13:45:00Z"},
				{SessionID: pageID, Ordinal: 3, Role: "assistant", Content: "after answer", ContentLength: 12, Timestamp: "2026-07-05T13:45:00Z"},
			})
			seedSession(childID, rootID, "fork", childPath, "2026-07-05T15:30:00Z", []db.Message{
				{SessionID: childID, Ordinal: 0, Role: "user", Content: "child question", ContentLength: 14, Timestamp: "2026-07-05T15:30:00Z"},
				{SessionID: childID, Ordinal: 1, Role: "assistant", Content: "child answer", ContentLength: 12, Timestamp: "2026-07-05T15:30:00Z"},
			})

			list, err := svc.Messages(t.Context(), childID, service.MessageFilter{
				IncludeForkContext: true, Limit: 50,
			})
			require.NoError(t, err)
			assert.Equal(t, []string{
				"first question", "first answer", "redo question", "redo answer",
				rootID,
				"child question", "child answer",
			}, messageContents(list.Messages))
		})
	}
}
