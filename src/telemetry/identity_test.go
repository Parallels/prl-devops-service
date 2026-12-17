package telemetry

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/data/models"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const installIdA = "3f2b8c1e-5a47-4d9e-8b6a-0c1d2e3f4a5b"
const installIdB = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"

func TestInstallIdentity_ConfiguredIdIsSharedAndHashed(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	t.Setenv(constants.TelemetryInstallIdEnvVar, installIdA)

	first := NewTelemetryItem(ctx, EventCallHome, nil, nil)
	second := NewTelemetryItem(ctx, EventCallHome, nil, nil)

	assert.Equal(t, "configured", first.Properties["install_id_source"])
	assert.Equal(t, first.UserID, second.UserID)
	assert.Equal(t, sha256Hex(installIdA), first.DeviceId)
	assert.NotContains(t, first.UserID, installIdA)
	for _, v := range first.Properties {
		if s, ok := v.(string); ok {
			assert.NotContains(t, s, installIdA)
		}
	}

	t.Setenv(constants.TelemetryInstallIdEnvVar, installIdB)
	other := NewTelemetryItem(ctx, EventCallHome, nil, nil)
	assert.NotEqual(t, first.UserID, other.UserID)
}

func TestInstallIdentity_InvalidConfiguredIdIsIgnored(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	for _, v := range []string{"my-cluster", "alice@example.com", installIdA + "x"} {
		t.Setenv(constants.TelemetryInstallIdEnvVar, v)
		item := NewTelemetryItem(ctx, EventCallHome, nil, nil)
		assert.NotEqual(t, "configured", item.Properties["install_id_source"], v)
		assert.NotContains(t, item.UserID, "cluster")
	}
}

func TestInstanceId_IsStablePerProcessAndNotTheUser(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	t.Setenv(constants.TelemetryInstallIdEnvVar, installIdA)

	first := NewTelemetryItem(ctx, EventCallHome, nil, nil)
	second := NewTelemetryItem(ctx, EventStartApi, nil, nil)

	assert.Len(t, first.Properties["instance_id"], 64)
	assert.Equal(t, first.Properties["instance_id"], second.Properties["instance_id"])
	assert.NotEqual(t, first.UserID, first.Properties["instance_id"])
	assert.Equal(t, InstanceId(), first.Properties["instance_id"])
}

func TestNewRandomUUID_MatchesTheIdPattern(t *testing.T) {
	a, b := newRandomUUID(), newRandomUUID()
	assert.NotEqual(t, a, b)
	assert.Regexp(t, clientIdPattern, a)
}

func openIdentityTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "identity.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&models.TelemetryIdentity{}))
	return db
}

func TestLoadOrCreateInstallId_CreatesOnceAndReadsBack(t *testing.T) {
	db := openIdentityTestDB(t)

	first, err := loadOrCreateInstallId(db)
	require.NoError(t, err)
	assert.Regexp(t, clientIdPattern, first)

	second, err := loadOrCreateInstallId(db)
	require.NoError(t, err)
	assert.Equal(t, first, second)

	var rows int64
	require.NoError(t, db.Model(&models.TelemetryIdentity{}).Count(&rows).Error)
	assert.Equal(t, int64(1), rows)
}

func TestLoadOrCreateInstallId_ReplicasAgree(t *testing.T) {
	db := openIdentityTestDB(t)

	const replicas = 16
	ids := make([]string, replicas)
	var wg sync.WaitGroup
	for i := 0; i < replicas; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, err := loadOrCreateInstallId(db)
			assert.NoError(t, err)
			ids[i] = id
		}(i)
	}
	wg.Wait()

	for _, id := range ids {
		assert.Equal(t, ids[0], id)
	}
}

func TestLoadOrCreateInstallId_RejectsACorruptRow(t *testing.T) {
	db := openIdentityTestDB(t)
	require.NoError(t, db.Exec("INSERT INTO telemetry_identity (id, install_id, created_at) VALUES (1, 'alice@example.com', '')").Error)

	_, err := loadOrCreateInstallId(db)
	assert.Error(t, err)
}

func withIdentityEnvironment(t *testing.T, kubernetes bool, stored func(basecontext.ApiContext) (string, error)) {
	t.Helper()
	t.Setenv(constants.TelemetryInstallIdEnvVar, "")
	previousK8s, previousLoad := inKubernetes, loadStoredInstallId
	inKubernetes = func() bool { return kubernetes }
	loadStoredInstallId = stored
	resetInstallIdentityCache()
	t.Cleanup(func() {
		inKubernetes, loadStoredInstallId = previousK8s, previousLoad
		resetInstallIdentityCache()
	})
}

func TestResolveInstallIdentity_KubernetesUsesTheStoredId(t *testing.T) {
	withIdentityEnvironment(t, true, func(basecontext.ApiContext) (string, error) { return installIdA, nil })

	id, source := resolveInstallIdentity(basecontext.NewRootBaseContext())
	assert.Equal(t, installIdA, id)
	assert.Equal(t, InstallSourceDatabase, source)
}

func TestResolveInstallIdentity_KubernetesIgnoresTheNodeMachineId(t *testing.T) {
	withIdentityEnvironment(t, true, func(basecontext.ApiContext) (string, error) { return "", errors.New("no database") })

	id, source := resolveInstallIdentity(basecontext.NewRootBaseContext())
	assert.Equal(t, InstallSourceEphemeral, source, "a node id must not stand in for the deployment")
	assert.Regexp(t, clientIdPattern, id)
}

func TestResolveInstallIdentity_OutsideKubernetesKeepsTheMachineId(t *testing.T) {
	called := false
	withIdentityEnvironment(t, false, func(basecontext.ApiContext) (string, error) { called = true; return installIdA, nil })

	_, source := resolveInstallIdentity(basecontext.NewRootBaseContext())
	if source == InstallSourceMachine {
		assert.False(t, called, "the database is not consulted when the machine id is usable")
	} else {
		// A machine without a readable id falls back to the stored one.
		assert.Equal(t, InstallSourceDatabase, source)
	}
}

func TestResolveInstallIdentity_ConfiguredWinsInKubernetes(t *testing.T) {
	withIdentityEnvironment(t, true, func(basecontext.ApiContext) (string, error) { return installIdA, nil })
	t.Setenv(constants.TelemetryInstallIdEnvVar, installIdB)

	id, source := resolveInstallIdentity(basecontext.NewRootBaseContext())
	assert.Equal(t, installIdB, id)
	assert.Equal(t, InstallSourceConfigured, source)
}

func TestDatabaseInstallId_FailuresAreNotRemembered(t *testing.T) {
	calls := 0
	withIdentityEnvironment(t, true, func(basecontext.ApiContext) (string, error) {
		calls++
		if calls == 1 {
			return "", errors.New("database is not open yet")
		}
		return installIdA, nil
	})
	ctx := basecontext.NewRootBaseContext()

	_, ok := databaseInstallId(ctx)
	assert.False(t, ok)

	id, ok := databaseInstallId(ctx)
	assert.True(t, ok)
	assert.Equal(t, installIdA, id)

	_, _ = databaseInstallId(ctx)
	assert.Equal(t, 2, calls, "a successful read is cached")
}
