package database

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSQLiteFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	path := filepath.Join(t.TempDir(), "sub", "prl-devops.db")

	cfg := DefaultDatabaseConfig()
	cfg.Path = path
	db, err := NewDatabaseConnection(basecontext.NewBaseContext(), cfg)
	require.NoError(t, err)
	require.NoError(t, db.Exec("CREATE TABLE t (x int)").Error)
	require.NoError(t, db.Exec("INSERT INTO t VALUES (1)").Error)
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		if info, err := os.Stat(f); err == nil {
			assert.Zero(t, info.Mode().Perm()&0o077, "%s must not be open to group/others (mode %o)", filepath.Base(f), info.Mode().Perm())
		}
	}
	Close(basecontext.NewBaseContext(), db)
}

func TestSQLiteExistingWorldReadableFileIsTightened(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	path := filepath.Join(t.TempDir(), "prl-devops.db")
	cfg := DefaultDatabaseConfig()
	cfg.Path = path
	db, err := NewDatabaseConnection(basecontext.NewBaseContext(), cfg)
	require.NoError(t, err)
	Close(basecontext.NewBaseContext(), db)

	require.NoError(t, os.Chmod(path, 0o644)) // what earlier versions left behind

	db, err = NewDatabaseConnection(basecontext.NewBaseContext(), cfg)
	require.NoError(t, err)
	defer Close(basecontext.NewBaseContext(), db)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
