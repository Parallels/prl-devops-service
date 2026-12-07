package database

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/data/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openNodeDB builds the database the way a real node of the given shape does: through FromApplicationConfig,
// so the credential key comes from the same resolver production uses.
func openNodeDB(t *testing.T, modules string) (*GormDatabase, DatabaseConfig) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(constants.ENABLED_MODULES_ENV_VAR, modules)
	t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, dir)
	t.Setenv(constants.DB_TYPE_ENV_VAR, "sqlite")
	t.Setenv(constants.DB_PATH_ENV_VAR, filepath.Join(dir, "node.db"))
	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, "")
	t.Setenv(constants.ENCRYPTION_AUTO_KEY_ENV_VAR, "")
	resetCfg(t)

	cfg, err := FromApplicationConfig()
	require.NoError(t, err)
	conn, err := NewDatabaseConnection(basecontext.NewBaseContext(), cfg)
	require.NoError(t, err)
	require.NoError(t, conn.AutoMigrate(allGormModels()...))
	t.Cleanup(func() {
		models.SetSecretKey("")
		if sqlDB, e := conn.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})
	return NewGormDatabase(basecontext.NewBaseContext(), conn), cfg
}

func TestHostOnlyNodeWithoutAKeyStillEncryptsWhatItStores(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the host module, and so a host-only node, exists only on macOS")
	}
	g, cfg := openNodeDB(t, "api,cors,host,cache")
	require.NotEmpty(t, cfg.SecretKey, "a host-only node gets a local key")
	ctx := basecontext.NewBaseContext()

	rp, err := g.CreateReverseProxyHost(ctx, models.ReverseProxyHost{
		Name: "rp", Host: "rp.example.com", Port: "443",
		Tls: &models.ReverseProxyHostTls{Enabled: true, Cert: "PUBLIC-CERT", Key: canaryTls},
	})
	require.NoError(t, err, "storing a TLS key must keep working on a host with no ENCRYPTION_PRIVATE_KEY")
	assert.NotContains(t, rawCol(t, g, "reverse_proxy_hosts", "tls", rp.ID), "tls-canary-51de")
	got, err := g.GetReverseProxyHost(ctx, rp.ID)
	require.NoError(t, err)
	assert.Equal(t, canaryTls, got.Tls.Key)
}

func TestOrchestratorWithoutAKeyStoresCredentialsAsBefore(t *testing.T) {
	g, cfg := openNodeDB(t, "api,cors,orchestrator,catalog_manager")
	assert.Empty(t, cfg.SecretKey, "an orchestrator never invents a key: replicas and ephemeral pods would lose it")

	_, err := g.CreateOrchestratorHost(tplRootCtx(), hostWithAuth("o1.example.com"))
	require.NoError(t, err, "upgrading without ENCRYPTION_PRIVATE_KEY must keep working")
}
