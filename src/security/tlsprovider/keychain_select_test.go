package tlsprovider

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// makeDER generates a throwaway identity and returns its certificate DER
// plus its SHA-1 fingerprint, honouring the CN/issuer/validity overrides.
type identitySpec struct {
	CN       string
	IssuerCN string
	Serial   int64
	NotAfter time.Time
}

func makeDER(t *testing.T, spec identitySpec) []byte {
	t.Helper()

	cert := generateTestCertificate(t, testCertOptions{
		CommonName: spec.CN,
		Serial:     spec.Serial,
		NotAfter:   spec.NotAfter,
	})
	block, _ := pem.Decode([]byte(mustPEM(t, cert)))
	require.NotNil(t, block)

	return block.Bytes
}

func mustPEM(t *testing.T, cert tls.Certificate) string {
	t.Helper()

	certPEM, _ := certificateToPEM(t, cert)
	return certPEM
}

func TestSelectIdentity(t *testing.T) {
	now := time.Now()
	inThirty := now.Add(30 * 24 * time.Hour)
	expired := now.Add(-24 * time.Hour)

	// Two generations of the same CN: the newer NotBefore must win (plan Q7
	// renewal imported under the same CN).
	oldDER := makeDER(t, identitySpec{CN: "host.example.com", Serial: 11, NotAfter: inThirty})
	newDER := makeDER(t, identitySpec{CN: "host.example.com", Serial: 12, NotAfter: inThirty.Add(24 * time.Hour)})
	otherCN := makeDER(t, identitySpec{CN: "someone-else.example.com", Serial: 13, NotAfter: inThirty})
	deadDER := makeDER(t, identitySpec{CN: "host.example.com", Serial: 14, NotAfter: expired})

	candidates := []identityCandidate{
		{DER: oldDER}, {DER: newDER}, {DER: otherCN}, {DER: deadDER},
	}

	t.Run("latest valid NotBefore wins among CN matches", func(t *testing.T) {
		selected, err := selectIdentity(candidates, KeychainFilter{Label: "host.example.com"}, now)
		require.NoError(t, err)
		require.Equal(t, int64(12), selected.Leaf.SerialNumber.Int64())
		require.Equal(t, leafSHA1Hex(newDER), selected.SHA1Hex)
	})

	t.Run("SHA-1 filter pins one identity", func(t *testing.T) {
		selected, err := selectIdentity(candidates, KeychainFilter{SHA1: leafSHA1Hex(oldDER)}, now)
		require.NoError(t, err)
		require.Equal(t, int64(11), selected.Leaf.SerialNumber.Int64())
	})

	t.Run("SHA-1 is case-insensitive", func(t *testing.T) {
		selected, err := selectIdentity(candidates, KeychainFilter{SHA1: upper(leafSHA1Hex(oldDER))}, now)
		require.NoError(t, err)
		require.Equal(t, int64(11), selected.Leaf.SerialNumber.Int64())
	})

	t.Run("no match names the filter and counts", func(t *testing.T) {
		_, err := selectIdentity(candidates, KeychainFilter{Label: "nobody.example.com"}, now)
		require.Error(t, err)
		require.Contains(t, err.Error(), "CN=nobody.example.com")
		require.Contains(t, err.Error(), "4 identities considered")
	})

	t.Run("expired match is reported, not selected", func(t *testing.T) {
		expiredOnly := []identityCandidate{{DER: deadDER}}
		_, err := selectIdentity(expiredOnly, KeychainFilter{Label: "host.example.com"}, now)
		require.Error(t, err)
		require.Contains(t, err.Error(), "expired on")
	})

	t.Run("empty filter is refused", func(t *testing.T) {
		_, err := selectIdentity(candidates, KeychainFilter{}, now)
		require.Error(t, err)
		require.Contains(t, err.Error(), "filter is empty")
	})

	t.Run("bad SHA-1 format is refused", func(t *testing.T) {
		_, err := selectIdentity(candidates, KeychainFilter{SHA1: "nothex"}, now)
		require.Error(t, err)
		require.Contains(t, err.Error(), "hex SHA-1")
	})

	t.Run("issuer filter narrows the pool", func(t *testing.T) {
		// Self-signed: x509 takes the Issuer from parent.Subject, so these
		// certificates are "issued" by their own CN.
		selected, err := selectIdentity(candidates, KeychainFilter{IssuerCN: "host.example.com"}, now)
		require.NoError(t, err)
		require.Equal(t, int64(12), selected.Leaf.SerialNumber.Int64())

		_, err = selectIdentity(candidates, KeychainFilter{IssuerCN: "Evil CA"}, now)
		require.Error(t, err)
		require.Contains(t, err.Error(), "issuer=Evil CA")
	})

	t.Run("unparseable candidate is rejected by fingerprint", func(t *testing.T) {
		bad := []identityCandidate{{DER: []byte{0x30, 0x00}}}
		_, err := selectIdentity(bad, KeychainFilter{Label: "x"}, now)
		require.Error(t, err)
		require.Contains(t, err.Error(), "unparseable certificate")
	})

	t.Run("empty keychain points at the diagnostic command", func(t *testing.T) {
		_, err := selectIdentity(nil, KeychainFilter{Label: "x"}, now)
		require.Error(t, err)
		require.Contains(t, err.Error(), "prldevops tls inspect")
	})
}

func TestSelectIdentityRejectsNotYetValid(t *testing.T) {
	future := generateTestCertificate(t, testCertOptions{
		CommonName: "tomorrow", Serial: 21,
		NotBefore: time.Now().Add(2 * time.Hour),
		NotAfter:  time.Now().Add(48 * time.Hour),
	})
	block, _ := pem.Decode([]byte(mustPEM(t, future)))
	require.NotNil(t, block)

	_, err := selectIdentity([]identityCandidate{{DER: block.Bytes}}, KeychainFilter{Label: "tomorrow"}, time.Now())
	require.Error(t, err)
	require.Contains(t, err.Error(), "not yet valid")
}

func TestSelectIdentityTieGoesToLaterNotAfter(t *testing.T) {
	notBefore := time.Now().Add(-time.Hour)
	first := generateTestCertificate(t, testCertOptions{CommonName: "tie", Serial: 31, NotBefore: notBefore, NotAfter: notBefore.Add(48 * time.Hour)})
	second := generateTestCertificate(t, testCertOptions{CommonName: "tie", Serial: 32, NotBefore: notBefore, NotAfter: notBefore.Add(72 * time.Hour)})

	blockFirst, _ := pem.Decode([]byte(mustPEM(t, first)))
	blockSecond, _ := pem.Decode([]byte(mustPEM(t, second)))

	selected, err := selectIdentity(
		[]identityCandidate{{DER: blockFirst.Bytes}, {DER: blockSecond.Bytes}},
		KeychainFilter{Label: "tie"}, time.Now())
	require.NoError(t, err)
	require.Equal(t, int64(32), selected.Leaf.SerialNumber.Int64())

	// Sanity: the leaf really is what selectIdentity claims.
	leaf, err := x509.ParseCertificate(selected.DER)
	require.NoError(t, err)
	require.Equal(t, leaf.SerialNumber.Int64(), selected.Leaf.SerialNumber.Int64())
}

func upper(s string) string {
	out := []byte(s)
	for i := range out {
		if out[i] >= 'a' && out[i] <= 'f' {
			out[i] -= 32
		}
	}

	return string(out)
}
