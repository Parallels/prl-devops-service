package tlsprovider

import (
	"crypto/tls"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/stretchr/testify/require"
)

func TestNewSourceSelection(t *testing.T) {
	tests := []struct {
		name        string
		source      string
		expected    string
		expectedErr string
	}{
		{name: "default is env", source: "", expected: SourceEnv},
		{name: "env", source: "env", expected: SourceEnv},
		{name: "file", source: "file", expected: SourceFile},
		{name: "unknown source rejected", source: "vault", expectedErr: "unknown TLS_CERTIFICATE_SOURCE"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			provider, err := New(ProviderConfig{Source: test.source})
			if test.expectedErr != "" {
				require.Nil(t, provider)
				require.Error(t, err)
				require.Contains(t, err.Error(), test.expectedErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.expected, provider.Name())
		})
	}
}

// Keychain must fail loudly, never silently fall back (plan §2.1/D6).
func TestNewKeychainUnsupported(t *testing.T) {
	provider, err := New(ProviderConfig{Source: SourceKeychain})
	require.Nil(t, provider)
	require.ErrorIs(t, err, ErrUnsupportedPlatform)
}

func TestEnvProvider(t *testing.T) {
	cert := generateTestCertificate(t, testCertOptions{CommonName: "env-cn", Serial: 11})
	certPEM, keyPEM := certificateToPEM(t, cert)
	ctx := basecontext.NewBaseContext()

	tests := []struct {
		name        string
		certPEM     ConfigValueFunc
		keyPEM      ConfigValueFunc
		expectedErr string
	}{
		{
			name:    "valid pair",
			certPEM: func() string { return certPEM },
			keyPEM:  func() string { return keyPEM },
		},
		{
			name:        "missing certificate",
			certPEM:     func() string { return "" },
			keyPEM:      func() string { return keyPEM },
			expectedErr: "TLS_CERTIFICATE and TLS_PRIVATE_KEY",
		},
		{
			name:        "missing key",
			certPEM:     func() string { return certPEM },
			keyPEM:      func() string { return "" },
			expectedErr: "TLS_CERTIFICATE and TLS_PRIVATE_KEY",
		},
		{
			name:        "garbage certificate",
			certPEM:     func() string { return "not-a-pem" },
			keyPEM:      func() string { return keyPEM },
			expectedErr: "invalid TLS_CERTIFICATE/TLS_PRIVATE_KEY pair",
		},
		{
			name:        "nil accessors",
			certPEM:     nil,
			keyPEM:      nil,
			expectedErr: "TLS_CERTIFICATE and TLS_PRIVATE_KEY",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			provider := NewEnvProvider(test.certPEM, test.keyPEM)
			require.Equal(t, SourceEnv, provider.Name())

			loaded, info, err := provider.Load(ctx)
			if test.expectedErr != "" {
				require.Nil(t, loaded)
				require.Error(t, err)
				require.Contains(t, err.Error(), test.expectedErr)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, loaded)
			require.Equal(t, "env-cn", info.Subject)
			require.Equal(t, SourceEnv, info.Source)
			require.Equal(t, "11", info.Serial)
		})
	}
}

// base64 decoding is config's job (TlsCertificate decodes before handing
// the PEM to the provider) — this pins the composition end to end.
func TestEnvProviderAcceptsBase64RoundTrip(t *testing.T) {
	cert := generateTestCertificate(t, testCertOptions{CommonName: "b64", Serial: 12})
	certPEM, keyPEM := certificateToPEM(t, cert)
	encodedCert := base64.StdEncoding.EncodeToString([]byte(certPEM))
	encodedKey := base64.StdEncoding.EncodeToString([]byte(keyPEM))

	// Simulate the config accessor contract: decodes base64 into PEM.
	provider := NewEnvProvider(
		func() string { decoded, _ := base64.StdEncoding.DecodeString(encodedCert); return string(decoded) },
		func() string { decoded, _ := base64.StdEncoding.DecodeString(encodedKey); return string(decoded) },
	)

	loaded, _, err := provider.Load(basecontext.NewBaseContext())
	require.NoError(t, err)
	require.NotNil(t, loaded)
}

