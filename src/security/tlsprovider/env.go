package tlsprovider

import (
	"crypto/tls"
	"errors"
	"fmt"

	"github.com/Parallels/prl-devops-service/basecontext"
)

// EnvProvider serves the certificate from base64 configuration values
// (TLS_CERTIFICATE / TLS_PRIVATE_KEY), the historical behaviour. The values
// are re-resolved on every Load so a reloaded config file is picked up.
type EnvProvider struct {
	certificate ConfigValueFunc
	privateKey  ConfigValueFunc
}

// NewEnvProvider builds the base64/env provider. The accessors return the
// already-decoded PEM text (config.TlsCertificate/TlsPrivateKey decode the
// base64).
func NewEnvProvider(certificate, privateKey ConfigValueFunc) *EnvProvider {
	return &EnvProvider{certificate: certificate, privateKey: privateKey}
}

func (p *EnvProvider) Name() string { return SourceEnv }

func (p *EnvProvider) Load(ctx basecontext.ApiContext) (*tls.Certificate, CertInfo, error) {
	certPEM := ""
	keyPEM := ""
	if p.certificate != nil {
		certPEM = p.certificate()
	}
	if p.privateKey != nil {
		keyPEM = p.privateKey()
	}

	if certPEM == "" || keyPEM == "" {
		return nil, CertInfo{}, errors.New("TLS source 'env' requires both TLS_CERTIFICATE and TLS_PRIVATE_KEY to be set (base64 PEM)")
	}

	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		// Never include key material in the error; X509KeyPair errors do not,
		// but bound the message defensively.
		return nil, CertInfo{}, fmt.Errorf("invalid TLS_CERTIFICATE/TLS_PRIVATE_KEY pair: %w", err)
	}

	info, err := certInfoFromCertificate(&cert, SourceEnv)
	if err != nil {
		return nil, CertInfo{}, err
	}

	return &cert, info, nil
}
