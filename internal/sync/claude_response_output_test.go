package sync

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Claude Code repeats a response's usage on every record of the response.
// Parallel tool calls keep those records apart, with tool results in between.
// The session total counts such a response once, however the records arrive:
// in one parse, appended one at a time, or as a rewrite of the open reply.
func TestClaudeSessionOutputCountsEachResponseOnce(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	parent := "null"
	n := 0
	record := func(kind, extra, message string) string {
		n++
		uuid := fmt.Sprintf("r%02d", n)
		line := fmt.Sprintf(`{"type":%q,"uuid":%q,"parentUuid":%s,"timestamp":"2026-01-01T10:00:%02dZ","sessionId":"out"%s,"message":%s}`,
			kind, uuid, parent, n, extra, message)
		parent = fmt.Sprintf("%q", uuid)
		return line + "\n"
	}
	prompt := func(text string) string {
		return record("user", "", fmt.Sprintf(`{"role":"user","content":%q}`, text))
	}
	toolCall := func(messageID, requestID, tool string, output int) string {
		return record("assistant", fmt.Sprintf(`,"requestId":%q`, requestID), fmt.Sprintf(
			`{"id":%q,"role":"assistant","model":"claude-opus-4-1","content":[{"type":"tool_use","id":%q,"name":"Read","input":{"file_path":"/work/%s.go"}}],"usage":{"input_tokens":10,"output_tokens":%d}}`,
			messageID, tool, tool, output))
	}
	toolResult := func(tool string) string {
		return record("user", "", fmt.Sprintf(
			`{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"package main"}]}`, tool))
	}
	reply := func(messageID string, output int) string {
		return record("assistant", "", fmt.Sprintf(
			`{"id":%q,"role":"assistant","model":"claude-opus-4-1","content":[{"type":"text","text":"done"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":%d}}`,
			messageID, output))
	}

	steps := []struct {
		name, line string
		want       int
	}{
		{"prompt", prompt("read four files"), 0},
		{"first tool call", toolCall("m1", "q1", "t1", 5), 5},
		{"its result", toolResult("t1"), 5},
		{"same response after a result", toolCall("m1", "q1", "t2", 5), 5},
		{"open reply grows", toolCall("m1", "q1", "t3", 900), 900},
		{"second result", toolResult("t2"), 900},
		{"same response, no more output", toolCall("m1", "q1", "t4", 900), 900},
		{"open reply repeats", toolCall("m1", "q1", "t5", 900), 900},
		{"third result", toolResult("t3"), 900},
		{"retried request", toolCall("m1", "q2", "t6", 40), 940},
		{"fourth result", toolResult("t4"), 940},
		{"no request ID", reply("m2", 7), 947},
		{"second prompt", prompt("go on"), 947},
		{"no response ID", reply("", 3), 950},
		{"third prompt", prompt("go on again"), 950},
		{"another without a response ID", reply("", 3), 953},
		{"fourth prompt", prompt("read two more"), 953},
		{
			"several records in one append",
			toolCall("m3", "q3", "t7", 20) + toolResult("t7") + toolCall("m3", "q3", "t8", 60) + toolResult("t8"),
			1013,
		},
	}

	fx := newEngineFixture(t)
	t.Cleanup(fx.engine.Close)
	path := filepath.Join(fx.claudeDir, "proj", "out.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	var written strings.Builder
	for i, step := range steps {
		appendFile(t, path, step.line)
		written.WriteString(step.line)
		fx.engine.SyncPaths([]string{path})

		clean := newEngineFixture(t)
		cleanPath := filepath.Join(clean.claudeDir, "proj", "out.jsonl")
		require.NoError(t, os.MkdirAll(filepath.Dir(cleanPath), 0o755))
		require.NoError(t, os.WriteFile(cleanPath, []byte(written.String()), 0o600))
		require.Equal(t, 1, clean.engine.SyncAll(ctx, nil).Synced)

		for name, database := range map[string]*engineFixture{"appended": fx, "full parse": clean} {
			sess, err := database.db.GetSessionFull(ctx, "out")
			require.NoError(t, err)
			require.NotNil(t, sess)
			assert.Equal(t, step.want, sess.TotalOutputTokens, "%s, %s: session total", step.name, name)
			usage, err := database.db.GetSessionUsage(ctx, "out", false)
			require.NoError(t, err)
			assert.Equal(t, step.want, usage.TotalOutputTokens, "%s, %s: session usage", step.name, name)
			assert.Equal(t, name == "appended" && i > 0, sess.LastWriteIncremental, "%s, %s: append path", step.name, name)
		}
		clean.engine.Close()
	}
}
