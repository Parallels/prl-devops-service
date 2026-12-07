package startup

// Boot-hook units (task 06): seams stubbed so no ServiceProvider is built,
// no os.Exit path exists (running command is never api here), and no real
// filesystem conventions are needed — just the policy the hook encodes:
// migrate-once, dry-run-writes-nothing, failure-propagates-unexited.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/database"
	"github.com/Parallels/prl-devops-service/database/legacy_migrator"
	"github.com/Parallels/prl-devops-service/security"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// stubHook points all three seams at a fresh :memory: handle + a temp copy
// of the golden fixture; wrap (optional) decorates RunMigration for failure
// injection. Returns the handle for assertions.
func stubHook(t *testing.T, wrap func(orig migratorFn) migratorFn) *gorm.DB {
	t.Helper()
	gdb, err := database.NewDatabaseConnection(basecontext.NewRootBaseContext(), database.DatabaseConfig{
		Type: database.DBTypeSQLite, Path: database.MemoryPath,
	})
	require.NoError(t, err)
	require.NoError(t, database.RunAutoMigrate(basecontext.NewRootBaseContext(), gdb))
	src := goldenCopy(t)

	oldGet, oldSrc, oldRun := getSQLDatabase, legacyStoreSource, runMigration
	t.Cleanup(func() { getSQLDatabase, legacyStoreSource, runMigration = oldGet, oldSrc, oldRun })
	getSQLDatabase = func(ctx basecontext.ApiContext) (*gorm.DB, error) { return gdb, nil }
	legacyStoreSource = func() (string, error) { return src, nil }
	if wrap != nil {
		runMigration = wrap(oldRun)
	}
	return gdb
}

func goldenCopy(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "database", "legacy_migrator", "testdata", "golden.json"))
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "data.json")
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	return path
}

func counts(t *testing.T, db *gorm.DB) (users, marker int64) {
	t.Helper()
	require.NoError(t, db.Model(&models.User{}).Count(&users).Error)
	require.NoError(t, db.Table("legacy_migration_marker").Count(&marker).Error)
	return
}

func TestRunLegacyDataMigrationFreshStore(t *testing.T) {
	db := stubHook(t, nil)

	require.NoError(t, runLegacyDataMigration(basecontext.NewRootBaseContext()))

	users, marker := counts(t, db)
	assert.Equal(t, int64(3), users)
	assert.Equal(t, int64(1), marker)

	// second boot = idempotent skip (marker gate inside the migrator)
	require.NoError(t, runLegacyDataMigration(basecontext.NewRootBaseContext()))
	users2, marker2 := counts(t, db)
	assert.Equal(t, []int64{users, marker}, []int64{users2, marker2})
}

func TestRunLegacyDataMigrationDryRun(t *testing.T) {
	db := stubHook(t, nil)
	t.Setenv(constants.MIGRATE_DRY_RUN_ENV_VAR, "true")

	require.NoError(t, runLegacyDataMigration(basecontext.NewRootBaseContext()))

	users, marker := counts(t, db)
	assert.Zero(t, users, "dry-run wrote nothing")
	assert.Zero(t, marker, "dry-run left no marker")
}

func TestRunLegacyDataMigrationFailurePropagates(t *testing.T) {
	db := stubHook(t, func(orig migratorFn) migratorFn {
		return func(ctx basecontext.ApiContext, gdb *gorm.DB, opts legacy_migrator.Options) (legacy_migrator.Report, error) {
			opts.FailAfter = func(name string, done int) error {
				if name == "Roles" {
					return fmt.Errorf("synthetic boot-time crash")
				}
				return nil
			}
			return orig(ctx, gdb, opts)
		}
	})

	err := runLegacyDataMigration(basecontext.NewRootBaseContext())
	require.Error(t, err) // non-API posture: error returned, NOT os.Exit (call-site gate is review-verified)
	assert.Contains(t, err.Error(), "synthetic boot-time crash")

	users, marker := counts(t, db)
	assert.Zero(t, users, "hook propagated the rolled-back failure")
	assert.Zero(t, marker)
}

func TestDefaultLegacyStoreSourceHonoursDatabaseFolder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, dir)
	// provider.JsonDatabase is nil in this process (no provider init ran) ⇒
	// the convention branch resolves under DATABASE_FOLDER.
	path, err := defaultLegacyStoreSource()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "data.json"), path)
}

