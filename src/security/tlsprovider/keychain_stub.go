//go:build !(darwin && cgo)

// Every non-(darwin && cgo) build gets this stub: TLS_CERTIFICATE_SOURCE=
// keychain fails loudly at startup validation with a clear message, never a
// silent fallback (decision D6/O2). The distinction between "wrong OS" and
// "right OS, built without cgo" matters to the operator reading the log.

package tlsprovider

import (
	"crypto/tls"
	"fmt"
	"runtime"

	"github.com/Parallels/prl-devops-service/basecontext"
)

type keychainStub struct{}

func newKeychainProvider(cfg ProviderConfig) (CertificateProvider, error) {
	if runtime.GOOS == "darwin" {
		return nil, fmt.Errorf("%w: TLS_CERTIFICATE_SOURCE=keychain needs a CGO_ENABLED=1 build of the darwin binary",
			ErrBuiltWithoutKeychain)
	}

	return nil, fmt.Errorf("%w: TLS_CERTIFICATE_SOURCE=keychain is only supported on macOS (running %s)",
		ErrUnsupportedPlatform, runtime.GOOS)
}

func (k *keychainStub) Name() string { return SourceKeychain }

func (k *keychainStub) Load(ctx basecontext.ApiContext) (*tls.Certificate, CertInfo, error) {
	return nil, CertInfo{}, ErrUnsupportedPlatform
}

func inspectKeychain(keychainPath string) ([]KeychainIdentityInfo, error) {
	if runtime.GOOS == "darwin" {
		return nil, fmt.Errorf("%w: rebuild with CGO_ENABLED=1 to inspect the keychain", ErrBuiltWithoutKeychain)
	}

	return nil, fmt.Errorf("%w: keychain inspection requires macOS (running %s)", ErrUnsupportedPlatform, runtime.GOOS)
}

func testSignKeychain(keychainPath string, filter KeychainFilter) error {
	if runtime.GOOS == "darwin" {
		return fmt.Errorf("%w: rebuild with CGO_ENABLED=1 to test keychain signing", ErrBuiltWithoutKeychain)
	}

	return fmt.Errorf("%w: keychain signing requires macOS (running %s)", ErrUnsupportedPlatform, runtime.GOOS)
}
