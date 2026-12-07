package tlsprovider

// Platform-independent keychain surface: the shared types plus the exported
// entry points used by `prldevops tls inspect`. The platform implementations
// live in keychain_darwin_cgo.go (darwin && cgo) and keychain_stub.go.

import "time"

// DefaultKeychainPath is what TLS_KEYCHAIN=system (or unset) resolves to.
// Mirrors config.DefaultKeychainSystemPath; kept separate so tlsprovider
// never imports the config package.
const DefaultKeychainPath = "/Library/Keychains/System.keychain"

// KeychainIdentityInfo is the non-secret description of one keychain
// identity: enough to pick a filter, never any key material.
type KeychainIdentityInfo struct {
	SHA1       string    `json:"sha1"`
	CommonName string    `json:"common_name"`
	IssuerCN   string    `json:"issuer_cn"`
	NotBefore  time.Time `json:"not_before"`
	NotAfter   time.Time `json:"not_after"`
	Keychain   string    `json:"keychain"`
}

// InspectKeychain lists the identities in a keychain (empty path = System).
func InspectKeychain(keychainPath string) ([]KeychainIdentityInfo, error) {
	return inspectKeychain(keychainPath)
}

// TestSignKeychain loads the identity matching the filter and signs one
// random digest — proving out-of-band that the ACL lets THIS binary sign,
// exactly what a TLS handshake will need.
func TestSignKeychain(keychainPath string, filter KeychainFilter) error {
	return testSignKeychain(keychainPath, filter)
}
