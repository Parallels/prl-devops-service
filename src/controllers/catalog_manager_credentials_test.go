package controllers

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/constants"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nodeKey returns a fresh decoded RSA key and the form an operator sets in ENCRYPTION_PRIVATE_KEY.
func nodeKey(t *testing.T) (pem string, env string) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "k.pem")
	require.NoError(t, security.GenPrivateRsaKey(f, 2048))
	b, err := os.ReadFile(f)
	require.NoError(t, err)
	return string(b), base64.StdEncoding.EncodeToString(b)
}

func TestDecryptCatalogManagerSecret(t *testing.T) {
	t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, t.TempDir())
	t.Setenv(constants.ENCRYPTION_AUTO_KEY_ENV_VAR, "false")
	keyA, envA := nodeKey(t)
	_, envB := nodeKey(t)
	sealed, err := security.EncryptStringToText(keyA, "the-password")
	require.NoError(t, err)

	t.Run("the node that sealed it opens it", func(t *testing.T) {
		t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, envA)
		got, err := decryptCatalogManagerSecret(sealed)
		require.NoError(t, err)
		assert.Equal(t, "the-password", got)
	})

	t.Run("a node with a different key refuses, it never passes the ciphertext on", func(t *testing.T) {
		t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, envB)
		got, err := decryptCatalogManagerSecret(sealed)
		require.Error(t, err)
		assert.Empty(t, got)
		assert.Contains(t, err.Error(), "ENCRYPTION_PRIVATE_KEY")
		assert.NotContains(t, err.Error(), sealed)
	})

	t.Run("no key at all refuses a ciphertext", func(t *testing.T) {
		t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, "")
		_, err := decryptCatalogManagerSecret(sealed)
		require.Error(t, err)
	})

	t.Run("a clear-text value from an older version is used as is", func(t *testing.T) {
		for _, env := range []string{"", envA} {
			t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, env)
			got, err := decryptCatalogManagerSecret("legacy-clear-password")
			require.NoError(t, err)
			assert.Equal(t, "legacy-clear-password", got)
		}
	})

	t.Run("empty stays empty", func(t *testing.T) {
		t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, envA)
		got, err := decryptCatalogManagerSecret("")
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

// The connection string is what the orchestrator hands to a host. It must carry the CLEAR credential
// (decrypted with the orchestrator's own key, which the host does not have), and must never carry ciphertext.
func TestBuildCatalogManagerConnectionHandsOverClearCredentials(t *testing.T) {
	t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, t.TempDir())
	t.Setenv(constants.ENCRYPTION_AUTO_KEY_ENV_VAR, "false")
	orchKey, orchEnv := nodeKey(t)
	pw, err := security.EncryptStringToText(orchKey, "pw-for-host")
	require.NoError(t, err)
	ak, err := security.EncryptStringToText(orchKey, "apikey-for-host")
	require.NoError(t, err)

	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, orchEnv)
	conn, err := buildCatalogManagerConnection(data_models.CatalogManager{URL: "https://cm.example.com", Username: "svc", Password: pw})
	require.NoError(t, err)
	assert.Equal(t, "host=svc:pw-for-host@https://cm.example.com", conn)

	conn, err = buildCatalogManagerConnection(data_models.CatalogManager{URL: "https://cm.example.com", ApiKey: ak})
	require.NoError(t, err)
	assert.Equal(t, "host=apikey-for-host@https://cm.example.com", conn)

	// Same record read by a node with the wrong key: refuse, do not build a connection around ciphertext.
	_, otherEnv := nodeKey(t)
	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, otherEnv)
	conn, err = buildCatalogManagerConnection(data_models.CatalogManager{URL: "https://cm.example.com", Username: "svc", Password: pw})
	require.Error(t, err)
	assert.Empty(t, conn)
	assert.False(t, strings.Contains(conn, pw))
}