// The macOS boot matrix (run b) proved the real SQL-mode shape: provider
// LIVE with JsonDatabase = the *GormDatabase engine (Filename() = the SQL
// datasource!). defaultLegacyStoreSource must ignore that slot — Legacy()
// is nil there — and resolve the convention path instead. Regression pin
// for the wrong-slot silent-skip bug fixed before human gate.
func TestDefaultLegacyStoreSourceIgnoresSQLModeSlot(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, dir)

	old := serviceprovider.NewMockProvider()
	t.Cleanup(func() { serviceprovider.NewMockProvider() })
	conn, err := database.NewDatabaseConnection(basecontext.NewRootBaseContext(), database.DatabaseConfig{
		Type: database.DBTypeSQLite, Path: database.MemoryPath,
	})
	require.NoError(t, err)
	old.JsonDatabase = database.NewGormDatabase(basecontext.NewRootBaseContext(), conn)
	require.Equal(t, database.MemoryPath, old.JsonDatabase.Filename()) // the trap: slot IS filled

	path, err := defaultLegacyStoreSource()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "data.json"), path)
}

// Unification discovery: with no explicit pin, an existing data.json under a
// non-unified (legacy) candidate is FOUND anyway — the import happens
// wherever a pre-unification install left the file, while the SQL
// destination stays the unified folder.
func TestDefaultLegacyStoreSourceDiscoversLegacyStore(t *testing.T) {
	t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, "")
	tmp := t.TempDir()
	unified := filepath.Join(tmp, "unified", "data.json")
	legacy := filepath.Join(tmp, "legacy", "data.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(unified), 0o755))
	require.NoError(t, os.WriteFile(legacy, []byte("{}"), 0o600))

	oldCands := legacyStoreCandidates
	t.Cleanup(func() { legacyStoreCandidates = oldCands })
	legacyStoreCandidates = func() []string { return []string{unified, legacy} }

	path, err := defaultLegacyStoreSource()
	require.NoError(t, err)
	assert.Equal(t, legacy, path, "legacy folder found when the unified one holds no store")

	require.NoError(t, os.WriteFile(unified, []byte("{}"), 0o600))
	path, err = defaultLegacyStoreSource()
	require.NoError(t, err)
	assert.Equal(t, unified, path, "unified wins once the import landed there (reboot stability)")

	require.NoError(t, os.Remove(legacy))
	require.NoError(t, os.Remove(unified))
	path, err = defaultLegacyStoreSource()
	require.NoError(t, err)
	assert.Equal(t, unified, path, "nothing on disk: first candidate reported (absent-skip posture)")
}

// The clear-text sweep runs when the database connects, before this import, so the hook must encrypt what it
// has just imported itself. Catalog manager passwords are plain columns the import copies as they were.
func TestRunLegacyDataMigrationEncryptsImportedCredentials(t *testing.T) {
	db := stubHook(t, nil)
	key, err := security.GenPrivateRsaKeyPEM(2048)
	require.NoError(t, err)
	oldKey := legacySecretKey
	legacySecretKey = func() string { return key }
	t.Cleanup(func() { legacySecretKey = oldKey })
	models.SetSecretKey(key) // what the connection setup does, so the model codec seals host credentials
	t.Cleanup(func() { models.SetSecretKey("") })

	raw, err := os.ReadFile(filepath.Join("..", "database", "legacy_migrator", "testdata", "golden.json"))
	require.NoError(t, err)
	var doc map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &doc))
	doc["catalog_managers"] = []map[string]interface{}{{"id": "cm1", "name": "cm", "url": "https://c", "username": "u", "password": "legacy-pw-canary", "active": true}}
	out, err := json.Marshal(doc)
	require.NoError(t, err)
	src := filepath.Join(t.TempDir(), "data.json")
	require.NoError(t, os.WriteFile(src, out, 0o600))
	legacyStoreSource = func() (string, error) { return src, nil }

	require.NoError(t, runLegacyDataMigration(basecontext.NewRootBaseContext()))

	var stored string
	require.NoError(t, db.Table("catalog_managers").Where("id = ?", "cm1").Select("password").Scan(&stored).Error)
	assert.NotEmpty(t, stored)
	assert.NotContains(t, stored, "legacy-pw-canary", "imported clear-text credential must not stay in clear")
}
