//go:build darwin && cgo

package tlsprovider

import (
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/stretchr/testify/require"
)

// The CI leg (task 08): a disposable keychain created with
// `security create-keychain`, holding a freshly generated NON-EXTRACTABLE
// (-x at import) identity, proves the whole keychain path — import, lookup,
// sign — on the macOS runner without touching the machine keychains. Any
// environment where the Keychain APIs are unreachable skips cleanly; the
// full identity/ACL matrix stays the QA runbook's job.

func randomHex(t *testing.T) string {
	t.Helper()

	buf := make([]byte, 12)
	_, err := rand.Read(buf)
	require.NoError(t, err)

	return hex.EncodeToString(buf)
}

func runSecurity(t *testing.T, args ...string) (string, error) {
	t.Helper()

	out, err := exec.Command("security", args...).CombinedOutput()

	return string(out), err
}

func TestKeychainProviderServesDisposableIdentity(t *testing.T) {
	dir := t.TempDir()
	suffix := randomHex(t)

	keychainPath := filepath.Join(dir, "prl-devops-ci-"+suffix+".keychain-db")
	keychainPassword := randomHex(t)
	if out, err := runSecurity(t, "create-keychain", "-p", keychainPassword, keychainPath); err != nil {
		t.Skipf("keychain APIs unavailable in this environment: %v: %s", err, out)
	}
	t.Cleanup(func() { _, _ = runSecurity(t, "delete-keychain", keychainPath) })

	// Keep it unlocked for the duration of the test (no timeout lock).
	if out, err := runSecurity(t, "set-keychain-settings", "-u", keychainPath); err != nil {
		t.Skipf("cannot pin keychain settings: %v: %s", err, out)
	}
	if out, err := runSecurity(t, "unlock-keychain", "-p", keychainPassword, keychainPath); err != nil {
		t.Fatalf("unlock disposable keychain: %v: %s", err, out)
	}

	// Generate the identity and import it non-extractable (-x): the private
	// key must be unusable for anything but signing while it lives in the
	// keychain — the exact shape of the customer requirement (brief §1).
	const commonName = "prl-devops-disposable-ci"
	cert := generateTestCertificate(t, testCertOptions{CommonName: commonName})
	certPEM, keyPEM := certificateToPEM(t, cert)

	certFile := filepath.Join(dir, "identity.pem")
	keyFile := filepath.Join(dir, "identity-key.pem")
	pkcs12File := filepath.Join(dir, "identity.p12")
	require.NoError(t, os.WriteFile(certFile, []byte(certPEM), 0o600))
	require.NoError(t, os.WriteFile(keyFile, []byte(keyPEM), 0o600))

	const pkcs12Password = "ci-ephemeral"
	// /usr/bin/openssl is LibreSSL: `security import` rejects the PKCS#12 files that Homebrew's
	// OpenSSL 3 (first on PATH on the runners) writes ("MAC verification failed").
	opensslBin := "/usr/bin/openssl"
	if _, statErr := os.Stat(opensslBin); statErr != nil {
		opensslBin = "openssl"
	}
	out, err := exec.Command(opensslBin, "pkcs12", "-export",
		"-inkey", keyFile, "-in", certFile, "-out", pkcs12File,
		"-passout", "pass:"+pkcs12Password).CombinedOutput()
	if err != nil {
		t.Skipf("openssl unavailable for the disposable identity: %v: %s", err, string(out))
	}
	// The non-extractable key's ACL must trust whoever signs with it, so the
	// import names the running test binary explicitly (that is what a
	// deployment does with the service binary — brief §1's Jamf step).
	if out, err := runSecurity(t, "import", pkcs12File, "-k", keychainPath,
		"-P", pkcs12Password, "-x",
		"-T", "/usr/bin/security", "-T", os.Args[0]); err != nil {
		t.Fatalf("import identity into disposable keychain: %v: %s", err, out)
	}

	provider, err := newKeychainProvider(ProviderConfig{
		KeychainPath:  constValue(keychainPath),
		KeychainLabel: constValue(commonName),
	})
	require.NoError(t, err)

	loaded, info, err := provider.Load(basecontext.NewBaseContext())
	require.NoError(t, err, "the disposable identity must serve")
	require.NotNil(t, loaded)
	require.Contains(t, info.Subject, commonName)

	// The served leaf is the one we generated...
	leaf, err := x509.ParseCertificate(loaded.Certificate[0])
	require.NoError(t, err)
	require.Equal(t, commonName, leaf.Subject.CommonName)

	// ...and the key can sign, which is the only thing a TLS server needs
	// from a non-extractable key.
	signer, ok := loaded.PrivateKey.(interface {
		Sign(rand io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error)
	})
	require.True(t, ok, "served key must be a crypto.Signer, got %T", loaded.PrivateKey)

	digest := sha256.Sum256([]byte("handshake-shape"))
	sig, err := signer.Sign(rand.Reader, digest[:], crypto.SHA256)
	require.NoError(t, err)
	require.NotEmpty(t, sig)

	// An empty filter still fails loudly against a real keychain path.
	empty, err := newKeychainProvider(ProviderConfig{KeychainPath: constValue(keychainPath)})
	require.NoError(t, err)
	_, _, err = empty.Load(basecontext.NewBaseContext())
	require.Error(t, err)
	require.Contains(t, err.Error(), "filter is empty")
}

func TestKeychainProviderUnknownLabelFails(t *testing.T) {
	dir := t.TempDir()
	suffix := randomHex(t)

	keychainPath := filepath.Join(dir, "prl-devops-ci-empty-"+suffix+".keychain-db")
	password := randomHex(t)
	if out, err := runSecurity(t, "create-keychain", "-p", password, keychainPath); err != nil {
		t.Skipf("keychain APIs unavailable in this environment: %v: %s", err, out)
	}
	t.Cleanup(func() { _, _ = runSecurity(t, "delete-keychain", keychainPath) })
	if out, err := runSecurity(t, "unlock-keychain", "-p", password, keychainPath); err != nil {
		t.Skipf("cannot unlock disposable keychain: %v: %s", err, out)
	}

	provider, err := newKeychainProvider(ProviderConfig{
		KeychainPath:  constValue(keychainPath),
		KeychainLabel: constValue("identity-that-does-not-exist-" + suffix),
	})
	require.NoError(t, err)

	_, _, err = provider.Load(basecontext.NewBaseContext())
	require.Error(t, err, "an unknown label must never serve anything")
}

func constValue(v string) ConfigValueFunc {
	return func() string { return v }
}
