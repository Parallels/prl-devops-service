package database

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// No pool caps for SQLite by decision (D-4): the pure-Go driver serialises
// writes below and WAL + busy_timeout(10s) absorb read concurrency; capping
// database/sql would only add queueing on top of the engine's own lock.

func newSQLiteConnection(ctx basecontext.ApiContext, cfg DatabaseConfig) (*gorm.DB, error) {
	path := cfg.Path

	// #425 task 01: named-memory file:-URIs from testutil pass through untouched
	if path != MemoryPath && !strings.HasPrefix(path, "file:") {
		abs, err := filepath.Abs(path) // documented: relative paths resolve against CWD
		if err != nil {
			return nil, errors.NewWithCode(fmt.Sprintf("failed to resolve sqlite path %s: %v", redactPath(path), err), 500)
		}
		path = abs

		if err := helpers.CreateDirIfNotExist(filepath.Dir(path)); err != nil {
			return nil, errors.NewWithCode(fmt.Sprintf("failed to create sqlite directory %s: %v", redactPath(filepath.Dir(path)), err), 500)
		}
	}

	if path != MemoryPath && !strings.HasPrefix(path, "file:") {
		restrictToOwner(ctx, path) // a new file is born private; an old one is tightened
	}

	db, err := gorm.Open(sqlite.Open(buildSQLiteDSN(path)), gormConfig(ctx))
	if err != nil {
		return nil, errors.NewWithCode(fmt.Sprintf("failed to open sqlite database at %s: %v", redactPath(path), err), 500)
	}

	// D-5 boot verification — uniform with postgres (task 05; sqlite previously
	// had no explicit ping, the pragma pass below is the deeper proof).
	sqlDB, err := db.DB()
	if err != nil {
		Close(ctx, db)
		return nil, errors.NewFromError(err)
	}
	// Single connection, always (task 08 finding): database/sql pooling on a
	// :memory: DSN FORKS THE DATABASE — every pooled connection is its own
	// private DB, silently losing the singleton tables (configurations,
	// schema_metadata) and any in-flight transaction pairing. On file DBs it
	// additionally matches the legacy engine's single-writer posture and
	// removes SQLITE_BUSY contention. This is a hard correctness pin, not a
	// tunable; postgres keeps its real pool.
	sqlDB.SetMaxOpenConns(1)
	if err := PingWithRetry(ctx, sqlDB, DefaultPingAttempts, DefaultPingDelay); err != nil {
		Close(ctx, db)
		return nil, err
	}

	// Private in-memory databases support neither WAL nor meaningful persistence
	// checks; file DBs must boot production-real or not at all.
	// (#425 task 01: named-memory file:-URIs included — same memory engine,
	// unique name + shared cache; journal_mode there is "memory".)
	if path != MemoryPath && !strings.HasPrefix(path, "file:") {
		if err := verifySQLitePragmas(ctx, db); err != nil {
			Close(ctx, db) // no leaked -wal/-shm holders
			return nil, err
		}
		for _, side := range []string{path + "-wal", path + "-shm"} {
			restrictToOwner(ctx, side) // the journal holds the same data as the database
		}
	}

	return db, nil
}

// restrictToOwner makes a database file readable by its owner only. The file holds password hashes, API-key
// hashes and encrypted credentials, and the process that owns it is the only reader it needs. A missing file is
// created empty with mode 0600 first (an empty file is a valid new SQLite database), so it is never briefly
// world-readable; an existing file that is open to group or others is tightened. SQLite gives its -wal and -shm
// files the mode of the database. A failure is logged, never fatal: a database that cannot be chmod-ed (not the
// owner, a mount without permissions) must still start.
func restrictToOwner(ctx basecontext.ApiContext, path string) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		if strings.HasSuffix(path, "-wal") || strings.HasSuffix(path, "-shm") {
			return // only exists while SQLite has the database open
		}
		f, cerr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if cerr != nil {
			if !os.IsExist(cerr) {
				ctx.LogWarnf("[Database] could not pre-create %s with owner-only permissions: %v", redactPath(path), cerr)
			}
			return
		}
		_ = f.Close()
		return
	}
	if err != nil || info.Mode().Perm()&0o077 == 0 {
		return
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ctx.LogWarnf("[Database] %s is readable by other users (mode %o) and could not be restricted: %v", redactPath(path), info.Mode().Perm(), err)
		return
	}
	ctx.LogInfof("[Database] restricted %s to its owner (was mode %o)", redactPath(path), info.Mode().Perm())
}

// buildSQLiteDSN quotes the path via url.URL Opaque so spaces (macOS reality:
// /Users/Carlos Lapao/... class paths happen) survive, then appends pragmas.
func buildSQLiteDSN(path string) string {
	if path == MemoryPath {
		return ":memory:" // glebarez expects exactly this for private memory DBs
	}
	if strings.HasPrefix(path, "file:") {
		// #425 task 01: testutil named-memory URI — join pragmas with & (query
		// already open); WAL meaningless on memory, FK matches production SQL.
		return path + "&_pragma=busy_timeout(10000)&_pragma=foreign_keys(ON)"
	}

	u := url.URL{Scheme: "file", Opaque: path}
	return u.String() + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)"
}

// verifySQLitePragmas fails fast at boot (rather than at first write) when the
// filesystem cannot honour WAL — e.g. some network mounts — naming exactly
// which pragma mismatched.
func verifySQLitePragmas(ctx basecontext.ApiContext, db *gorm.DB) error {
	var journalMode string
	if err := db.Raw("PRAGMA journal_mode").Scan(&journalMode).Error; err != nil {
		return errors.NewWithCode(fmt.Sprintf("failed to read sqlite journal_mode pragma: %v", err), 500)
	}
	if !strings.EqualFold(journalMode, "wal") {
		return errors.NewWithCode(fmt.Sprintf("sqlite journal_mode = %q, expected \"wal\" (filesystem may not support WAL)", journalMode), 500)
	}

	var foreignKeys int64
	if err := db.Raw("PRAGMA foreign_keys").Scan(&foreignKeys).Error; err != nil {
		return errors.NewWithCode(fmt.Sprintf("failed to read sqlite foreign_keys pragma: %v", err), 500)
	}
	if foreignKeys != 1 {
		return errors.NewWithCode(fmt.Sprintf("sqlite foreign_keys = %d, expected 1", foreignKeys), 500)
	}

	return nil
}

// redactPath is a placeholder for D-8 redaction symmetry. SQLite paths are not
// credential-bearing (task 04's redactDSN covers the DSN-bearing postgres
// side), so this is a plain passthrough today — kept so the error-format call
// sites above never need to change when that assumption is revisited.
func redactPath(path string) string {
	return path
}
