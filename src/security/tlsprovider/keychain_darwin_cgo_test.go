//go:build darwin && cgo

package tlsprovider

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/stretchr/testify/require"
)

// Real-Keychain smoke tests. They run only on macOS with cgo and skip
// cleanly where the environment has no keychain access (CI runners): the
// full identity/ACL matrix is the QA runbook's job, not the unit suite's.

var sha1Hex = regexp.MustCompile(`^[0-9a-f]{40}$`)

func TestInspectKeychainSmoke(t *testing.T) {
	infos, err := InspectKeychain("")
	if err != nil {
		t.Skipf("no keychain access in this environment: %v", err)
	}

	for _, info := range infos {
		require.True(t, sha1Hex.MatchString(info.SHA1), "sha1 %q must be hex", info.SHA1)
		require.False(t, info.NotAfter.Before(info.NotBefore), "%s window is inverted", info.SHA1)
		require.NotEmpty(t, info.Keychain)
	}

	t.Logf("listed %d identities from the System keychain", len(infos))
}

func TestKeychainProviderEmptyFilterFailsLoudly(t *testing.T) {
	provider, err := newKeychainProvider(ProviderConfig{})
	require.NoError(t, err)
	require.Equal(t, SourceKeychain, provider.Name())

	_, _, err = provider.Load(basecontext.NewBaseContext())
	if err == nil {
		t.Fatal("an empty filter must never serve a certificate")
	}
	if strings.Contains(err.Error(), "open keychain") {
		t.Skipf("keychain not reachable in this environment: %v", err)
	}
	require.Contains(t, err.Error(), "filter is empty")
}
