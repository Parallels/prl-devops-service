// Package tlsprovider loads TLS server certificates from pluggable sources
// (base64 config/env values, PEM files, and — on macOS — the Keychain) and
// serves them through an atomically swappable holder so a renewed
// certificate is picked up by new handshakes without a restart.
//
// The handshake path (GetCertificate) never takes a lock: it reads an
// atomic.Pointer, so a reload swaps in either the complete old or the
// complete new certificate, never a mix.
package tlsprovider

import (
	"crypto/tls"
	"errors"
	"sync/atomic"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
)

// Certificate sources (values of TLS_CERTIFICATE_SOURCE).
const (
	SourceEnv      = "env"
	SourceFile     = "file"
	SourceKeychain = "keychain"
)

// Errors returned by providers. They are surfaced to admins through logs,
// the TLS status endpoint and `prldevops tls inspect`, so their text must be
// actionable.
var (
	// ErrUnsupportedPlatform is returned when a source is not available on
	// the running OS (e.g. keychain on linux/windows).
	ErrUnsupportedPlatform = errors.New("certificate source not supported on this platform")
	// ErrBuiltWithoutKeychain is returned on darwin when the binary was
	// built with CGO_ENABLED=0, so the Security.framework signer is absent.
	ErrBuiltWithoutKeychain = errors.New("keychain certificate source requires a CGO_ENABLED=1 build")
)

// CertInfo is the non-secret description of the certificate currently served.
// It never contains key material and is safe to expose on the status endpoint.
type CertInfo struct {
	Subject   string    `json:"subject"`
	Issuer    string    `json:"issuer"`
	Serial    string    `json:"serial"`
	NotBefore time.Time `json:"not_before"`
	NotAfter  time.Time `json:"not_after"`
	Source    string    `json:"source"`
}

// CertificateProvider loads a certificate (with its private key, which for
// the keychain source never leaves the Keychain) from one concrete source.
// Implementations must be safe to call repeatedly; each Reload re-loads.
type CertificateProvider interface {
	// Name is the source name: "env", "file" or "keychain".
	Name() string
	// Load reads the certificate from the source. A nil result with a nil
	// error must not happen; on any failure the previous certificate keeps
	// serving.
	Load(ctx basecontext.ApiContext) (*tls.Certificate, CertInfo, error)
}

// ConfigValueFunc resolves one configuration value at call time. The
// provider calls it on every Load so a reloaded config file is picked up
// without rebuilding the provider.
type ConfigValueFunc func() string

// ProviderConfig carries everything the factory needs, as lazily resolved
// accessors, so tlsprovider never imports the config package (restapi wires
// it, never the reverse).
type ProviderConfig struct {
	Source          string
	EnvCertificate  ConfigValueFunc
	EnvPrivateKey   ConfigValueFunc
	CertificateFile ConfigValueFunc
	PrivateKeyFile  ConfigValueFunc
	// Keychain settings (macOS only; used by the keychain provider).
	KeychainPath     ConfigValueFunc
	KeychainLabel    ConfigValueFunc
	KeychainSHA1     ConfigValueFunc
	KeychainIssuerCN ConfigValueFunc
}

// New builds the provider for the configured source. Unknown sources and
// `keychain` on an unsupported platform are returned as errors; callers must
// surface them at startup validation, never fall back silently.
func New(cfg ProviderConfig) (CertificateProvider, error) {
	switch cfg.Source {
	case SourceEnv, "":
		return NewEnvProvider(cfg.EnvCertificate, cfg.EnvPrivateKey), nil
	case SourceFile:
		return NewFileProvider(cfg.CertificateFile, cfg.PrivateKeyFile), nil
	case SourceKeychain:
		return newKeychainProvider(cfg)
	default:
		return nil, errors.New("unknown TLS_CERTIFICATE_SOURCE '" + cfg.Source + "' (expected env, file or keychain)")
	}
}

// Holder stores the live certificate behind an atomic.Pointer so
// tls.Config.GetCertificate can serve it without locks. A swap publishes a
// complete certificate in one store: a handshake sees either the full old or
// the full new one.
type Holder struct {
	current atomic.Pointer[tls.Certificate]
	info    atomic.Pointer[CertInfo]
}

// NewHolder returns a holder pre-loaded with the first certificate.
func NewHolder(cert *tls.Certificate, info CertInfo) *Holder {
	h := &Holder{}
	h.current.Store(cert)
	h.info.Store(&info)
	return h
}

// GetCertificate is the tls.Config.GetCertificate callback. It never locks
// and never blocks.
func (h *Holder) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	cert := h.current.Load()
	if cert == nil {
		return nil, errors.New("no TLS certificate loaded")
	}
	return cert, nil
}

// Swap atomically replaces the served certificate.
func (h *Holder) Swap(cert *tls.Certificate, info CertInfo) {
	h.current.Store(cert)
	h.info.Store(&info)
}

// Current returns the certificate being served (may be nil before the first
// successful load).
func (h *Holder) Current() *tls.Certificate {
	return h.current.Load()
}

// Info returns the description of the certificate being served, or nil.
func (h *Holder) Info() *CertInfo {
	return h.info.Load()
}
