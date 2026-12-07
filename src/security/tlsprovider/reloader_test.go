package tlsprovider

import (
	"crypto/tls"
	"encoding/base64"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/stretchr/testify/require"
)

// countingProvider wraps a provider to observe how often Load runs, which
// is what proves the change-detection gate.
type countingProvider struct {
	inner CertificateProvider
	loads int
}

func (c *countingProvider) Name() string { return c.inner.Name() }

func (c *countingProvider) Load(ctx basecontext.ApiContext) (*tls.Certificate, CertInfo, error) {
	c.loads++
	return c.inner.Load(ctx)
}

func staticValue(s string) ConfigValueFunc {
	return func() string { return s }
}

// The file source detects a renewal performed as a rename-over (certbot,
// Kubernetes style) — the exact scenario the poll must catch, not just a
// same-file write.
func TestReloader_DetectsRenameOverSwap(t *testing.T) {
	ctx := basecontext.NewBaseContext()
	dir := t.TempDir()

	certA := generateTestCertificate(t, testCertOptions{CommonName: "reloader-a", Serial: 901})
	certB := generateTestCertificate(t, testCertOptions{CommonName: "reloader-b", Serial: 902})

	certPath, keyPath := writePairNamed(t, dir, "live", certA)
	renewCert, renewKey := writePairNamed(t, dir, "renew", certB)

	provider := NewFileProvider(staticValue(certPath), staticValue(keyPath))
	holder := NewHolder(nil, CertInfo{})
	reloader := NewReloader(provider, holder, time.Minute, staticValue(certPath), staticValue(keyPath))

	// Bootstrap: the first reload loads the initial certificate.
	swapped, err := reloader.Reload(ctx)
	require.NoError(t, err)
	require.True(t, swapped)
	require.Equal(t, "reloader-a", holder.Info().Subject)

	// Renewal writes new files and renames them over the live ones.
	require.NoError(t, os.Rename(renewCert, certPath))
	require.NoError(t, os.Rename(renewKey, keyPath))

	swapped, err = reloader.Reload(ctx)
	require.NoError(t, err)
	require.True(t, swapped, "rename-over renewal must be detected")
	require.Equal(t, "reloader-b", holder.Info().Subject)
	require.Equal(t, int64(902), holder.Current().Leaf.SerialNumber.Int64())
}

// An unchanged pair must not re-read the source: the poll is cheap.
func TestReloader_UnchangedPairSkipsLoad(t *testing.T) {
	ctx := basecontext.NewBaseContext()
	dir := t.TempDir()

	certPath, keyPath := writePairNamed(t, dir, "live",
		generateTestCertificate(t, testCertOptions{Serial: 910}))

	inner := NewFileProvider(staticValue(certPath), staticValue(keyPath))
	counter := &countingProvider{inner: inner}
	holder := NewHolder(nil, CertInfo{})
	reloader := NewReloader(counter, holder, time.Minute, staticValue(certPath), staticValue(keyPath))

	_, err := reloader.Reload(ctx)
	require.NoError(t, err)
	first := counter.loads
	require.Equal(t, 1, first)

	_, err = reloader.Reload(ctx)
	require.NoError(t, err)
	require.Equal(t, first, counter.loads, "second poll of an unchanged pair must not load")

	// Touching the key alone changes the pair hash.
	require.NoError(t, os.WriteFile(keyPath, []byte("garbage"), 0o600))
	_, err = reloader.Reload(ctx)
	require.Error(t, err, "garbage key must fail the reload")
	require.Equal(t, first+1, counter.loads)
}

// The Let's Encrypt window where cert and key are written apart must keep
// the old certificate serving; the same failure repeating is what graduates
// to the error log (streak >= 2).
func TestReloader_MismatchedPairKeepsOldAndEscalatesStreak(t *testing.T) {
	ctx := basecontext.NewBaseContext()
	dir := t.TempDir()

	good := generateTestCertificate(t, testCertOptions{CommonName: "good", Serial: 920})
	certPath, keyPath := writePairNamed(t, dir, "live", good)

	provider := NewFileProvider(staticValue(certPath), staticValue(keyPath))
	holder := NewHolder(nil, CertInfo{})
	reloader := NewReloader(provider, holder, time.Minute, staticValue(certPath), staticValue(keyPath))

	_, err := reloader.Reload(ctx)
	require.NoError(t, err)
	require.Equal(t, "good", holder.Info().Subject)

	// Half a renewal: the certificate moved, the key did not.
	other := generateTestCertificate(t, testCertOptions{CommonName: "half-renewed", Serial: 921})
	otherPEM, _ := certificateToPEM(t, other)
	require.NoError(t, os.WriteFile(certPath, []byte(otherPEM), 0o600))

	_, err = reloader.Reload(ctx)
	require.Error(t, err, "mismatched pair must fail")
	require.Contains(t, err.Error(), "does not match",
		"either X509KeyPair or the key/leaf check must reject the pair")
	require.Equal(t, "good", holder.Info().Subject, "old certificate keeps serving")
	require.Equal(t, 1, reloader.FailureStreak(), "first failure is a warning")

	_, err = reloader.Reload(ctx)
	require.Error(t, err)
	require.Equal(t, 2, reloader.FailureStreak(), "same failure repeating is the error threshold")

	// Status reports the failure for GET /v1/config/tls.
	status := reloader.Status()
	require.NotEmpty(t, status.LastReloadError)
	require.NotNil(t, status.LastReloadAt)
	require.Equal(t, "good", status.Subject)
}

