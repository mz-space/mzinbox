package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Path returns the filesystem path of the SQLite database file.
func (s *Store) Path() string { return s.path }

// Snapshot writes a consistent, self-contained SQLite snapshot of the live
// database to dstPath using VACUUM INTO. dstPath must not already exist.
func (s *Store) Snapshot(ctx context.Context, dstPath string) error {
	s.swapMu.RLock()
	defer s.swapMu.RUnlock()
	if dstPath == "" {
		return errors.New("empty snapshot path")
	}
	db := s.conn()
	if db == nil {
		return errors.New("database is closed")
	}
	_, err := db.ExecContext(ctx, `VACUUM INTO ?`, dstPath)
	return err
}

// ValidateFile opens dbPath read-only and verifies SQLite integrity and the
// presence of core MZInbox tables.
func ValidateFile(ctx context.Context, dbPath string) error {
	info, err := os.Stat(dbPath)
	if err != nil {
		return fmt.Errorf("missing database file: %w", err)
	}
	if info.Size() == 0 {
		return errors.New("database file is empty")
	}
	db, err := sql.Open("sqlite", dbPath+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return fmt.Errorf("open candidate db: %w", err)
	}
	defer db.Close()

	rows, err := db.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return fmt.Errorf("integrity_check failed: %w", err)
	}
	defer rows.Close()
	var results []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return fmt.Errorf("read integrity_check: %w", err)
		}
		results = append(results, r)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("integrity_check error: %w", err)
	}
	if len(results) != 1 || strings.ToLower(strings.TrimSpace(results[0])) != "ok" {
		return fmt.Errorf("SQLite integrity check failed: %s", strings.Join(results, "; "))
	}

	// Ensure core MZInbox tables are present so a random SQLite DB is rejected.
	var found int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('settings', 'messages', 'domains')`).Scan(&found); err != nil {
		return fmt.Errorf("schema check failed: %w", err)
	}
	if found < 3 {
		return errors.New("not a valid MZInbox database (missing core tables)")
	}
	return nil
}

// SwapDatabase closes the live database, atomically replaces the file on disk
// with newDBPath (plus optional extra file swap hook), reopens and migrates it,
// and rolls back to safetyDBPath on any error.
func (s *Store) SwapDatabase(ctx context.Context, newDBPath, safetyDBPath string, onFilesSwap func() error, onFilesRollback func()) error {
	s.swapMu.Lock()
	defer s.swapMu.Unlock()

	if s.path == "" || s.path == ":memory:" {
		return errors.New("cannot swap an in-memory database")
	}

	// Close the live connection pool so WAL/SHM locks are released cleanly.
	if old := s.conn(); old != nil {
		_ = old.Close()
	}

	rollback := func(origErr error) error {
		removeWALFiles(s.path)
		if rerr := atomicCopyFile(safetyDBPath, s.path); rerr != nil {
			return fmt.Errorf("%w (rollback file copy failed: %v)", origErr, rerr)
		}
		if onFilesRollback != nil {
			onFilesRollback()
		}
		reopened, rerr := openAndMigrate(s.path)
		if rerr != nil {
			return fmt.Errorf("%w (rollback reopen failed: %v)", origErr, rerr)
		}
		s.db.Store(reopened)
		return origErr
	}

	removeWALFiles(s.path)
	if err := atomicCopyFile(newDBPath, s.path); err != nil {
		return rollback(fmt.Errorf("install restored database: %w", err))
	}
	if onFilesSwap != nil {
		if err := onFilesSwap(); err != nil {
			return rollback(fmt.Errorf("install restored data files: %w", err))
		}
	}

	newDB, err := openAndMigrate(s.path)
	if err != nil {
		return rollback(fmt.Errorf("open restored database: %w", err))
	}
	var chk string
	if err := newDB.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&chk); err != nil || strings.ToLower(strings.TrimSpace(chk)) != "ok" {
		_ = newDB.Close()
		if err == nil {
			err = fmt.Errorf("post-swap integrity_check: %s", chk)
		}
		return rollback(err)
	}

	s.db.Store(newDB)
	return nil
}

func removeWALFiles(dbPath string) {
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
}

// atomicCopyFile copies src into a temporary file inside filepath.Dir(dst),
// fsyncs it, and renames it onto dst so the replacement is atomic on the same
// filesystem (even across tmpfs / Docker volume mounts).
func atomicCopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".mzinbox-swap-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}
