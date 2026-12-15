package controllers

import (
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Parallels/prl-devops-service/constants"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	internalPw  = "internal-pw-canary-1f2a"
	internalKey = "internal-key-canary-4b3c"
)

func internalNode(t *testing.T) (pem string, env string) {
	t.Helper()
	t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, t.TempDir())
	t.Setenv(constants.ENCRYPTION_AUTO_KEY_ENV_VAR, "false")
	f := filepath.Join(t.TempDir(), "k.pem")
	require.NoError(t, security.GenPrivateRsaKey(f, 2048))
	b, err := os.ReadFile(f)
	require.NoError(t, err)
	return string(b), base64.StdEncoding.EncodeToString(b)
}

func requestWithHeader(t *testing.T, header string, value string) *http.Request {
	t.Helper()
	r, err := http.NewRequest(http.MethodGet, "/api/v1/catalog-managers/id1", nil)
	require.NoError(t, err)
	if header != "" {
		r.Header.Set(header, value)
	}
	return r
}

func TestIsInternalClient(t *testing.T) {
	assert.False(t, isInternalClient(nil))
	assert.False(t, isInternalClient(requestWithHeader(t, "", "")))
	assert.False(t, isInternalClient(requestWithHeader(t, constants.INTERNAL_API_CLIENT, "false")))
	assert.False(t, isInternalClient(requestWithHeader(t, constants.INTERNAL_API_CLIENT, "1")))
	assert.True(t, isInternalClient(requestWithHeader(t, constants.INTERNAL_API_CLIENT, "true")))
	assert.True(t, isInternalClient(requestWithHeader(t, constants.INTERNAL_API_CLIENT, " TRUE ")))
}

func TestInternalCatalogManagerResponseDecryptsCredentials(t *testing.T) {
	key, env := internalNode(t)
	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, env)

	pw, err := security.EncryptStringToText(key, internalPw)
	require.NoError(t, err)
	ak, err := security.EncryptStringToText(key, internalKey)
	require.NoError(t, err)

	mgr := &data_models.CatalogManager{
		ID: "id1", Name: "cm", URL: "https://cm.example.com",
		Username: "svc-user", Password: pw, ApiKey: ak,
	}

	resp, err := internalCatalogManagerResponse(mgr)
	require.NoError(t, err)
	assert.Equal(t, "svc-user", resp.Username)
	assert.Equal(t, internalPw, resp.Password)
	assert.Equal(t, internalKey, resp.ApiKey)

	// The masked shape is what the internal response must not look like.
	assert.NotEqual(t, "********", resp.Password)
}

func TestInternalCatalogManagerResponsePassesThroughClearTextWhenUnsealed(t *testing.T) {
	// No ENCRYPTION_PRIVATE_KEY at all: a value stored in clear text by an earlier
	// version must come back as the clear value, not as an error and not as a mask.
	t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, t.TempDir())
	t.Setenv(constants.ENCRYPTION_AUTO_KEY_ENV_VAR, "false")
	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, "")

	mgr := &data_models.CatalogManager{
		ID: "id1", Name: "cm", URL: "https://cm.example.com",
		Username: "svc-user", Password: "legacy-clear-pw", ApiKey: "legacy-clear-key",
	}

	resp, err := internalCatalogManagerResponse(mgr)
	require.NoError(t, err)
	assert.Equal(t, "legacy-clear-pw", resp.Password)
	assert.Equal(t, "legacy-clear-key", resp.ApiKey)
}

func TestInternalCatalogManagerResponseRefusesCiphertextOpenedByAnotherKey(t *testing.T) {
	keyA, _ := internalNode(t)
	t.Setenv(constants.ENCRYPTION_AUTO_KEY_ENV_VAR, "false")
	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, "")
	_, envB := internalNode(t)
	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, envB)

	sealed, err := security.EncryptStringToText(keyA, "pw-for-a-different-node")
	require.NoError(t, err)

	mgr := &data_models.CatalogManager{
		ID: "id1", Name: "cm", URL: "https://cm.example.com",
		Username: "svc-user", Password: sealed, ApiKey: "",
	}

	resp, err := internalCatalogManagerResponse(mgr)
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "ENCRYPTION_PRIVATE_KEY")
}

func TestInternalCatalogManagerResponseDoesNotLeakCiphertext(t *testing.T) {
	key, env := internalNode(t)
	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, env)

	sealed, err := security.EncryptStringToText(key, internalPw)
	require.NoError(t, err)

	mgr := &data_models.CatalogManager{
		ID: "id1", Name: "cm", URL: "https://cm.example.com",
		Username: "svc-user", Password: sealed, ApiKey: "",
	}
	resp, err := internalCatalogManagerResponse(mgr)
	require.NoError(t, err)
	assert.NotContains(t, resp.Password, sealed)
	assert.NotContains(t, resp.Password, "********")
}
