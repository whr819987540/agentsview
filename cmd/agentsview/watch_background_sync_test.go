package main

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/config"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/server"
	agentsync "go.kenn.io/agentsview/internal/sync"
)

// These tests drive the daemon's collection with real file events, so they
// run in the macOS watcher job as well as on Linux and Windows.

func TestBackgroundIntervalHoldsChangesUntilNeeded(t *testing.T) {
	for _, tt := range []struct {
		name string
		need func(t *testing.T, ingestion *daemonIngestion)
	}{
		{
			name: "an archive read syncs them",
			need: func(t *testing.T, ingestion *daemonIngestion) {
				t.Helper()
				ingestion.EnsureFresh(t.Context())
			},
		},
		{
			name: "a live hold syncs them without a read",
			need: func(t *testing.T, ingestion *daemonIngestion) {
				t.Helper()
				t.Cleanup(ingestion.SyncIntervalOverride().Hold(10 * time.Millisecond))
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			database := dbtest.OpenTestDB(t)
			root := t.TempDir()
			writeReloadGeminiSession(t, root, "before")
			cfg := config.Config{
				Host:                   "127.0.0.1",
				AgentDirs:              map[parser.AgentType][]string{parser.AgentGemini: {root}},
				SyncInterval:           time.Second,
				BackgroundSyncInterval: time.Hour,
			}
			engine := agentsync.NewEngine(t.Context(), database, agentsync.EngineConfig{AgentDirs: cfg.AgentDirs, Machine: "test-machine"})
			t.Cleanup(engine.Close)
			engine.SyncAll(t.Context(), nil)
			ingestion := newDaemonIngestion(t.Context(), cfg, engine, database, server.NewIdleTracker(0, func() {}), nil)
			t.Cleanup(ingestion.Stop)
			ingestion.mu.Lock()
			ingestion.readHold = time.Second
			ingestion.mu.Unlock()
			ingestion.OpenWatcherDispatch()

			// The first event after a quiet period syncs right away and later
			// ones wait for the background interval. Which event comes first
			// differs by platform: it can be the new session's directory, which
			// leaves the session file itself waiting. A read brings it in
			// either way, and once the live interval it holds lapses the
			// background interval is in force.
			writeReloadGeminiSession(t, root, "first")
			require.Eventually(t, func() bool {
				ingestion.EnsureFresh(t.Context())
				return sessionImported(t, database, "gemini:first")
			}, 20*time.Second, 100*time.Millisecond)
			require.Eventually(t, func() bool { return ingestion.SyncIntervalOverride().Value() == 0 },
				20*time.Second, 50*time.Millisecond, "the read's live hold lapses")
			writeReloadGeminiSession(t, root, "held")
			require.Never(t, func() bool { return sessionImported(t, database, "gemini:held") },
				2*time.Second, 50*time.Millisecond, "nobody needs the change yet")

			require.Eventually(t, func() bool {
				tt.need(t, ingestion)
				return sessionImported(t, database, "gemini:held")
			}, 20*time.Second, 100*time.Millisecond)
		})
	}
}

func TestIdleWakeSyncsCollectedChangesWithoutDiscovery(t *testing.T) {
	var lists atomic.Int64
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lists.Add(1)
		_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>")
	}))
	defer remote.Close()
	t.Setenv("AWS_S3_ENDPOINT", remote.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "test-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test-secret")
	t.Setenv("AWS_REGION", "us-east-1")
	database := dbtest.OpenTestDB(t)
	root := t.TempDir()
	writeReloadGeminiSession(t, root, "before")
	cfg := config.Config{Host: "127.0.0.1", AgentDirs: map[parser.AgentType][]string{
		parser.AgentGemini: {root},
		// Listing this root is how the test sees a discovery pass.
		parser.AgentClaude: {"s3://bucket/sessions"},
	}}
	engine := agentsync.NewEngine(t.Context(), database, agentsync.EngineConfig{AgentDirs: cfg.AgentDirs, Machine: "test-machine"})
	t.Cleanup(engine.Close)
	engine.SyncAll(t.Context(), nil)
	require.Positive(t, lists.Load(), "a full pass lists the remote root")
	ingestion := newDaemonIngestion(t.Context(), cfg, engine, database, server.NewIdleTracker(0, func() {}), nil)
	t.Cleanup(ingestion.Stop)
	pauseAfterStartup(t, ingestion)
	lists.Store(0)

	writeReloadGeminiSession(t, root, "overnight")
	require.Never(t, func() bool { return sessionImported(t, database, "gemini:overnight") },
		2*time.Second, 50*time.Millisecond, "a paused daemon syncs nothing")

	require.Eventually(t, func() bool {
		ingestion.EnsureFresh(t.Context())
		return sessionImported(t, database, "gemini:overnight")
	}, 20*time.Second, 100*time.Millisecond, "the wake syncs the change collected during the pause")
	ingestion.applying.Wait()
	assert.Zero(t, lists.Load(), "the wake reads the changed file and does not rediscover every source")
}

