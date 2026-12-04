package models

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestKey returns a fresh decoded RSA private key, the same form config.EncryptionPrivateKey() yields.
func newTestKey(t *testing.T) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "k.pem")
	require.NoError(t, security.GenPrivateRsaKey(f, 2048))
	b, err := os.ReadFile(f)
	require.NoError(t, err)
	return string(b)
}

func withKey(t *testing.T, key string) {
	t.Helper()
	prev := currentSecretKey()
	SetSecretKey(key)
	t.Cleanup(func() { SetSecretKey(prev) })
}

func TestAuthenticationSealsSecretsAndKeepsRestReadable(t *testing.T) {
	withKey(t, newTestKey(t))
	in := OrchestratorHostAuthentication{Username: "svc-user", Password: "pw-canary-123", ApiKey: "key-canary-456"}

	v, err := in.Value()
	require.NoError(t, err)
	stored := v.(string)

	assert.NotContains(t, stored, "pw-canary-123")
	assert.NotContains(t, stored, "key-canary-456")
	assert.Contains(t, stored, `"username":"svc-user"`, "non-secret members stay readable")
	assert.Equal(t, 2, strings.Count(stored, sealedSecretPrefix), "password and api_key both sealed")

	var out OrchestratorHostAuthentication
	require.NoError(t, out.Scan(stored))
	assert.Equal(t, in, out)
}

func TestAuthenticationSealsWithFreshCiphertextEachTime(t *testing.T) {
	withKey(t, newTestKey(t))
	in := OrchestratorHostAuthentication{Password: "same"}
	a, _ := in.Value()
	b, _ := in.Value()
	assert.NotEqual(t, a, b, "ciphertext must not be deterministic")
}

func TestSecretsStoredAsBeforeWithoutKey(t *testing.T) {
	withKey(t, "")
	v, err := OrchestratorHostAuthentication{Username: "u", Password: "pw-canary", ApiKey: "k-canary"}.Value()
	require.NoError(t, err)
	assert.NotContains(t, v.(string), sealedSecretPrefix)
	assert.Contains(t, v.(string), "pw-canary")

	var back OrchestratorHostAuthentication
	require.NoError(t, back.Scan(v))
	assert.Equal(t, "pw-canary", back.Password)
	assert.Equal(t, "k-canary", back.ApiKey)

	tv, err := ReverseProxyHostTls{Key: "tls-canary"}.Value()
	require.NoError(t, err)
	assert.Contains(t, tv.(string), "tls-canary")
}

func TestSealedValueUnreadableWithWrongOrMissingKey(t *testing.T) {
	withKey(t, newTestKey(t))
	v, err := OrchestratorHostAuthentication{Password: "pw-canary"}.Value()
	require.NoError(t, err)

	SetSecretKey(newTestKey(t))
	var out OrchestratorHostAuthentication
	err = out.Scan(v)
	assert.ErrorIs(t, err, ErrSecretUnreadable)
	assert.Empty(t, out.Password, "a failed open must not hand back anything usable")
	assert.NotContains(t, err.Error(), "pw-canary")

	SetSecretKey("")
	assert.ErrorIs(t, (&OrchestratorHostAuthentication{}).Scan(v), ErrSecretUnreadable)
}

func TestLegacyPlaintextStillReadable(t *testing.T) {
	withKey(t, "")
	var out OrchestratorHostAuthentication
	require.NoError(t, out.Scan(`{"username":"u","password":"legacy-pw","api_key":"legacy-key"}`))
	assert.Equal(t, OrchestratorHostAuthentication{Username: "u", Password: "legacy-pw", ApiKey: "legacy-key"}, out)

	var tls ReverseProxyHostTls
	require.NoError(t, tls.Scan([]byte(`{"enabled":true,"cert":"c","key":"legacy-tls-key"}`)))
	assert.Equal(t, "legacy-tls-key", tls.Key)
}

func TestNullColumnLeavesZeroValue(t *testing.T) {
	var a OrchestratorHostAuthentication
	require.NoError(t, a.Scan(nil))
	require.NoError(t, a.Scan("null"))
	require.NoError(t, a.Scan([]byte("")))
	assert.Equal(t, OrchestratorHostAuthentication{}, a)
}

func TestTlsSealsOnlyThePrivateKey(t *testing.T) {
	withKey(t, newTestKey(t))
	in := ReverseProxyHostTls{Enabled: true, Cert: "-----BEGIN CERTIFICATE-----abc", Key: "-----BEGIN PRIVATE KEY-----canary"}
	v, err := in.Value()
	require.NoError(t, err)
	stored := v.(string)
	assert.NotContains(t, stored, "PRIVATE KEY")
	assert.Contains(t, stored, "BEGIN CERTIFICATE", "the certificate is public and stays readable")

	var out ReverseProxyHostTls
	require.NoError(t, out.Scan(stored))
	assert.Equal(t, in, out)
}

func TestColumnValueOnlyHandlesSealedTypes(t *testing.T) {
	withKey(t, newTestKey(t))
	_, ok, err := ColumnValue([]string{"a"})
	assert.False(t, ok)
	assert.NoError(t, err)

	var nilAuth *OrchestratorHostAuthentication
	_, ok, _ = ColumnValue(nilAuth)
	assert.False(t, ok, "a nil pointer falls through to the caller's own null handling")

	stored, ok, err := ColumnValue(&OrchestratorHostAuthentication{Password: "p"})
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Contains(t, stored.(string), sealedSecretPrefix)

	withKey(t, "")
	_, ok, err = ColumnValue(&OrchestratorHostAuthentication{Password: "p"})
	assert.True(t, ok)
	assert.NoError(t, err, "no key: stored as before")
}
