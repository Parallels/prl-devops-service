//go:build !(darwin && cgo)

package tlsprovider

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Keychain must fail loudly, never silently fall back (plan §2.1/D6). Only builds that use the stub
// (everything except darwin with cgo) have this behaviour: a darwin cgo build really supports it.
func TestNewKeychainUnsupported(t *testing.T) {
	provider, err := New(ProviderConfig{Source: SourceKeychain})
	require.Nil(t, provider)
	require.ErrorIs(t, err, ErrUnsupportedPlatform)
}