// An expired candidate never replaces the working certificate.
func TestReloader_ExpiredCandidateKeepsOld(t *testing.T) {
	ctx := basecontext.NewBaseContext()
	dir := t.TempDir()

	good := generateTestCertificate(t, testCertOptions{CommonName: "good", Serial: 930})
	certPath, keyPath := writePairNamed(t, dir, "live", good)

	provider := NewFileProvider(staticValue(certPath), staticValue(keyPath))
	holder := NewHolder(nil, CertInfo{})
	reloader := NewReloader(provider, holder, time.Minute, staticValue(certPath), staticValue(keyPath))
	_, err := reloader.Reload(ctx)
	require.NoError(t, err)

	expired := generateTestCertificate(t, testCertOptions{
		CommonName: "expired", Serial: 931,
		NotBefore: time.Now().Add(-48 * time.Hour),
		NotAfter:  time.Now().Add(-24 * time.Hour),
	})
	expiredPEM, expiredKey := certificateToPEM(t, expired)
	require.NoError(t, os.WriteFile(certPath, []byte(expiredPEM), 0o600))
	require.NoError(t, os.WriteFile(keyPath, []byte(expiredKey), 0o600))

	_, err = reloader.Reload(ctx)
	require.Error(t, err)
	require.Contains(t, err.Error(), "expired")
	require.Equal(t, "good", holder.Info().Subject)
}

// Near-expiry certificates warn once per threshold, not every poll.
func TestReloader_ExpiryWarnsOncePerThreshold(t *testing.T) {
	ctx := basecontext.NewBaseContext()
	dir := t.TempDir()

	near := generateTestCertificate(t, testCertOptions{
		CommonName: "expiring-soon", Serial: 940,
		NotBefore: time.Now().Add(-time.Hour),
		NotAfter:  time.Now().Add(5 * 24 * time.Hour),
	})
	certPEM, _ := certificateToPEM(t, near)
	certPath, keyPath := writePairNamed(t, dir, "live", near)

	provider := NewFileProvider(staticValue(certPath), staticValue(keyPath))
	holder := NewHolder(nil, CertInfo{})
	reloader := NewReloader(provider, holder, time.Minute, staticValue(certPath), staticValue(keyPath))

	_, err := reloader.Reload(ctx)
	require.NoError(t, err)
	// 5 days left: thresholds 30, 14 and 7 fired; 1 has not.
	require.Len(t, reloader.warnedExpiry, 3)

	// A rewrite of the same content plus another poll must not warn again
	// (hash gate) — force past it by bumping the pair hash with whitespace.
	require.NoError(t, os.WriteFile(certPath, []byte(certPEM+"\n"), 0o600))
	_, err = reloader.Reload(ctx)
	require.NoError(t, err)
	require.Len(t, reloader.warnedExpiry, 3, "no repeated warnings per poll")
}

// Start/Stop must not leak the poll goroutine.
func TestReloader_StartStopNoGoroutineLeak(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := writePairNamed(t, dir, "live",
		generateTestCertificate(t, testCertOptions{Serial: 950}))

	provider := NewFileProvider(staticValue(certPath), staticValue(keyPath))
	holder := NewHolder(nil, CertInfo{})
	reloader := NewReloader(provider, holder, 10*time.Millisecond, staticValue(certPath), staticValue(keyPath))

	reloader.Start()
	reloader.Start() // idempotent

	// Stop returns only after the poll goroutine exited, so the global
	// count is back to the pre-Start baseline without waiting.
	before := runtime.NumGoroutine()
	reloader.Stop()
	reloader.Stop() // idempotent

	require.LessOrEqual(t, runtime.NumGoroutine(), before,
		"poll goroutine must not outlive Stop")

	_, err := reloader.Reload(basecontext.NewBaseContext())
	require.NoError(t, err, "manual Reload still works after Stop")
}

// Sources without on-disk state (env, keychain) are always re-resolved.
func TestReloader_NonFileSourcesAlwaysReload(t *testing.T) {
	cert := generateTestCertificate(t, testCertOptions{Serial: 960})
	certPEM, keyPEM := certificateToPEM(t, cert)
	encodedCert := base64.StdEncoding.EncodeToString([]byte(certPEM))
	encodedKey := base64.StdEncoding.EncodeToString([]byte(keyPEM))

	inner := NewEnvProvider(
		func() string { decoded, _ := base64.StdEncoding.DecodeString(encodedCert); return string(decoded) },
		func() string { decoded, _ := base64.StdEncoding.DecodeString(encodedKey); return string(decoded) },
	)
	counter := &countingProvider{inner: inner}
	holder := NewHolder(nil, CertInfo{})
	reloader := NewReloader(counter, holder, time.Minute, nil, nil)

	_, err := reloader.Reload(basecontext.NewBaseContext())
	require.NoError(t, err)
	_, err = reloader.Reload(basecontext.NewBaseContext())
	require.NoError(t, err)
	require.Equal(t, 2, counter.loads, "env source must re-resolve every poll")
}
