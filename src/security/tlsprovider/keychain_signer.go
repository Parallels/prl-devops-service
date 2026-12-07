package tlsprovider

// Keychain error mapping and the Sign() timeout wrapper, pure Go (no build
// tag, testable on Linux). The Security framework talks to the keychain
// daemon through these codes; the table and wording are from the
// implementation guide §9 and the S1 spike results.

import (
	"crypto"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Sentinel errors for the OSStatus values the service must react to.
var (
	// ErrKeychainLocked: keychain locked in this session or the binary is
	// not trusted for this key (errSecInteractionNotAllowed -25308,
	// errSecAuthFailed -25293). The previous certificate keeps serving.
	ErrKeychainLocked = errors.New("keychain locked in this session or binary not trusted for this key")

	// ErrKeychainItemNotFound: no identity matches the filter, or the
	// certificate has no private key paired with it (errSecItemNotFound
	// -25300). Startup validation error; reload keeps the previous cert.
	ErrKeychainItemNotFound = errors.New("no keychain identity matches the filter, or no private key is paired with the certificate")

	// ErrKeychainNotFound: TLS_KEYCHAIN path invalid (errSecNoSuchKeychain
	// -25294). Startup validation error.
	ErrKeychainNotFound = errors.New("keychain path is invalid")

	// ErrKeychainUnavailable: Security services unavailable (errSecNotAvailable
	// -25291). Keep previous cert, log.
	ErrKeychainUnavailable = errors.New("macOS Security services are unavailable")
)

const (
	osStatusUserCanceled          = -128 // consent dialog dismissed / access denied at sign time
	osStatusInteractionNotAllowed = -25308
	osStatusAuthFailed            = -25293
	osStatusItemNotFound          = -25300
	osStatusNoSuchKeychain        = -25294
	osStatusNotAvailable          = -25291
)

// mapKeychainError turns an OSStatus into an admin-readable error carrying
// the right sentinel (guide §9). detail is extra context from the caller
// (never secret material).
func mapKeychainError(osStatus int, detail string) error {
	base := detail
	if base == "" {
		base = "keychain operation"
	}

	switch osStatus {
	case osStatusInteractionNotAllowed:
		// Exact wording required by task 04a for the post-upgrade case: an
		// upgrade replaced the binary and the ACL no longer matches its
		// code signature (OSStatus -25308, experiments row 13).
		return fmt.Errorf("%s: binary no longer trusted for this key; run 'prldevops tls trust' (%w) — check the -T trusted apps and the team-ID partition list (OSStatus %d)",
			base, ErrKeychainLocked, osStatus)
	case osStatusUserCanceled:
		// A macOS consent dialog was shown for the key (the binary is not in its ACL) and was
		// dismissed or denied. Same fix as -25308, so say so instead of surfacing "CSSM Exception".
		return fmt.Errorf("%s: access to the key was denied or its consent dialog was dismissed: binary not trusted for this key; run 'prldevops tls trust' (%w) — check the -T trusted apps and the team-ID partition list (OSStatus %d)",
			base, ErrKeychainLocked, osStatus)
	case osStatusAuthFailed:
		return fmt.Errorf("%s: %w — authentication to the keychain failed (OSStatus %d)",
			base, ErrKeychainLocked, osStatus)
	case osStatusItemNotFound:
		return fmt.Errorf("%s: %w (OSStatus %d)", base, ErrKeychainItemNotFound, osStatus)
	case osStatusNoSuchKeychain:
		return fmt.Errorf("%s: %w (OSStatus %d)", base, ErrKeychainNotFound, osStatus)
	case osStatusNotAvailable:
		return fmt.Errorf("%s: %w (OSStatus %d)", base, ErrKeychainUnavailable, osStatus)
	default:
		return fmt.Errorf("%s: OSStatus %d", base, osStatus)
	}
}

// signStatusError maps the OSStatus values a failed SecKeyCreateSignature can return when the
// binary is not trusted for the key to the admin-readable error naming the fix; nil for any
// other status (the caller keeps the raw message).
func signStatusError(osStatus int) error {
	switch osStatus {
	case osStatusUserCanceled, osStatusInteractionNotAllowed, osStatusAuthFailed:
		return mapKeychainError(osStatus, "keychain signing failed")
	}
	return nil
}

// defaultKeychainSignTimeout bounds a SecKeyCreateSignature call. S1 proved
// kSecUseAuthenticationUIFail does NOT suppress the consent dialog at sign
// time, so an unapproved ACL would otherwise hang handshakes forever: a
// failed sign is an error, never a hang.
const defaultKeychainSignTimeout = 10 * time.Second

// timeoutSigner wraps a crypto.Signer (the SecKeyRef-backed signer) with a
// hard per-call timeout and fail-fast after the first timeout, so a locked
// keychain or an unapproved ACL never blocks the handshake pool.
type timeoutSigner struct {
	inner    crypto.Signer
	timeout  time.Duration
	timedOut chan struct{} // closed on first timeout: later calls fail fast
	closeNow sync.Once
}

func newTimeoutSigner(inner crypto.Signer, timeout time.Duration) *timeoutSigner {
	if timeout <= 0 {
		timeout = defaultKeychainSignTimeout
	}

	return &timeoutSigner{
		inner:    inner,
		timeout:  timeout,
		timedOut: make(chan struct{}),
	}
}

func (s *timeoutSigner) Public() crypto.PublicKey { return s.inner.Public() }

func (s *timeoutSigner) Sign(random io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	select {
	case <-s.timedOut:
		return nil, fmt.Errorf("keychain signer is disabled after a previous sign timeout: %w — run 'prldevops tls inspect'; unsigned binary? 'prldevops tls trust'",
			ErrKeychainLocked)
	default:
	}

	type result struct {
		signature []byte
		err       error
	}
	done := make(chan result, 1)

	go func() {
		signature, err := s.inner.Sign(random, digest, opts)
		done <- result{signature: signature, err: err}
	}()

	timer := time.NewTimer(s.timeout)
	defer timer.Stop()

	select {
	case outcome := <-done:
		return outcome.signature, outcome.err
	case <-timer.C:
		s.closeNow.Do(func() { close(s.timedOut) })
		// The blocked SecKeyCreateSignature goroutine cannot be cancelled;
		// failing fast here keeps handshakes alive and stops goroutine
		// pile-up via the sticky flag above.
		return nil, fmt.Errorf("keychain signing did not respond within %s (dialog suppressed, failing fast): binary no longer trusted for this key; run 'prldevops tls trust': %w",
			s.timeout, ErrKeychainLocked)
	}
}
