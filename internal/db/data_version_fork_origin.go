package db

import (
	"context"
	"fmt"
)

// Builds of this fork before the first 2026-12 upstream merge numbered their
// own parser bumps 127-136 on top of upstream data version 126, the last
// version both lines shared. Upstream later used those numbers for unrelated
// changes, and some of its rebuild steps run only when the previous archive is
// older than one of them: the Codex page and thread ID mappings, whole-thread
// exclusions, and thread trash scope below 131, 134, and 137 (see orphaned.go).
// A fork archive at 134 would look as if it had passed those steps. Its rows
// are in fact shaped like upstream 126 rows, so rebuild steps read its version
// as forkBaseDataVersion instead. Nothing rewrites the stored user_version.
//
// Builds between that merge and the next one stamped 198-205 on top of
// upstream 197, and upstream reused those numbers too. Their archives passed
// every step above, and upstream's later steps start above 205: the session
// push guard at 208, the Pi message IDs at 238, and the Aider pins at 246. The
// one check inside the range, codexUsageClassificationDataVersion (204), reads
// only sessions already at the current version. So these archives keep reading
// as stored. A new step gated at 198-205 must translate them as well.
const forkBaseDataVersion = 126

// forkOriginStatsKey marks an archive found to be written by such a fork
// build. It records the stored version at detection. The rebuild copies no
// stats rows, so the replacement archive does not inherit it.
const forkOriginStatsKey = "fork_origin_data_version"

// isForkNumberedDataVersion reports whether a stored version may carry the
// fork's numbering from before the first merge. Those builds stamped 127-136
// only; the range ends below the latest merged version so an archive written
// by an upstream build at any version upstream reused is checked too. The
// schema check below decides: an archive a merged build wrote, at 198-205 or
// lowered by agentsview switch, holds upstream's tables and does not match.
func isForkNumberedDataVersion(version int) bool {
	return version > forkBaseDataVersion && version < ForkRebuildDataVersion
}

// pristineForkSchemaSQL reports whether a schema holds the fork's sidebar
// tables, which every fork build from data version 126 created and upstream
// never has, and none of the tables upstream added after version 126, which
// no fork build created and every merged build creates on its first writable
// open. Once a merged build has opened an archive, both sets exist, so this
// check alone cannot tell the lineage; forkOriginStatsKey keeps the answer
// from that first open.
const pristineForkSchemaSQL = `SELECT
	EXISTS (SELECT 1 FROM %[1]s.sqlite_master WHERE type = 'table'
		AND name IN ('session_folders', 'session_end_marks'))
	AND NOT EXISTS (SELECT 1 FROM %[1]s.sqlite_master WHERE type = 'table'
		AND name IN ('session_labels', 'codex_fork_state', 'commit_trailers'))`

// forkOriginArchive reports whether the archive in schema ("main" or an
// attached name) was written by a pre-merge fork build at a fork-numbered
// version. Callers check the version range first.
func forkOriginArchive(ctx context.Context, q recallQueryRower, schema string) (bool, error) {
	var hasStats bool
	if err := q.QueryRowContext(ctx, fmt.Sprintf(
		`SELECT EXISTS (SELECT 1 FROM %s.sqlite_master WHERE type = 'table' AND name = 'stats')`,
		schema,
	)).Scan(&hasStats); err != nil {
		return false, fmt.Errorf("probing archive stats: %w", err)
	}
	if hasStats {
		var marked bool
		if err := q.QueryRowContext(ctx, fmt.Sprintf(
			`SELECT EXISTS (SELECT 1 FROM %s.stats WHERE key = ? AND value > 0)`, schema,
		), forkOriginStatsKey).Scan(&marked); err != nil {
			return false, fmt.Errorf("reading fork origin marker: %w", err)
		}
		if marked {
			return true, nil
		}
	}
	var pristine bool
	if err := q.QueryRowContext(ctx, fmt.Sprintf(pristineForkSchemaSQL, schema)).Scan(&pristine); err != nil {
		return false, fmt.Errorf("probing fork archive schema: %w", err)
	}
	return pristine, nil
}

// recordForkOriginLocked marks a fork-origin archive before schema
// initialization adds upstream's tables to it. It runs on every writable open
// and writes only when the archive is at a fork-numbered version, still has
// the pristine fork schema, and carries no marker yet.
func recordForkOriginLocked(ctx context.Context, w *writerHandle) error {
	var stored int
	if err := w.QueryRowContext(ctx, "PRAGMA user_version").Scan(&stored); err != nil {
		return fmt.Errorf("probing data version: %w", err)
	}
	version, archiveOnly := DecodeUserVersion(stored)
	if archiveOnly || !isForkNumberedDataVersion(version) {
		return nil
	}
	tx, err := w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting fork origin check: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var hasStats, marked, pristine bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'stats')`,
	).Scan(&hasStats); err != nil {
		return fmt.Errorf("probing archive stats: %w", err)
	}
	if !hasStats {
		return nil
	}
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM stats WHERE key = ?)`, forkOriginStatsKey,
	).Scan(&marked); err != nil {
		return fmt.Errorf("reading fork origin marker: %w", err)
	}
	if marked {
		return nil
	}
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(pristineForkSchemaSQL, "main")).Scan(&pristine); err != nil {
		return fmt.Errorf("probing fork archive schema: %w", err)
	}
	if !pristine {
		return nil
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO stats (key, value) VALUES (?, ?)`, forkOriginStatsKey, version,
	); err != nil {
		return fmt.Errorf("recording fork origin: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("recording fork origin: %w", err)
	}
	return nil
}

// oldDBDataVersion returns the parser data version of the archive attached as
// old_db in upstream's numbering: a fork-origin archive reads as
// forkBaseDataVersion, so every upstream rebuild step gated above it runs.
func oldDBDataVersion(ctx context.Context, q recallQueryRower) (int, error) {
	var stored int
	if err := q.QueryRowContext(ctx, "PRAGMA old_db.user_version").Scan(&stored); err != nil {
		return 0, fmt.Errorf("reading source data version: %w", err)
	}
	version, archiveOnly := DecodeUserVersion(stored)
	if archiveOnly || !isForkNumberedDataVersion(version) {
		return version, nil
	}
	fork, err := forkOriginArchive(ctx, q, "old_db")
	if err != nil {
		return 0, err
	}
	if fork {
		return forkBaseDataVersion, nil
	}
	return version, nil
}
