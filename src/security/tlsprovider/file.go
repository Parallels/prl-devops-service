package tlsprovider

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/user"

	"github.com/Parallels/prl-devops-service/basecontext"
)

// FileProvider serves the certificate from PEM file paths
// (TLS_CERTIFICATE_FILE / TLS_PRIVATE_KEY_FILE). It is aimed at
// Let's Encrypt/certbot, cert-manager and Kubernetes secret mounts: the
// paths are re-stat'ed and re-read on every Load, and symlinks are followed
// (certbot's live/ -> archive/ and the Kubernetes ..data mount are swapped
// atomically on renewal).
type FileProvider struct {
	certificateFile ConfigValueFunc
	privateKeyFile  ConfigValueFunc
}

// NewFileProvider builds the PEM-path provider. Both accessors must resolve
// to a path; they are required together.
func NewFileProvider(certificateFile, privateKeyFile ConfigValueFunc) *FileProvider {
	return &FileProvider{certificateFile: certificateFile, privateKeyFile: privateKeyFile}
}

func (p *FileProvider) Name() string { return SourceFile }

func (p *FileProvider) Load(ctx basecontext.ApiContext) (*tls.Certificate, CertInfo, error) {
	certPath := ""
	keyPath := ""
	if p.certificateFile != nil {
		certPath = p.certificateFile()
	}
	if p.privateKeyFile != nil {
		keyPath = p.privateKeyFile()
	}

	if certPath == "" || keyPath == "" {
		return nil, CertInfo{}, errors.New("TLS source 'file' requires both TLS_CERTIFICATE_FILE and TLS_PRIVATE_KEY_FILE to be set")
	}

	// os.Stat/ReadFile follow symlinks (never Lstat): that is exactly what
	// certbot live/ and the Kubernetes ..data swap rely on.
	certPEM, err := readPEMFile(certPath)
	if err != nil {
		return nil, CertInfo{}, fmt.Errorf("TLS_CERTIFICATE_FILE: %w", err)
	}
	keyPEM, err := readPEMFile(keyPath)
	if err != nil {
		return nil, CertInfo{}, fmt.Errorf("TLS_PRIVATE_KEY_FILE: %w", err)
	}

	if err := rejectEncryptedKey(keyPEM, keyPath); err != nil {
		return nil, CertInfo{}, err
	}

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, CertInfo{}, fmt.Errorf("invalid TLS certificate/key pair (%s + %s): %w", certPath, keyPath, err)
	}

	info, err := certInfoFromCertificate(&cert, SourceFile)
	if err != nil {
		return nil, CertInfo{}, err
	}

	return &cert, info, nil
}

// readPEMFile reads a PEM file, rejecting missing, empty and non-regular
// files, and naming the file plus the running user on permission errors so
// the admin knows what to fix (certbot keys are 0600 root).
func readPEMFile(path string) ([]byte, error) {
	stat, err := os.Stat(path)
	if err != nil {
		if os.IsPermission(err) {
			return nil, permissionError(path, err)
		}
		return nil, err
	}
	if !stat.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if stat.Size() == 0 {
		return nil, fmt.Errorf("%s is empty", path)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsPermission(err) {
			return nil, permissionError(path, err)
		}
		return nil, err
	}
	if len(content) == 0 {
		return nil, fmt.Errorf("%s is empty", path)
	}

	return content, nil
}

func permissionError(path string, cause error) error {
	name := "unknown"
	if current, err := user.Current(); err == nil && current.Username != "" {
		name = current.Username
	}
	return fmt.Errorf("permission denied reading %s (the service runs as %s): %w", path, name, cause)
}

// rejectEncryptedKey fails fast on passphrase-protected keys. The service
// never holds a passphrase (decision D9), so an encrypted PEM is a clear
// configuration error, not a prompt.
func rejectEncryptedKey(keyPEM []byte, path string) error {
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return fmt.Errorf("%s does not contain a PEM block", path)
	}
	if block.Type == "ENCRYPTED" ||
		block.Headers["Proc-Type"] == "4,ENCRYPTED" ||
		block.Headers["DEK-Info"] != "" {
		return fmt.Errorf("%s is passphrase-protected; encrypted private keys are not supported: decrypt the key or use the macOS Keychain source", path)
	}
	return nil
}

// certInfoFromCertificate builds the non-secret description served on the
// status endpoint from the leaf certificate.
func certInfoFromCertificate(cert *tls.Certificate, source string) (CertInfo, error) {
	leaf, err := leafCertificate(cert)
	if err != nil {
		return CertInfo{}, err
	}

	return CertInfo{
		Subject:   leaf.Subject.CommonName,
		Issuer:    leaf.Issuer.CommonName,
		Serial:    leaf.SerialNumber.String(),
		NotBefore: leaf.NotBefore,
		NotAfter:  leaf.NotAfter,
		Source:    source,
	}, nil
}

// leafCertificate returns the parsed leaf, filling cert.Leaf when needed.
func leafCertificate(cert *tls.Certificate) (*x509.Certificate, error) {
	if cert == nil {
		return nil, errors.New("certificate is nil")
	}
	if cert.Leaf != nil {
		return cert.Leaf, nil
	}
	if len(cert.Certificate) == 0 {
		return nil, errors.New("certificate has no DER data")
	}

	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("cannot parse leaf certificate: %w", err)
	}
	cert.Leaf = leaf

	return leaf, nil
}
