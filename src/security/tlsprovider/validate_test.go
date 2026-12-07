package tlsprovider

import (
	"crypto/tls"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestValidate(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	valid := generateTestCertificate(t, testCertOptions{
		CommonName: "valid", NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), Serial: 1,
	})
	expired := generateTestCertificate(t, testCertOptions{
		CommonName: "expired", NotBefore: now.Add(-2 * time.Hour), NotAfter: now.Add(-time.Minute), Serial: 2,
	})
	notYetValid := generateTestCertificate(t, testCertOptions{
		CommonName: "future", NotBefore: now.Add(time.Hour), NotAfter: now.Add(2 * time.Hour), Serial: 3,
	})
	older := generateTestCertificate(t, testCertOptions{
		CommonName: "older", NotBefore: now.Add(-72 * time.Hour), NotAfter: now.Add(24 * time.Hour), Serial: 4,
	})
	newer := generateTestCertificate(t, testCertOptions{
		CommonName: "newer", NotBefore: now.Add(-time.Hour), NotAfter: now.Add(48 * time.Hour), Serial: 5,
	})

	// A certificate whose signer's public key does not match the leaf
	// (the mismatched-keypair case: certbot writing cert and key apart).
	mismatched := generateTestCertificate(t, testCertOptions{CommonName: "mismatch", Serial: 6})
	strayKey := generateTestCertificate(t, testCertOptions{CommonName: "stray", Serial: 7})
	mismatched.PrivateKey = strayKey.PrivateKey

	// A certificate with an unparseable chain element.
	badChain := generateTestCertificate(t, testCertOptions{CommonName: "badchain", Serial: 8})
	badChain.Certificate = append(badChain.Certificate, []byte{0xDE, 0xAD, 0xBE, 0xEF})

	// A certificate without a private key.
	noKey := generateTestCertificate(t, testCertOptions{CommonName: "nokey", Serial: 9})
	noKey.PrivateKey = nil

	tests := []struct {
		name        string
		candidate   *tls.Certificate
		current     *tls.Certificate
		forceOlder  bool
		expectedErr string
	}{
		{name: "valid first load", candidate: &valid},
		{name: "expired", candidate: &expired, expectedErr: "expired"},
		{name: "not yet valid", candidate: &notYetValid, expectedErr: "not yet valid"},
		{name: "no private key", candidate: &noKey, expectedErr: "has no private key"},
		{name: "key does not match leaf", candidate: &mismatched, expectedErr: "does not match certificate"},
		{name: "unparseable chain element", candidate: &badChain, expectedErr: "chain element 1 does not parse"},
		{name: "older than current rejected", candidate: &older, current: &newer, expectedErr: "older than the one being served"},
		{name: "older allowed when forced", candidate: &older, current: &newer, forceOlder: true},
		{name: "newer replaces older", candidate: &newer, current: &older},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := Validate(test.candidate, test.current, now, test.forceOlder)
			if test.expectedErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), test.expectedErr)
		})
	}
}

func TestValidateNilCandidate(t *testing.T) {
	require.Error(t, Validate(nil, nil, time.Now(), false))
}

func TestCertInfoFromCertificate(t *testing.T) {
	cert := generateTestCertificate(t, testCertOptions{CommonName: "subject-cn", Serial: 42})
	// Clear Leaf to exercise the parse path.
	copied := cert
	copied.Leaf = nil

	info, err := certInfoFromCertificate(&copied, SourceFile)
	require.NoError(t, err)
	require.Equal(t, "subject-cn", info.Subject)
	require.Equal(t, "subject-cn", info.Issuer, "self-signed: issuer == subject")
	require.Equal(t, "42", info.Serial)
	require.Equal(t, SourceFile, info.Source)
	require.WithinDuration(t, cert.Leaf.NotAfter, info.NotAfter, time.Second)

	// DER data missing entirely.
	empty := tls.Certificate{}
	_, err = certInfoFromCertificate(&empty, SourceEnv)
	require.Error(t, err)
}

func TestLeafCertificateParsesAndCaches(t *testing.T) {
	cert := generateTestCertificate(t, testCertOptions{CommonName: "x"})
	cert.Leaf = nil

	leaf, err := leafCertificate(&cert)
	require.NoError(t, err)
	require.Equal(t, "x", leaf.Subject.CommonName)
	require.NotNil(t, cert.Leaf, "leaf must be cached back on the certificate")
}
