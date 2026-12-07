package config

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	str "github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// generateTlsPEM returns a throwaway self-signed certificate/key pair as
// PEM strings (never a committed fixture), reusing the package helper.
func generateTlsPEM(t *testing.T) (string, string) {
	t.Helper()

	certPEM, keyPEM, err := generateTestCertificate(time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
	require.NoError(t, err)
	return certPEM, keyPEM
}

func TestTlsCertificateSourceDefaultsToEnv(t *testing.T) {
	cfg := New(basecontext.NewBaseContext())
	str.Equal(t, "env", cfg.TlsCertificateSource())

	t.Setenv(constants.TLS_CERTIFICATE_SOURCE_ENV_VAR, " File ")
	str.Equal(t, "file", cfg.TlsCertificateSource())
}

func TestTlsEnabledPerSource(t *testing.T) {
	certPEM, keyPEM := generateTlsPEM(t)

	t.Run("env source unchanged behaviour", func(t *testing.T) {
		cfg := New(basecontext.NewBaseContext())
		str.False(t, cfg.TlsEnabled(), "TLS_ENABLED unset keeps TLS off")

		t.Setenv(constants.TLS_ENABLED_ENV_VAR, "true")
		str.False(t, cfg.TlsEnabled(), "TLS_ENABLED true without cert/key keeps TLS off")

		t.Setenv(constants.TLS_CERTIFICATE_ENV_VAR, base64.StdEncoding.EncodeToString([]byte(certPEM)))
		t.Setenv(constants.TLS_PRIVATE_KEY_ENV_VAR, base64.StdEncoding.EncodeToString([]byte(keyPEM)))
		str.True(t, cfg.TlsEnabled())
	})

	t.Run("file source needs both paths", func(t *testing.T) {
		t.Setenv(constants.TLS_ENABLED_ENV_VAR, "true")
		t.Setenv(constants.TLS_CERTIFICATE_SOURCE_ENV_VAR, "file")
		cfg := New(basecontext.NewBaseContext())
		str.False(t, cfg.TlsEnabled())

		cfg.SetKey(constants.TLS_CERTIFICATE_FILE_ENV_VAR, "/tmp/fullchain.pem")
		str.False(t, cfg.TlsEnabled(), "cert alone is not enough")

		cfg.SetKey(constants.TLS_PRIVATE_KEY_FILE_ENV_VAR, "/tmp/privkey.pem")
		str.True(t, cfg.TlsEnabled(), "both paths enable TLS")
	})

	t.Run("keychain source needs only TLS_ENABLED", func(t *testing.T) {
		t.Setenv(constants.TLS_ENABLED_ENV_VAR, "true")
		t.Setenv(constants.TLS_CERTIFICATE_SOURCE_ENV_VAR, "keychain")
		cfg := New(basecontext.NewBaseContext())
		str.True(t, cfg.TlsEnabled())
	})

	t.Run("TLS_ENABLED false disables every source", func(t *testing.T) {
		t.Setenv(constants.TLS_ENABLED_ENV_VAR, "false")
		t.Setenv(constants.TLS_CERTIFICATE_SOURCE_ENV_VAR, "keychain")
		cfg := New(basecontext.NewBaseContext())
		str.False(t, cfg.TlsEnabled())
	})
}

func TestValidateTlsConfigurationUnknownSource(t *testing.T) {
	t.Setenv(constants.TLS_ENABLED_ENV_VAR, "true")
	t.Setenv(constants.TLS_CERTIFICATE_SOURCE_ENV_VAR, "vault")
	cfg := New(basecontext.NewBaseContext())

	valid, msg := cfg.ValidateTlsConfiguration()
	str.False(t, valid)
	str.Contains(t, msg, "unknown TLS_CERTIFICATE_SOURCE")
}

func TestValidateTlsConfigurationKeychainPlatformGate(t *testing.T) {
	t.Setenv(constants.TLS_ENABLED_ENV_VAR, "true")
	t.Setenv(constants.TLS_CERTIFICATE_SOURCE_ENV_VAR, "keychain")
	t.Setenv(constants.TLS_KEYCHAIN_IDENTITY_LABEL_ENV_VAR, "host.example.com")
	cfg := New(basecontext.NewBaseContext())

	valid, msg := cfg.ValidateTlsConfiguration()
	if runtime.GOOS == "darwin" {
		str.True(t, valid, msg)
		return
	}
	str.False(t, valid)
	str.Contains(t, msg, "only supported on macOS")
}

func TestValidateTlsConfigurationKeychainRequiresFilter(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Setenv(constants.TLS_ENABLED_ENV_VAR, "true")
		t.Setenv(constants.TLS_CERTIFICATE_SOURCE_ENV_VAR, "keychain")
		cfg := New(basecontext.NewBaseContext())

		valid, msg := cfg.ValidateTlsConfiguration()
		str.False(t, valid)
		str.Contains(t, msg, "requires at least one identity filter")

		t.Setenv(constants.TLS_KEYCHAIN_ISSUER_CN_ENV_VAR, "Internal CA")
		cfg = New(basecontext.NewBaseContext())
		valid, msg = cfg.ValidateTlsConfiguration()
		str.True(t, valid, msg)
	}
}

