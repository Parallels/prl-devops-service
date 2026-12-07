package tlsprovider

import (
	"crypto/tls"
	"errors"
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/stretchr/testify/require"
)

func TestSetKeychainPartitionListDryRun(t *testing.T) {
	rendered, err := SetKeychainPartitionList("/Library/Keychains/System.keychain", []string{"4C6364ACXT", " "}, true)
	require.NoError(t, err)
	require.Contains(t, rendered, "set-key-partition-list")
	require.Contains(t, rendered, "-S apple-tool:,apple:,codesign:,teamid:4C6364ACXT")
	require.Contains(t, rendered, "-k ''", "the password slot must stay empty (D9)")
	require.Contains(t, rendered, "/Library/Keychains/System.keychain")
}

func TestSetKeychainPartitionListRefusesNonMacOS(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("pins the non-macOS refusal")
	}

	_, err := SetKeychainPartitionList("/tmp/x.keychain", nil, false)
	require.ErrorIs(t, err, ErrUnsupportedPlatform)
	require.Contains(t, err.Error(), "would be")
}

// upgradeBrokenProvider serves a working certificate once, then fails every
// Load with the post-upgrade -25308: exactly what the service must survive.
type upgradeBrokenProvider struct {
	certificate *tls.Certificate
	info        CertInfo
	broke       bool
}

func (u *upgradeBrokenProvider) Name() string { return SourceKeychain }

func (u *upgradeBrokenProvider) Load(ctx basecontext.ApiContext) (*tls.Certificate, CertInfo, error) {
	if !u.broke {
		u.broke = true
		return u.certificate, u.info, nil
	}

	return nil, CertInfo{}, fmt.Errorf("list identities in /Library/Keychains/System.keychain: %w",
		mapKeychainError(osStatusInteractionNotAllowed, "signing identity "+u.info.Serial))
}

// Task 04a deliverable 4: after an upgrade breaks silent signing the reload
// fails, lastReloadError carries the exact operator wording, and the
// previous certificate keeps serving from the holder.
func TestUpgradeBreaksSigningKeepsServingAndNamesTheCommand(t *testing.T) {
	cert := generateTestCertificate(t, testCertOptions{CommonName: "serving-through-upgrade", Serial: 771})
	provider := &upgradeBrokenProvider{
		certificate: &cert,
		info:        CertInfo{Source: SourceKeychain, Subject: "serving-through-upgrade", Serial: "0303"},
	}

	holder := NewHolder(nil, CertInfo{})
	reloader := NewReloader(provider, holder, time.Minute, nil, nil)

	ctx := basecontext.NewBaseContext()
	swapped, err := reloader.Reload(ctx)
	require.NoError(t, err)
	require.True(t, swapped)

	// The upgrade: next Load hits -25308.
	swapped, err = reloader.Reload(ctx)
	require.Error(t, err)
	require.False(t, swapped)
	require.ErrorIs(t, err, ErrKeychainLocked)
	require.Contains(t, err.Error(), "binary no longer trusted for this key; run 'prldevops tls trust'")

	// lastReloadError (what GET /config/tls surfaces) carries the same words...
	status := reloader.Status()
	require.Contains(t, status.LastReloadError, "binary no longer trusted for this key")
	require.Contains(t, status.LastReloadError, "prldevops tls trust")

	// ...while the handshake still serves the pre-upgrade certificate.
	hello, serveErr := holder.GetCertificate(&tls.ClientHelloInfo{})
	require.NoError(t, serveErr)
	require.Equal(t, cert.Leaf.SerialNumber, hello.Leaf.SerialNumber)
	require.NotNil(t, holder.Current())

	_, err = reloader.Check(ctx)
	require.Error(t, err, "dry-run reports the same breakage")
}

func TestMapKeychainErrorTimeoutWordingPointsAtTrust(t *testing.T) {
	err := mapKeychainError(osStatusInteractionNotAllowed, "sign")
	require.Contains(t, err.Error(), "run 'prldevops tls trust'")
	require.True(t, errors.Is(err, ErrKeychainLocked))
}
