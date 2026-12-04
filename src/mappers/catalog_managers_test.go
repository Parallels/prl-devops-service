package mappers

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/Parallels/prl-devops-service/constants"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	cmPw  = "cm-pw-canary-31ab"
	cmKey = "cm-key-canary-90cd"
)

// useEncryptionKey installs a fresh ENCRYPTION_PRIVATE_KEY (base64 of the PEM, as operators set it) and
// returns the decoded key for round-trip checks. Empty disables it.
func useEncryptionKey(t *testing.T, enabled bool) string {
	t.Helper()
	// Tests never touch the real home directory: keep any local key out of reach and in a temp folder.
	t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, t.TempDir())
	if !enabled {
		t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, "")
		t.Setenv(constants.ENCRYPTION_AUTO_KEY_ENV_VAR, "false")
		return ""
	}
	f := filepath.Join(t.TempDir(), "k.pem")
	require.NoError(t, security.GenPrivateRsaKey(f, 2048))
	pem, err := os.ReadFile(f)
	require.NoError(t, err)
	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, base64.StdEncoding.EncodeToString(pem))
	return string(pem)
}

func TestCatalogManagerResponseNeverCarriesCredentials(t *testing.T) {
	for _, withKey := range []bool{true, false} {
		useEncryptionKey(t, withKey)
		stored := &data_models.CatalogManager{
			ID: "id1", Name: "cm", URL: "https://c.example.com", Username: "svc-user",
			Password: "whatever-is-stored", ApiKey: "whatever-key-is-stored",
		}
		res := ToCatalogManagerResponse(stored)
		assert.Equal(t, "********", res.Username)
		assert.Equal(t, "********", res.Password)
		assert.Equal(t, "********", res.ApiKey)

		list := ToCatalogManagerResponseList([]data_models.CatalogManager{*stored})
		require.Len(t, list, 1)
		assert.Equal(t, "********", list[0].Password)
		assert.Equal(t, "********", list[0].ApiKey)
	}

	empty := ToCatalogManagerResponse(&data_models.CatalogManager{ID: "id2", Name: "no-creds"})
	assert.Empty(t, empty.Username)
	assert.Empty(t, empty.Password, "nothing is shown when nothing is set")
	assert.Empty(t, empty.ApiKey)
	assert.Nil(t, ToCatalogManagerResponse(nil))
}

func TestCreateEncryptsCredentials(t *testing.T) {
	key := useEncryptionKey(t, true)
	mgr, err := FromCatalogManagerRequest(&models.CatalogManagerRequest{Name: "cm", URL: "https://c", Username: "svc", Password: cmPw, ApiKey: cmKey})
	require.NoError(t, err)

	assert.NotEqual(t, cmPw, mgr.Password)
	assert.NotEqual(t, cmKey, mgr.ApiKey)
	assert.Equal(t, "svc", mgr.Username)
	pw, err := security.DecryptStringFromText(key, mgr.Password)
	require.NoError(t, err)
	assert.Equal(t, cmPw, pw)
	k, err := security.DecryptStringFromText(key, mgr.ApiKey)
	require.NoError(t, err)
	assert.Equal(t, cmKey, k)
}

func TestCreateWithCredentialsWithoutKeyStoresAsBefore(t *testing.T) {
	useEncryptionKey(t, false)
	mgr, err := FromCatalogManagerRequest(&models.CatalogManagerRequest{Name: "cm", URL: "https://c", Password: cmPw, ApiKey: cmKey})
	require.NoError(t, err, "no key must not block storing a manager")
	assert.Equal(t, cmPw, mgr.Password)
	assert.Equal(t, cmKey, mgr.ApiKey)
}

func TestUpdateKeepsCredentialsUnlessReplaced(t *testing.T) {
	key := useEncryptionKey(t, true)
	mgr, err := FromCatalogManagerRequest(&models.CatalogManagerRequest{Name: "cm", URL: "https://c", Password: cmPw, ApiKey: cmKey})
	require.NoError(t, err)
	origPw, origKey := mgr.Password, mgr.ApiKey

	require.NoError(t, UpdateCatalogManagerFromRequest(mgr, &models.CatalogManagerRequest{Name: "renamed", URL: "https://c2"}))
	assert.Equal(t, "renamed", mgr.Name)
	assert.Equal(t, origPw, mgr.Password, "a normal update must not wipe credentials")
	assert.Equal(t, origKey, mgr.ApiKey)

	require.NoError(t, UpdateCatalogManagerFromRequest(mgr, &models.CatalogManagerRequest{Name: "renamed", URL: "https://c2", Password: "new-pw-canary"}))
	assert.NotEqual(t, origPw, mgr.Password)
	assert.NotContains(t, mgr.Password, "new-pw-canary")
	pw, err := security.DecryptStringFromText(key, mgr.Password)
	require.NoError(t, err)
	assert.Equal(t, "new-pw-canary", pw)
	assert.Equal(t, origKey, mgr.ApiKey)
}

func TestUpdateWithoutKeyStoresAsBefore(t *testing.T) {
	useEncryptionKey(t, false)
	mgr, err := FromCatalogManagerRequest(&models.CatalogManagerRequest{Name: "cm", URL: "https://c", Password: cmPw})
	require.NoError(t, err)
	require.NoError(t, UpdateCatalogManagerFromRequest(mgr, &models.CatalogManagerRequest{Name: "changed", URL: "https://other", Password: "new"}))
	assert.Equal(t, "changed", mgr.Name)
	assert.Equal(t, "new", mgr.Password)
}
