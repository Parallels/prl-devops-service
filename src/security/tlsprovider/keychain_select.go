package tlsprovider

// Keychain identity selection, pure Go (no build tag): the macOS cgo layer
// only lists identities; every rule that decides *which* identity gets
// served lives here and is tested on any platform.
//
// S1 finding that shapes this file: label-based SecItem queries returned the
// wrong certificate, so the provider lists ALL identities (kSecMatchLimitAll)
// and filters here by CN / SHA-1 / issuer CN (plan Q7: renewals import a
// newer identity with the same CN, the latest valid one wins).

import (
	"crypto"
	"crypto/sha1" //nolint:gosec // fingerprinting, not a security decision
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// KeychainFilter is the identity selector from config. At least one field
// must be set (enforced by config validation) — an unfiltered search over
// everyone's identities is ambiguous by design.
type KeychainFilter struct {
	Label    string // certificate subject CN
	SHA1     string // leaf DER SHA-1 fingerprint, hex, case-insensitive
	IssuerCN string // issuer CN (e.g. an internal SCEP CA)
}

func (f KeychainFilter) IsEmpty() bool {
	return f.Label == "" && f.SHA1 == "" && f.IssuerCN == ""
}

func (f KeychainFilter) isEmpty() bool {
	return f.IsEmpty()
}

func (f KeychainFilter) describe() string {
	parts := make([]string, 0, 3)
	if f.Label != "" {
		parts = append(parts, "CN="+f.Label)
	}
	if f.SHA1 != "" {
		parts = append(parts, "sha1="+f.SHA1)
	}
	if f.IssuerCN != "" {
		parts = append(parts, "issuer="+f.IssuerCN)
	}

	return strings.Join(parts, ", ")
}

// identityCandidate is one listed identity: its certificate DER and, on
// darwin+cgo builds, the private key reference wrapped as a crypto.Signer.
// Selection runs before any key material is touched.
type identityCandidate struct {
	DER    []byte
	Signer crypto.Signer
}

// selectedIdentity is the outcome of selectIdentity.
type selectedIdentity struct {
	Leaf    *x509.Certificate
	DER     []byte
	Signer  crypto.Signer
	SHA1Hex string
}

// selectIdentity applies the filter, drops expired and not-yet-valid
// identities, and picks the remaining one with the latest NotBefore (ties:
// later NotAfter, then higher SHA-1 for determinism). Errors name the
// filter, how many identities were considered and the SHA-1 of the rejected
// ones — never key material.
// errEmptyKeychainFilter is the error for a keychain source with no identity selector. It is
// returned before the keychain is opened, so a missing selector is reported the same way on every
// machine (not as whatever the keychain happens to answer when it holds no identity).
func errEmptyKeychainFilter() error {
	return fmt.Errorf("keychain identity filter is empty: set %s, %s or %s",
		"TLS_KEYCHAIN_IDENTITY_LABEL", "TLS_KEYCHAIN_IDENTITY_SHA1", "TLS_KEYCHAIN_ISSUER_CN")
}

func selectIdentity(candidates []identityCandidate, filter KeychainFilter, now time.Time) (*selectedIdentity, error) {
	if filter.isEmpty() {
		return nil, errEmptyKeychainFilter()
	}

	expectedSHA1 := ""
	if filter.SHA1 != "" {
		decoded, err := hex.DecodeString(filter.SHA1)
		if err != nil || len(decoded) != 20 {
			return nil, fmt.Errorf("%s is not a 40-character hex SHA-1 fingerprint: '%s'",
				"TLS_KEYCHAIN_IDENTITY_SHA1", filter.SHA1)
		}
		expectedSHA1 = strings.ToLower(hex.EncodeToString(decoded))
	}

	var (
		best       *selectedIdentity
		considered int
		rejected   []string
	)

	for _, candidate := range candidates {
		if len(candidate.DER) == 0 {
			continue
		}
		considered++

		leaf, err := x509.ParseCertificate(candidate.DER)
		if err != nil {
			rejected = append(rejected, fmt.Sprintf("unparseable certificate (sha1 %s)", shortSHA1(candidate.DER)))
			continue
		}

		fingerprint := leafSHA1Hex(candidate.DER)
		if filter.Label != "" && leaf.Subject.CommonName != filter.Label {
			continue // not this filter's identity; silent, other candidates compete
		}
		if expectedSHA1 != "" && fingerprint != expectedSHA1 {
			continue
		}
		if filter.IssuerCN != "" && leaf.Issuer.CommonName != filter.IssuerCN {
			continue
		}
		if now.Before(leaf.NotBefore) {
			rejected = append(rejected, fmt.Sprintf("%s not yet valid (notBefore %s)", fingerprint, leaf.NotBefore.Format(time.RFC3339)))
			continue
		}
		if now.After(leaf.NotAfter) {
			rejected = append(rejected, fmt.Sprintf("%s expired on %s", fingerprint, leaf.NotAfter.Format(time.RFC3339)))
			continue
		}

		current := &selectedIdentity{
			Leaf:    leaf,
			DER:     candidate.DER,
			Signer:  candidate.Signer,
			SHA1Hex: fingerprint,
		}
		if best == nil ||
			leaf.NotBefore.After(best.Leaf.NotBefore) ||
			(leaf.NotBefore.Equal(best.Leaf.NotBefore) && leaf.NotAfter.After(best.Leaf.NotAfter)) {
			best = current
		}
	}

	if best == nil {
		message := fmt.Sprintf("no valid keychain identity matches [%s]: %d identities considered", filter.describe(), considered)
		if len(rejected) > 0 {
			message += "; rejected: " + strings.Join(rejected, "; ")
		}
		if considered == 0 {
			message += " (is the keychain path right and unlocked? prldevops tls inspect lists identities)"
		}
		return nil, fmt.Errorf("%s", message)
	}

	return best, nil
}

func leafSHA1Hex(der []byte) string {
	sum := sha1.Sum(der) //nolint:gosec // certificate fingerprint
	return hex.EncodeToString(sum[:])
}

func shortSHA1(der []byte) string {
	full := leafSHA1Hex(der)
	if len(full) > 12 {
		return full[:12] + "…"
	}
	return full
}