func TestTlsKeychainGetters(t *testing.T) {
	t.Setenv(constants.TLS_ENABLED_ENV_VAR, "true")
	t.Setenv(constants.TLS_CERTIFICATE_SOURCE_ENV_VAR, "keychain")

	cfg := New(basecontext.NewBaseContext())
	str.Equal(t, DefaultKeychainSystemPath, cfg.TlsKeychain(), "unset resolves to the System keychain")

	t.Setenv(constants.TLS_KEYCHAIN_ENV_VAR, "SYSTEM")
	str.Equal(t, DefaultKeychainSystemPath, cfg.TlsKeychain(), "'system' is case-insensitive")

	t.Setenv(constants.TLS_KEYCHAIN_ENV_VAR, "/var/db/pki/server.keychain")
	str.Equal(t, "/var/db/pki/server.keychain", cfg.TlsKeychain())

	t.Setenv(constants.TLS_KEYCHAIN_IDENTITY_SHA1_ENV_VAR, "  AB12CD ")
	str.Equal(t, "ab12cd", cfg.TlsKeychainIdentitySHA1(), "fingerprint is trimmed and lower-cased")

	t.Setenv(constants.TLS_KEYCHAIN_IDENTITY_LABEL_ENV_VAR, " host.example.com ")
	str.Equal(t, "host.example.com", cfg.TlsKeychainIdentityLabel())

	t.Setenv(constants.TLS_KEYCHAIN_ISSUER_CN_ENV_VAR, "Internal CA")
	str.Equal(t, "Internal CA", cfg.TlsKeychainIssuerCN())
}

func TestValidateTlsConfigurationFileSource(t *testing.T) {
	t.Setenv(constants.TLS_ENABLED_ENV_VAR, "true")
	t.Setenv(constants.TLS_CERTIFICATE_SOURCE_ENV_VAR, "file")

	certPEM, keyPEM := generateTlsPEM(t)
	dir := t.TempDir()
	certPath := filepath.Join(dir, "fullchain.pem")
	keyPath := filepath.Join(dir, "privkey.pem")
	require.NoError(t, os.WriteFile(certPath, []byte(certPEM), 0o600))
	require.NoError(t, os.WriteFile(keyPath, []byte(keyPEM), 0o600))

	cfg := New(basecontext.NewBaseContext())
	cfg.SetKey(constants.TLS_CERTIFICATE_FILE_ENV_VAR, certPath)
	cfg.SetKey(constants.TLS_PRIVATE_KEY_FILE_ENV_VAR, keyPath)

	valid, msg := cfg.ValidateTlsConfiguration()
	str.True(t, valid, msg)

	// Missing key file names the setting and the file.
	cfg.SetKey(constants.TLS_PRIVATE_KEY_FILE_ENV_VAR, filepath.Join(dir, "gone.pem"))
	valid, msg = cfg.ValidateTlsConfiguration()
	str.False(t, valid)
	str.Contains(t, msg, "TLS_PRIVATE_KEY_FILE")

	// Mismatched pair.
	_, otherKey := generateTlsPEM(t)
	otherKeyPath := filepath.Join(dir, "other-key.pem")
	require.NoError(t, os.WriteFile(otherKeyPath, []byte(otherKey), 0o600))
	cfg.SetKey(constants.TLS_PRIVATE_KEY_FILE_ENV_VAR, otherKeyPath)
	valid, msg = cfg.ValidateTlsConfiguration()
	str.False(t, valid)
	str.Contains(t, msg, "Invalid TLS certificate/key pair")
}

func TestTlsCertReloadInterval(t *testing.T) {
	cfg := New(basecontext.NewBaseContext())
	str.Equal(t, time.Duration(constants.DEFAULT_TLS_CERT_RELOAD_INTERVAL_SECONDS)*time.Second,
		cfg.TlsCertReloadInterval(), "default 60s")

	t.Setenv(constants.TLS_CERT_RELOAD_INTERVAL_ENV_VAR, "5")
	str.Equal(t, 5*time.Second, cfg.TlsCertReloadInterval())

	t.Setenv(constants.TLS_CERT_RELOAD_INTERVAL_ENV_VAR, "0")
	str.Equal(t, time.Duration(constants.DEFAULT_TLS_CERT_RELOAD_INTERVAL_SECONDS)*time.Second,
		cfg.TlsCertReloadInterval(), "zero falls back to the default")

	t.Setenv(constants.TLS_CERT_RELOAD_INTERVAL_ENV_VAR, "not-a-number")
	str.Equal(t, time.Duration(constants.DEFAULT_TLS_CERT_RELOAD_INTERVAL_SECONDS)*time.Second,
		cfg.TlsCertReloadInterval(), "garbage falls back to the default")
}