func writeWatchAntigravityCLISessionDB(t *testing.T, root, id, prompt, reply string) string {
	t.Helper()
	dbPath := filepath.Join(root, "conversations", id+".db")
	require.NoError(t, os.MkdirAll(filepath.Dir(dbPath), 0o755))
	conn, err := sql.Open("sqlite3", dbPath)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(t.Context(), `
		CREATE TABLE IF NOT EXISTS steps (
			idx INTEGER PRIMARY KEY,
			step_type INTEGER NOT NULL DEFAULT 0,
			status INTEGER NOT NULL DEFAULT 0,
			step_payload BLOB
		)`)
	require.NoError(t, err)
	encodeBytesField := func(fieldNum byte, s string) []byte {
		out := []byte{(fieldNum << 3) | 2, byte(len(s))}
		return append(out, s...)
	}
	userPayload := append([]byte{0x08, 14, 0x20, 3, 0x9a, 0x01, byte(len(prompt) + 2)}, encodeBytesField(2, prompt)...)
	plannerInner := encodeBytesField(1, reply)
	plannerPayload := append([]byte{0x08, 15, 0x20, 3, 0xa2, 0x01, byte(len(plannerInner))}, plannerInner...)
	_, err = conn.ExecContext(t.Context(),
		`INSERT OR REPLACE INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?), (1, 15, 3, ?)`,
		userPayload, plannerPayload,
	)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	return dbPath
}

func TestAntigravityCLIEphemeralChangesBypassBackgroundInterval(t *testing.T) {
	const btwID = "b7b7b7b7-0000-4000-8000-000000000007"
	const sessionID = "antigravity-cli:" + btwID

	database := dbtest.OpenTestDB(t)
	geminiRoot := t.TempDir()
	agyRoot := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(agyRoot, "conversations"), 0o755))
	writeReloadGeminiSession(t, geminiRoot, "before")

	cfg := config.Config{
		Host: "127.0.0.1",
		AgentDirs: map[parser.AgentType][]string{
			parser.AgentGemini:         {geminiRoot},
			parser.AgentAntigravityCLI: {agyRoot},
		},
		SyncInterval:           time.Second,
		BackgroundSyncInterval: time.Hour,
	}
	engine := agentsync.NewEngine(t.Context(), database, agentsync.EngineConfig{
		AgentDirs: cfg.AgentDirs,
		Machine:   "test-machine",
	})
	t.Cleanup(engine.Close)
	engine.SyncAll(t.Context(), nil)

	ingestion := newDaemonIngestion(
		t.Context(), cfg, engine, database, server.NewIdleTracker(0, func() {}), nil,
	)
	t.Cleanup(ingestion.Stop)
	ingestion.mu.Lock()
	ingestion.readHold = time.Second
	ingestion.mu.Unlock()
	ingestion.OpenWatcherDispatch()

	// Prime one archive read and let its live hold expire so the 1-hour
	// background sync floor is active.
	writeReloadGeminiSession(t, geminiRoot, "first")
	require.Eventually(t, func() bool {
		ingestion.EnsureFresh(t.Context())
		return sessionImported(t, database, "gemini:first")
	}, 20*time.Second, 100*time.Millisecond)
	require.Eventually(t, func() bool {
		return ingestion.SyncIntervalOverride().Value() == 0
	}, 20*time.Second, 50*time.Millisecond, "the read's live hold lapses")

	// Persistent providers remain held by BackgroundSyncInterval.
	writeReloadGeminiSession(t, geminiRoot, "held")
	require.Never(t, func() bool {
		return sessionImported(t, database, "gemini:held")
	}, 2*time.Second, 50*time.Millisecond, "persistent session waits for a reader")

	// Antigravity CLI ephemeral /btw conversations must still sync at LiveInterval
	// while nobody is reading the UI, so the final answer is archived before agy
	// unlinks the .db on /btw dismiss.
	dbPath := writeWatchAntigravityCLISessionDB(
		t, agyRoot, btwID, "side question", "streaming half reply",
	)
	require.Eventually(t, func() bool {
		return sessionImported(t, database, sessionID)
	}, 10*time.Second, 100*time.Millisecond, "initial /btw write syncs without reader")

	writeWatchAntigravityCLISessionDB(
		t, agyRoot, btwID, "side question", "completed side question answer",
	)
	require.Eventually(t, func() bool {
		msgs, err := database.GetMessages(t.Context(), sessionID, 0, 10, true)
		if err != nil || len(msgs) < 2 {
			return false
		}
		return msgs[1].Content == "completed side question answer"
	}, 10*time.Second, 100*time.Millisecond, "final /btw answer syncs before dismiss")
	assert.False(t, sessionImported(t, database, "gemini:held"),
		"the live pace syncs only Antigravity CLI changes; the rest waits for its interval")

	// Dismissing /btw in agy removes the .db before the user opens AgentsView.
	require.NoError(t, os.Remove(dbPath))
	ingestion.EnsureFresh(t.Context())

	msgs, err := database.GetMessages(t.Context(), sessionID, 0, 10, true)
	require.NoError(t, err)
	require.Len(t, msgs, 2)
	assert.Equal(t, "completed side question answer", msgs[1].Content)
}
