//go:build pgtest

package postgres

import (
	"testing"

	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/storage"
)

func TestSourceRootsParity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const schema = usageTestSchema
	pgURL := testPGSchemaURL(t, schema)

	local := testDB(t)
	dbtest.SeedUsageSourceRoots(t, local)
	syncer, err := New(
		ctx, pgURL, schema, local, "source-roots-machine", true, storage.PusherOptions{},
	)
	require.NoError(t, err, "create PostgreSQL sync")
	t.Cleanup(func() { require.NoError(t, syncer.Close()) })
	_, err = syncer.Push(ctx, false, nil)
	require.NoError(t, err, "push source roots fixture")

	remote, err := NewStore(ctx, pgURL, schema, true)
	require.NoError(t, err, "open PostgreSQL store")
	t.Cleanup(func() { require.NoError(t, remote.Close()) })
	dbtest.AssertUsageSourceRoots(t, remote)
}

func TestHostedSourceRootsParity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newHostedFixture(t, "tenant-source-roots")

	for _, price := range dbtest.UsageSourceRootsPricing() {
		_, err := f.runtime.ExecContext(ctx, `
			INSERT INTO model_pricing (
				model_pattern, input_microdollars_per_mtok, output_microdollars_per_mtok,
				cache_creation_microdollars_per_mtok, cache_read_microdollars_per_mtok, updated_at
			) VALUES ($1, $2, $3, 0, 0, '2026-01-01T00:00:00Z')`,
			price.ModelPattern, price.InputPerMTok.Microdollars, price.OutputPerMTok.Microdollars)
		require.NoError(t, err)
	}
	for _, row := range dbtest.UsageSourceRootsFixtures() {
		func() {
			tx, err := f.runtime.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			require.NoError(t, writePGSession(ctx, tx, row.Session, "", nil, pgSessionWriteOptions{
				Machine:     row.Session.Machine,
				SkipAliases: true,
			}))
			for _, m := range row.Messages {
				var tokenUsage any
				if len(m.TokenUsage) > 0 {
					tokenUsage = string(m.TokenUsage)
				}
				_, err = tx.ExecContext(ctx, `
					INSERT INTO messages (
						session_id, ordinal, role, content, timestamp,
						content_length, model, token_usage
					) VALUES ($1, $2, $3, $4, $5::timestamptz, $6, $7, $8)`,
					m.SessionID, m.Ordinal, m.Role, m.Content, m.Timestamp,
					m.ContentLength, m.Model, tokenUsage)
				require.NoError(t, err)
			}
			require.NoError(t, tx.Commit())
		}()
	}

	store, err := NewHostedStore(ctx, f.dsn, f.schema, f.tenant, false)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	dbtest.AssertUsageSourceRoots(t, store)
}
