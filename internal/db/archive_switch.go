package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// archiveCompanionSuffixes name the files SQLite keeps beside an archive in
// WAL mode. A copy of the archive needs them to include committed pages
// that have not been checkpointed into the main file yet.
var archiveCompanionSuffixes = []string{"-wal", "-shm"}

// ArchiveDataVersion reads the parser data version recorded in the archive
// at path without changing it. exists is false when there is no archive.
// The version comes without the markers user_version can carry beside it,
// even when a build newer than this one wrote them.
func ArchiveDataVersion(ctx context.Context, path string) (version int, exists bool, err error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("checking archive: %w", err)
	}
	conn, err := sql.Open(sqliteArchiveDriverName, makeDSN(path, true))
	if err != nil {
		return 0, true, fmt.Errorf("opening archive: %w", err)
	}
	defer conn.Close()
	var stored int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&stored); err != nil {
		return 0, true, fmt.Errorf("probing data version: %w", err)
	}
	return parserDataVersion(stored), true, nil
}

// parserDataVersion strips the usage counter fill and archive-only markers
// from a stored user_version. DecodeUserVersion accepts the fill marker only
// on top of a parser version this build knows, so it misreads the marker a
// newer build keeps on its own version; switch reads such archives while it
// waits for a newer build's re-parse.
func parserDataVersion(stored int) int {
	if stored >= usageCounterFillVersionBase {
		stored -= usageCounterFillVersionBase
	}
	if stored >= archiveOnlyVersionBase {
		stored -= archiveOnlyVersionBase
	}
	return stored
}

// PrepareArchiveForDataVersion lets a build whose parser data version is
// target open the archive at path. Such a build refuses an archive written
// at a newer data version, so that archive is marked one version below
// target: the build then treats it as stale and runs its non-destructive
// full resync on its next start, which re-parses every session with its
// own parser and keeps sessions whose source files are gone. An archive at
// or below target is left alone; a build already re-parses older archives
// by itself. It returns the version the archive had and whether it changed.
//
// The caller must hold the archive's write lock with no daemon running, so
// no writer can stamp a version in between.
func PrepareArchiveForDataVersion(ctx context.Context,
	path string, target int,
) (previous int, changed bool, err error) {
	if target < 1 {
		return 0, false, fmt.Errorf("invalid target data version %d", target)
	}
	conn, err := sql.Open(sqliteArchiveDriverName, makeDSN(path, false))
	if err != nil {
		return 0, false, fmt.Errorf("opening archive: %w", err)
	}
	defer conn.Close()
	c, err := conn.Conn(ctx)
	if err != nil {
		return 0, false, fmt.Errorf("opening archive: %w", err)
	}
	defer c.Close()

	if _, err := c.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return 0, false, fmt.Errorf("locking archive: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = c.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	var stored int
	if err := c.QueryRowContext(ctx, "PRAGMA user_version").Scan(&stored); err != nil {
		return 0, false, fmt.Errorf("reading archive data version: %w", err)
	}
	// The stored value may carry the archive-only and pending usage-counter
	// fill markers on top of the parser version. Compare parser versions and
	// keep the markers, which guard state an unaware build must not touch.
	previous, archiveOnly := DecodeUserVersion(stored)
	if previous <= target {
		return previous, false, nil
	}
	next := target - 1
	if archiveOnly {
		next += archiveOnlyVersionBase
	}
	if isUsageCounterFillVersion(stored) {
		next += usageCounterFillVersionBase
	}
	if _, err := c.ExecContext(ctx,
		fmt.Sprintf("PRAGMA user_version = %d", next),
	); err != nil {
		return previous, false, fmt.Errorf("marking archive for re-parse: %w", err)
	}
	if _, err := c.ExecContext(ctx, "COMMIT"); err != nil {
		return previous, false, fmt.Errorf("marking archive for re-parse: %w", err)
	}
	committed = true
	return previous, true, nil
}

// archiveCopyChunk is how much of an archive a backup copies between
// checks for cancellation.
const archiveCopyChunk = 64 << 20

// BackupArchive copies the archive at path, with its WAL companion files,
// into dir, which must not exist yet. It returns the files it wrote. When it
// fails or ctx is canceled, it removes dir and the files it created there,
// so a partial copy does not stay behind and fill the disk. The caller must
// hold the archive's write lock with no daemon running, so the copied files
// are consistent with each other.
func BackupArchive(ctx context.Context, path, dir string) (written []string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("backing up %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, fmt.Errorf("creating backup parent: %w", err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating backup directory: %w", err)
	}
	defer func() {
		if err == nil {
			return
		}
		// Remove only what this call created; os.Remove keeps a directory
		// that holds anything else.
		for _, file := range written {
			_ = os.Remove(file)
		}
		_ = os.Remove(dir)
		written = nil
	}()
	sources := []string{path}
	for _, suffix := range archiveCompanionSuffixes {
		if _, err := os.Stat(path + suffix); err == nil {
			sources = append(sources, path+suffix)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("checking %s: %w", path+suffix, err)
		}
	}
	for _, src := range sources {
		dst := filepath.Join(dir, filepath.Base(src))
		if err := copyArchiveFile(ctx, src, dst); err != nil {
			return written, err
		}
		written = append(written, dst)
	}
	return written, nil
}

// copyArchiveFile copies src to dst, which must not exist yet. It removes
// dst when the copy fails.
func copyArchiveFile(ctx context.Context, src, dst string) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("backing up %s: %w", src, err)
		}
	}()
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, copyErr := io.CopyN(out, in, archiveCopyChunk)
		if copyErr != nil && !errors.Is(copyErr, io.EOF) {
			return copyErr
		}
		// Sync each chunk: one sync at the end would make a canceled copy
		// wait until a slow disk has taken the whole file.
		if err := out.Sync(); err != nil {
			return err
		}
		if copyErr != nil {
			return nil
		}
	}
}
