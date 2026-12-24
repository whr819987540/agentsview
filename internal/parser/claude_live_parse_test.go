package parser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A full parse covers exactly the bytes its fingerprint describes, so the
// stored size and hash agree and an append from that size neither repeats nor
// skips a record, whenever the transcript grew.
func TestClaudeFullParseCoversFingerprintedBytes(t *testing.T) {
	t.Parallel()
	head := strings.Join([]string{
		`{"type":"user","uuid":"u1","parentUuid":null,"timestamp":"2026-01-01T10:00:00Z","sessionId":"live","message":{"role":"user","content":"first prompt"}}`,
		`{"type":"system","subtype":"compact_boundary","uuid":"cb","parentUuid":null,"timestamp":"2026-01-01T10:00:02Z","sessionId":"live","content":"Conversation compacted"}`,
		`{"type":"user","isCompactSummary":true,"uuid":"cs","parentUuid":"cb","timestamp":"2026-01-01T10:00:02Z","sessionId":"live","message":{"role":"user","content":"summary"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"cs","timestamp":"2026-01-01T10:00:03Z","sessionId":"live","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"make"}}]}}`,
		`{"type":"user","uuid":"r1","parentUuid":"a1","timestamp":"2026-01-01T10:00:04Z","sessionId":"live","toolUseResult":{"persistedOutputPath":"/saved/output.txt"},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"<persisted-output>\nFull output saved to: /saved/output.txt"}]}}`,
	}, "\n") + "\n"
	late := `{"type":"user","uuid":"u2","parentUuid":"r1","timestamp":"2026-01-01T10:00:05Z","sessionId":"live","message":{"role":"user","content":"late prompt"}}` + "\n"

	for _, when := range []string{"after the fingerprint", "during the parse"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			path := filepath.Join(root, "proj", "live.jsonl")
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.WriteFile(path, []byte(head), 0o600))
			appended := false
			appendLate := func() {
				if appended {
					return
				}
				appended = true
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
				require.NoError(t, err)
				_, err = f.WriteString(late)
				require.NoError(t, err)
				require.NoError(t, f.Close())
			}

			provider, ok := NewProvider(AgentClaude, ProviderConfig{Roots: []string{root}, Machine: "local"})
			require.True(t, ok)
			sources, err := provider.Discover(t.Context())
			require.NoError(t, err)
			require.Len(t, sources, 1)
			fingerprint, err := provider.Fingerprint(t.Context(), sources[0])
			require.NoError(t, err)
			if when == "after the fingerprint" {
				appendLate()
			}
			outcome, err := provider.Parse(t.Context(), ParseRequest{
				Source: sources[0], Fingerprint: fingerprint,
				StoredPathResolver: func(string) (string, bool) {
					appendLate()
					return "", false
				},
			})
			require.NoError(t, err)
			require.True(t, appended)
			require.Len(t, outcome.Results, 1)
			full := outcome.Results[0].Result
			file := full.Session.File
			assert.Equal(t, fingerprint.MTimeNS, file.Mtime)
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			sum := sha256.Sum256(content[:file.Size])
			assert.Equal(t, hex.EncodeToString(sum[:]), file.Hash, "hash of the bytes the parse reports")

			current, err := provider.Fingerprint(t.Context(), sources[0])
			require.NoError(t, err)
			next, _, err := provider.ParseIncremental(t.Context(), IncrementalRequest{
				Source: sources[0], Fingerprint: current, SessionID: full.Session.ID,
				Offset: file.Size, StartOrdinal: len(full.Messages),
				StoredClaudeLinearParse: full.Session.ClaudeLinearParse,
			})
			require.NoError(t, err)
			count := 0
			for _, m := range append(full.Messages, next.Messages...) {
				if m.Content == "late prompt" {
					count++
				}
			}
			assert.Equal(t, 1, count, "copies of the late prompt")
		})
	}
}

// growingContext calls grow at every cancellation check, so a file grows
// between any two reads that check the context.
type growingContext struct {
	context.Context

	grow func()
}

func (c growingContext) Err() error {
	c.grow()
	return c.Context.Err()
}

// The fingerprint hash covers the size it reports, even when the transcript
// grows while it is hashed.
func TestClaudeFingerprintHashesReportedSize(t *testing.T) {
	t.Parallel()
	const line = `{"type":"user","uuid":"u1","timestamp":"2026-01-01T10:00:00Z","sessionId":"live","message":{"role":"user","content":"first prompt"}}` + "\n"
	root := t.TempDir()
	path := filepath.Join(root, "proj", "live.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(line), 0o600))
	provider, ok := NewProvider(AgentClaude, ProviderConfig{Roots: []string{root}, Machine: "local"})
	require.True(t, ok)
	sources, err := provider.Discover(t.Context())
	require.NoError(t, err)
	require.Len(t, sources, 1)

	fingerprint, err := provider.Fingerprint(growingContext{Context: t.Context(), grow: func() {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		require.NoError(t, err)
		_, err = f.WriteString(line)
		require.NoError(t, err)
		require.NoError(t, f.Close())
	}}, sources[0])
	require.NoError(t, err)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Greater(t, int64(len(content)), fingerprint.Size, "the transcript must grow during the hash")
	sum := sha256.Sum256(content[:fingerprint.Size])
	assert.Equal(t, hex.EncodeToString(sum[:]), fingerprint.Hash)
}
