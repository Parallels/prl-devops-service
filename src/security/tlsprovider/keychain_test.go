package tlsprovider

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"io"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMapKeychainError(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		contains string
		is       error
	}{
		{
			name:     "interaction not allowed",
			status:   -25308,
			contains: "team-ID partition list",
			is:       ErrKeychainLocked,
		},
		{
			name:     "user canceled at sign time names the fix",
			status:   -128,
			contains: "prldevops tls trust",
			is:       ErrKeychainLocked,
		},
		{
			name:     "auth failed",
			status:   -25293,
			contains: "authentication to the keychain failed",
			is:       ErrKeychainLocked,
		},
		{
			name:     "item not found",
			status:   -25300,
			contains: "OSStatus -25300",
			is:       ErrKeychainItemNotFound,
		},
		{
			name:     "no such keychain",
			status:   -25294,
			contains: "keychain path is invalid",
			is:       ErrKeychainNotFound,
		},
		{
			name:     "not available",
			status:   -25291,
			contains: "Security services are unavailable",
			is:       ErrKeychainUnavailable,
		},
		{
			name:     "unknown status keeps the number",
			status:   -9999,
			contains: "OSStatus -9999",
			is:       nil,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := mapKeychainError(test.status, "list identities")
			require.Error(t, err)
			require.Contains(t, err.Error(), "list identities")
			require.Contains(t, err.Error(), test.contains)
			if test.is != nil {
				require.ErrorIs(t, err, test.is)
			}
		})
	}
}

// blockingSigner simulates the S1 finding: SecKeyCreateSignature waiting on
// a consent dialog that kSecUseAuthenticationUIFail did not suppress.
type blockingSigner struct {
	pub     crypto.PublicKey
	release chan struct{}
	calls   chan struct{}
}

func (b *blockingSigner) Public() crypto.PublicKey { return b.pub }

func (b *blockingSigner) Sign(_ io.Reader, _ []byte, _ crypto.SignerOpts) ([]byte, error) {
	b.calls <- struct{}{}
	<-b.release
	return []byte{0x01}, nil
}

func TestTimeoutSignerFailsFastAndStaysFailed(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	inner := &blockingSigner{pub: key.Public(), release: make(chan struct{}), calls: make(chan struct{}, 8)}
	signer := newTimeoutSigner(inner, 50*time.Millisecond)

	start := time.Now()
	_, err = signer.Sign(rand.Reader, make([]byte, 32), crypto.SHA256)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrKeychainLocked)
	require.Less(t, time.Since(start), time.Second, "must not wait for the blocked call")
	require.Contains(t, err.Error(), "did not respond within")

	// Wait for the blocked goroutine to be parked, then release it so the
	// test leaves no goroutine behind.
	<-inner.calls
	close(inner.release)

	// Sticky: later handshakes fail immediately, no goroutine pile-up.
	start = time.Now()
	for i := 0; i < 50; i++ {
		_, err = signer.Sign(rand.Reader, make([]byte, 32), crypto.SHA256)
		require.Error(t, err)
		require.ErrorIs(t, err, ErrKeychainLocked)
	}
	require.Less(t, time.Since(start), time.Second)
	select {
	case <-inner.calls:
		t.Fatal("no further Sign calls may reach the blocked signer")
	default:
	}
}

func TestTimeoutSignerPassesThroughSuccess(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	digestBytes := sha256.Sum256([]byte("payload"))
	signature, err := newTimeoutSigner(key, time.Second).Sign(rand.Reader, digestBytes[:], crypto.SHA256)
	require.NoError(t, err)
	require.NoError(t, rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digestBytes[:], signature))
}

func TestTimeoutSignerPropagatesInnerError(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	inner := &errorSigner{pub: key.Public(), err: errors.New("SecKeyCreateSignature failed (code -50000): denied")}
	_, err = newTimeoutSigner(inner, time.Second).Sign(rand.Reader, make([]byte, 32), crypto.SHA256)
	require.Error(t, err)
	require.Contains(t, err.Error(), "SecKeyCreateSignature failed")
}

type errorSigner struct {
	pub crypto.PublicKey
	err error
}

func (e *errorSigner) Public() crypto.PublicKey { return e.pub }
func (e *errorSigner) Sign(io.Reader, []byte, crypto.SignerOpts) ([]byte, error) {
	return nil, e.err
}

func TestNewKeychainProviderFailsLoudlyOffMacOS(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin builds distinguish ErrBuiltWithoutKeychain; this pins non-macOS behaviour")
	}

	_, err := New(ProviderConfig{Source: SourceKeychain})
	require.Error(t, err)
	require.ErrorIs(t, err, ErrUnsupportedPlatform)
	require.Contains(t, err.Error(), "only supported on macOS")

	_, err = InspectKeychain("")
	require.ErrorIs(t, err, ErrUnsupportedPlatform)

	err = TestSignKeychain("", KeychainFilter{Label: "x"})
	require.ErrorIs(t, err, ErrUnsupportedPlatform)
}
