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

// claudeLiveTranscript is a session that Claude Code is still writing. Its
// last record names a saved tool output, so the parser calls the engine's
// stored path resolver while it reads the file. A test appends from there to
// reproduce, without timing, a record written during the read. A compacted
// transcript whose boundary names no earlier record is read in file order, and
// such a session skips the fork check that would notice a repeated record.
func claudeLiveTranscript(compacted bool) string {
	lines := []string{
		`{"type":"user","uuid":"u1","parentUuid":null,"timestamp":"2026-01-01T10:00:00Z","sessionId":"live","message":{"role":"user","content":"first prompt"}}`,
	}
	parent := "u1"
	if compacted {
		lines = append(lines,
			`{"type":"system","subtype":"compact_boundary","uuid":"cb","parentUuid":null,"timestamp":"2026-01-01T10:00:02Z","sessionId":"live","content":"Conversation compacted"}`,
			`{"type":"user","isCompactSummary":true,"uuid":"cs","parentUuid":"cb","timestamp":"2026-01-01T10:00:02Z","sessionId":"live","message":{"role":"user","content":"summary"}}`,
		)
		parent = "cs"
	}
	lines = append(lines,
		fmt.Sprintf(`{"type":"assistant","uuid":"a1","parentUuid":%q,"timestamp":"2026-01-01T10:00:03Z","sessionId":"live","requestId":"req1","message":{"id":"m1","role":"assistant","model":"claude-opus-4-1","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"make"}}],"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":20}}}`, parent),
		`{"type":"user","uuid":"r1","parentUuid":"a1","timestamp":"2026-01-01T10:00:04Z","sessionId":"live","toolUseResult":{"persistedOutputPath":"/saved/output.txt"},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"<persisted-output>\nFull output saved to: /saved/output.txt"}]}}`,
	)
	return strings.Join(lines, "\n") + "\n"
}

// A record that Claude Code appends while a full parse reads the transcript
// is stored once: the parse covers only the bytes it reports, and the next
// sync appends the rest without parsing the whole file again.
func TestClaudeRecordAppendedDuringFullParseIsStoredOnce(t *testing.T) {
	t.Parallel()
	const late = `{"type":"user","uuid":"u2","parentUuid":"r1","timestamp":"2026-01-01T10:00:05Z","sessionId":"live","message":{"role":"user","content":"late prompt"}}` + "\n"
	for _, compacted := range []bool{true, false} {
		// firstWrite is how much of the record lands during the parse.
		for name, firstWrite := range map[string]int{
			"whole record": len(late),
			"half record":  len(late) / 2,
		} {
			t.Run(fmt.Sprintf("compacted=%t/%s", compacted, name), func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				fx := newEngineFixture(t)
				t.Cleanup(fx.engine.Close)
				path := filepath.Join(fx.claudeDir, "proj", "live.jsonl")
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(claudeLiveTranscript(compacted)), 0o600))

				appended := false
				fx.engine.storedPathResolver = func(stored string) (string, bool) {
					if !appended && strings.HasSuffix(stored, "output.txt") {
						appended = true
						appendFile(t, path, late[:firstWrite])
					}
					return "", false
				}
				require.Equal(t, 1, fx.engine.SyncAll(ctx, nil).Synced)
				require.True(t, appended, "the record must land during the parse")
				appendFile(t, path, late[firstWrite:])

				fx.engine.SyncPaths([]string{path})
				msgs, err := fx.db.GetAllMessages(ctx, "live")
				require.NoError(t, err)
				count := 0
				for _, m := range msgs {
					if m.Content == "late prompt" {
						count++
					}
				}
				assert.Equal(t, 1, count, "stored copies of the late prompt")

				sess, err := fx.db.GetSessionFull(ctx, "live")
				require.NoError(t, err)
				require.NotNil(t, sess)
				assert.True(t, sess.LastWriteIncremental, "the append must not need a full parse")
				info, err := os.Stat(path)
				require.NoError(t, err)
				hash, err := ComputeFileHashPrefix(path, info.Size())
				require.NoError(t, err)
				require.NotNil(t, sess.FileSize)
				require.NotNil(t, sess.FileHash)
				assert.Equal(t, info.Size(), *sess.FileSize)
				assert.Equal(t, hash, *sess.FileHash)
				assert.Zero(t, fx.engine.SyncAll(ctx, nil).Synced, "an unchanged transcript is not parsed again")
			})
		}
	}
}
