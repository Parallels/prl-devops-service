package tlsprovider

import (
	"bytes"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"time"
)

// Validate checks a candidate certificate before it may replace the one
// being served (goal G5: a bad new certificate never replaces a working
// one). It checks: key matches the leaf, chain parses, the validity window
// covers now, and — unless forceOlder is set — the candidate is not older
// than the current certificate. current may be nil (first load).
//
// A mismatch is what catches the Let's Encrypt "cert and key written as two
// separate writes" window: the pair only validates when both files are
// consistent.
func Validate(candidate *tls.Certificate, current *tls.Certificate, now time.Time, forceOlder bool) error {
	leaf, err := leafCertificate(candidate)
	if err != nil {
		return err
	}

	if candidate.PrivateKey == nil {
		return fmt.Errorf("certificate %s has no private key", leaf.Subject.CommonName)
	}

	signer, ok := candidate.PrivateKey.(crypto.Signer)
	if !ok {
		return fmt.Errorf("certificate %s private key is not a crypto.Signer", leaf.Subject.CommonName)
	}

	// Key must match the leaf (X509KeyPair enforces this for parsed PEMs;
	// the check also covers a custom crypto.Signer, e.g. the Keychain one).
	if err := validateKeyMatchesLeaf(signer, leaf); err != nil {
		return err
	}

	// Chain: every element after the leaf must parse.
	for i := 1; i < len(candidate.Certificate); i++ {
		if _, err := x509.ParseCertificate(candidate.Certificate[i]); err != nil {
			return fmt.Errorf("certificate chain element %d does not parse: %w", i, err)
		}
	}

	if now.Before(leaf.NotBefore) {
		return fmt.Errorf("certificate not yet valid (valid from %s)", leaf.NotBefore)
	}
	if !now.Before(leaf.NotAfter) {
		return fmt.Errorf("certificate expired on %s", leaf.NotAfter)
	}

	if current != nil && !forceOlder {
		currentLeaf, err := leafCertificate(current)
		if err == nil && leaf.NotBefore.Before(currentLeaf.NotBefore) {
			return fmt.Errorf("candidate certificate is older than the one being served (candidate NotBefore %s < current NotBefore %s); fix the source or reload with force",
				leaf.NotBefore, currentLeaf.NotBefore)
		}
	}

	return nil
}

// validateKeyMatchesLeaf compares the signer's public key with the leaf's.
func validateKeyMatchesLeaf(signer crypto.Signer, leaf *x509.Certificate) error {
	if signer.Public() == nil {
		return fmt.Errorf("private key exposes no public key for certificate %s", leaf.Subject.CommonName)
	}

	expected, err := x509.MarshalPKIXPublicKey(leaf.PublicKey)
	if err != nil {
		return fmt.Errorf("cannot encode leaf public key: %w", err)
	}
	actual, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return fmt.Errorf("cannot encode private key's public half: %w", err)
	}

	if !bytes.Equal(expected, actual) {
		return fmt.Errorf("private key does not match certificate %s", leaf.Subject.CommonName)
	}

	return nil
}
