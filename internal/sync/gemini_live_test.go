package sync_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/parser"
)

// TestSyncGeminiRewindReplacesStoredMessages pins that a rewind recorded after
// the abandoned turn was stored removes that turn from the archive, and that
// the turn sent next is stored although it takes ordinals already in use. The
// tokens of the abandoned reply stay counted.
func TestSyncGeminiRewindReplacesStoredMessages(t *testing.T) {
	t.Parallel()
	env := setupSingleAgentTestEnv(t, parser.AgentGemini)
	const sessionID = "gemini:sess-rewind"
	path := filepath.Join(env.geminiDir, "tmp", "project", "chats",
		"session-2026-04-23T16-12-rewind.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	content := `{"sessionId":"sess-rewind","projectHash":"hash","startTime":"2026-04-23T16:12:42Z","lastUpdated":"2026-04-23T16:12:42Z","kind":"main"}
{"id":"u1","timestamp":"2026-04-23T16:12:43Z","type":"user","content":[{"text":"question one"}]}
{"id":"g1","timestamp":"2026-04-23T16:12:44Z","type":"gemini","content":"answer one","tokens":{"input":100,"output":10,"cached":0},"model":"gemini-3.1-pro"}
{"id":"u2","timestamp":"2026-04-23T16:12:45Z","type":"user","content":[{"text":"abandoned question"}]}
{"id":"g2","timestamp":"2026-04-23T16:12:46Z","type":"gemini","content":"abandoned answer","tokens":{"input":250,"output":20,"cached":0},"model":"gemini-3.1-pro"}
`
	appendAndSync := func(lines string) {
		t.Helper()
		content += lines
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		require.NoError(t, env.engine.SyncPathsContext(t.Context(), []string{path}))
	}
	visible := func() []string {
		t.Helper()
		var out []string
		for _, msg := range fetchMessages(t, env.db, sessionID) {
			if !msg.IsSystem {
				out = append(out, msg.Content)
			}
		}
		return out
	}
	tokens := func() (int, int) {
		t.Helper()
		daily, err := env.db.GetDailyUsage(t.Context(), db.UsageFilter{Timezone: "UTC"})
		require.NoError(t, err)
		return daily.Totals.InputTokens, daily.Totals.OutputTokens
	}

	appendAndSync("")
	require.Equal(t, []string{
		"question one", "answer one", "abandoned question", "abandoned answer",
	}, visible())
	input, output := tokens()
	require.Equal(t, 30, output)

	appendAndSync(`{"$rewindTo":"u2"}` + "\n")
	assert.Equal(t, []string{"question one", "answer one"}, visible())
	rewoundInput, rewoundOutput := tokens()
	assert.Equal(t, input, rewoundInput)
	assert.Equal(t, output, rewoundOutput)

	appendAndSync(`{"id":"u3","timestamp":"2026-04-23T16:12:48Z","type":"user","content":[{"text":"new question"}]}
{"id":"g3","timestamp":"2026-04-23T16:12:49Z","type":"gemini","content":"new answer","tokens":{"input":300,"output":30,"cached":0},"model":"gemini-3.1-pro"}
`)
	assert.Equal(t, []string{
		"question one", "answer one", "new question", "new answer",
	}, visible())
	_, output = tokens()
	assert.Equal(t, 60, output)
	sess, err := env.db.GetSession(t.Context(), sessionID)
	require.NoError(t, err)
	require.NotNil(t, sess)
	assert.Equal(t, 2, sess.UserMessageCount)
}

// TestSyncGeminiStoresTokensOfRewrittenReply pins that tokens Gemini CLI adds
// by writing a stored reply again reach the archive and Usage once.
func TestSyncGeminiStoresTokensOfRewrittenReply(t *testing.T) {
	t.Parallel()
	env := setupSingleAgentTestEnv(t, parser.AgentGemini)
	path := filepath.Join(env.geminiDir, "tmp", "project", "chats",
		"session-2026-04-23T16-12-tokens.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	const withTokens = `{"id":"g1","timestamp":"2026-04-23T16:12:44Z","type":"gemini","content":"answer one","tokens":{"input":1000,"output":10,"cached":400},"model":"gemini-3.1-pro"}
`
	content := `{"sessionId":"sess-tokens","projectHash":"hash","startTime":"2026-04-23T16:12:42Z","lastUpdated":"2026-04-23T16:12:42Z","kind":"main"}
{"id":"u1","timestamp":"2026-04-23T16:12:43Z","type":"user","content":[{"text":"question one"}]}
{"id":"g1","timestamp":"2026-04-23T16:12:44Z","type":"gemini","content":"answer one","model":"gemini-3.1-pro"}
`
	for _, lines := range []string{"", withTokens, withTokens} {
		content += lines
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		require.NoError(t, env.engine.SyncPathsContext(t.Context(), []string{path}))
	}
	msgs := fetchMessages(t, env.db, "gemini:sess-tokens")
	require.Len(t, msgs, 2)
	assert.Equal(t, 1000, msgs[1].ContextTokens)
	assert.Equal(t, 10, msgs[1].OutputTokens)
	daily, err := env.db.GetDailyUsage(t.Context(), db.UsageFilter{Timezone: "UTC"})
	require.NoError(t, err)
	assert.Equal(t, 600, daily.Totals.InputTokens)
	assert.Equal(t, 400, daily.Totals.CacheReadTokens)
	assert.Equal(t, 10, daily.Totals.OutputTokens)
}