func writePairNamed(t *testing.T, dir string, prefix string, cert tls.Certificate) (string, string) {
	t.Helper()

	certPEM, keyPEM := certificateToPEM(t, cert)
	certPath := filepath.Join(dir, prefix+"-fullchain.pem")
	keyPath := filepath.Join(dir, prefix+"-privkey.pem")
	require.NoError(t, os.WriteFile(certPath, []byte(certPEM), 0o600))
	require.NoError(t, os.WriteFile(keyPath, []byte(keyPEM), 0o600))

	return certPath, keyPath
}

func writePair(t *testing.T, dir string, cert tls.Certificate) (string, string) {
	t.Helper()

	return writePairNamed(t, dir, "leaf", cert)
}

func TestFileProvider(t *testing.T) {
	cert := generateTestCertificate(t, testCertOptions{CommonName: "file-cn", Serial: 21})
	ctx := basecontext.NewBaseContext()

	t.Run("valid pair", func(t *testing.T) {
		dir := t.TempDir()
		certPath, keyPath := writePair(t, dir, cert)
		provider := NewFileProvider(func() string { return certPath }, func() string { return keyPath })
		require.Equal(t, SourceFile, provider.Name())

		loaded, info, err := provider.Load(ctx)
		require.NoError(t, err)
		require.NotNil(t, loaded)
		require.Equal(t, "file-cn", info.Subject)
		require.Equal(t, SourceFile, info.Source)
	})

	t.Run("paths required together", func(t *testing.T) {
		dir := t.TempDir()
		certPath, _ := writePair(t, dir, cert)
		provider := NewFileProvider(func() string { return certPath }, func() string { return "" })
		_, _, err := provider.Load(ctx)
		require.Error(t, err)
		require.Contains(t, err.Error(), "requires both TLS_CERTIFICATE_FILE and TLS_PRIVATE_KEY_FILE")
	})

	t.Run("missing file names the setting", func(t *testing.T) {
		dir := t.TempDir()
		certPath, _ := writePair(t, dir, cert)
		missing := filepath.Join(dir, "nope.pem")
		provider := NewFileProvider(func() string { return certPath }, func() string { return missing })
		_, _, err := provider.Load(ctx)
		require.Error(t, err)
		require.Contains(t, err.Error(), "TLS_PRIVATE_KEY_FILE")
	})

	t.Run("empty file rejected", func(t *testing.T) {
		dir := t.TempDir()
		certPath, keyPath := writePair(t, dir, cert)
		require.NoError(t, os.Truncate(keyPath, 0))
		provider := NewFileProvider(func() string { return certPath }, func() string { return keyPath })
		_, _, err := provider.Load(ctx)
		require.Error(t, err)
		require.Contains(t, err.Error(), "is empty")
	})

	t.Run("directory instead of file rejected", func(t *testing.T) {
		dir := t.TempDir()
		certPath, keyPath := writePair(t, dir, cert)
		require.NoError(t, os.Remove(keyPath))
		require.NoError(t, os.Mkdir(keyPath, 0o700))
		provider := NewFileProvider(func() string { return certPath }, func() string { return keyPath })
		_, _, err := provider.Load(ctx)
		require.Error(t, err)
		require.Contains(t, err.Error(), "not a regular file")
	})

	t.Run("encrypted key rejected with clear message", func(t *testing.T) {
		dir := t.TempDir()
		certPath, _ := writePair(t, dir, cert)
		encryptedKey := `-----BEGIN RSA PRIVATE KEY-----
Proc-Type: 4,ENCRYPTED
DEK-Info: AES-256-CBC,00112233445566778899AABBCCDDEEFF

Z0xkTm90LWEtcmVhbC1lbmNyeXB0ZWQta2V5LWJ1dC10aGUtc2VydmljZS1tdXN0LXJlamVjdA==
-----END RSA PRIVATE KEY-----
`
		keyPath := filepath.Join(dir, "enc.pem")
		require.NoError(t, os.WriteFile(keyPath, []byte(encryptedKey), 0o600))
		provider := NewFileProvider(func() string { return certPath }, func() string { return keyPath })
		_, _, err := provider.Load(ctx)
		require.Error(t, err)
		require.Contains(t, err.Error(), "passphrase-protected")
		require.Contains(t, err.Error(), "not supported")
	})

	t.Run("mismatched pair fails", func(t *testing.T) {
		dir := t.TempDir()
		other := generateTestCertificate(t, testCertOptions{CommonName: "other", Serial: 22})
		certPath, _ := writePairNamed(t, dir, "first", cert)
		_, keyPath := writePairNamed(t, dir, "second", other)
		provider := NewFileProvider(func() string { return certPath }, func() string { return keyPath })
		_, _, err := provider.Load(ctx)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid TLS certificate/key pair")
	})

	// certbot's live/<name>/{fullchain,privkey}.pem are symlinks into
	// archive/<serial>/; the provider must follow them and pick up a
	// re-pointed symlink without restarting.
	t.Run("symlink swap like certbot", func(t *testing.T) {
		dir := t.TempDir()
		archiveA := filepath.Join(dir, "archive", "001")
		archiveB := filepath.Join(dir, "archive", "002")
		live := filepath.Join(dir, "live")
		require.NoError(t, os.MkdirAll(archiveA, 0o755))
		require.NoError(t, os.MkdirAll(archiveB, 0o755))
		require.NoError(t, os.MkdirAll(live, 0o755))

		certA := generateTestCertificate(t, testCertOptions{CommonName: "renew-a", Serial: 101})
		certB := generateTestCertificate(t, testCertOptions{CommonName: "renew-b", Serial: 102})
		archiveACert, archiveAKey := writePair(t, archiveA, certA)
		archiveBCert, archiveBKey := writePair(t, archiveB, certB)

		certLink := filepath.Join(live, "fullchain.pem")
		keyLink := filepath.Join(live, "privkey.pem")
		require.NoError(t, os.Symlink(archiveACert, certLink))
		require.NoError(t, os.Symlink(archiveAKey, keyLink))

		provider := NewFileProvider(func() string { return certLink }, func() string { return keyLink })

		_, info, err := provider.Load(ctx)
		require.NoError(t, err)
		require.Equal(t, "renew-a", info.Subject)

		// Renewal: repoint both symlinks atomically (rename over).
		require.NoError(t, os.Remove(certLink))
		require.NoError(t, os.Remove(keyLink))
		require.NoError(t, os.Symlink(archiveBCert, certLink))
		require.NoError(t, os.Symlink(archiveBKey, keyLink))

		_, info, err = provider.Load(ctx)
		require.NoError(t, err)
		require.Equal(t, "renew-b", info.Subject)
	})

	// certbot writes cert and key as two separate writes: mid-window the
	// pair does not match and Load must return an error, keeping the old
	// certificate (validated by the caller, task 03).
	t.Run("mismatch window between cert and key writes", func(t *testing.T) {
		dir := t.TempDir()
		certA := generateTestCertificate(t, testCertOptions{CommonName: "a", Serial: 201})
		certB := generateTestCertificate(t, testCertOptions{CommonName: "b", Serial: 202})

		certPath := filepath.Join(dir, "cert.pem")
		keyPath := filepath.Join(dir, "key.pem")
		aPEM, aKey := certificateToPEM(t, certA)
		bPEM, bKey := certificateToPEM(t, certB)
		require.NoError(t, os.WriteFile(certPath, []byte(aPEM), 0o600))
		require.NoError(t, os.WriteFile(keyPath, []byte(aKey), 0o600))

		provider := NewFileProvider(func() string { return certPath }, func() string { return keyPath })
		_, _, err := provider.Load(ctx)
		require.NoError(t, err)

		// Cert written first, key still old: mismatch, error, old cert stays.
		require.NoError(t, os.WriteFile(certPath, []byte(bPEM), 0o600))
		_, _, err = provider.Load(ctx)
		require.Error(t, err)

		// Key caught up: pair is valid again.
		require.NoError(t, os.WriteFile(keyPath, []byte(bKey), 0o600))
		_, info, err := provider.Load(ctx)
		require.NoError(t, err)
		require.Equal(t, "b", info.Subject)
	})

	// Permission errors must name the file and the running user (certbot
	// keys are 0600 root). Skipped when running as root (chmod is no-op).
	t.Run("permission error names file and user", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("running as root: permission bits do not apply")
		}
		dir := t.TempDir()
		certPath, keyPath := writePair(t, dir, cert)
		require.NoError(t, os.Chmod(keyPath, 0o000))

		provider := NewFileProvider(func() string { return certPath }, func() string { return keyPath })
		_, _, err := provider.Load(ctx)
		require.Error(t, err)
		require.Contains(t, err.Error(), "TLS_PRIVATE_KEY_FILE")
		require.Contains(t, err.Error(), "permission denied")
		require.Contains(t, err.Error(), "the service runs as")
	})
}
