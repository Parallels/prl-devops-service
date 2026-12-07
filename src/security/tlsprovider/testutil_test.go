package tlsprovider

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

// testCertificate generates a throwaway self-signed certificate at runtime.
// No key material is ever committed as a fixture (org rule).

type testCertOptions struct {
	CommonName string
	NotBefore  time.Time
	NotAfter   time.Time
	ECDSA      bool
	Serial     int64
}

func generateTestCertificate(t *testing.T, opts testCertOptions) tls.Certificate {
	t.Helper()

	if opts.CommonName == "" {
		opts.CommonName = "tlsprovider-test"
	}
	if opts.NotBefore.IsZero() {
		opts.NotBefore = time.Now().Add(-time.Hour)
	}
	if opts.NotAfter.IsZero() {
		opts.NotAfter = time.Now().Add(24 * time.Hour)
	}
	if opts.Serial == 0 {
		opts.Serial = time.Now().UnixNano()
	}

	var (
		key any
		err error
	)
	if opts.ECDSA {
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	} else {
		key, err = rsa.GenerateKey(rand.Reader, 2048)
	}
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(opts.Serial),
		Subject:      pkix.Name{CommonName: opts.CommonName},
		Issuer:       pkix.Name{CommonName: "tlsprovider-test-issuer"},
		NotBefore:    opts.NotBefore,
		NotAfter:     opts.NotAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
	}

	var der []byte
	switch k := key.(type) {
	case *rsa.PrivateKey:
		der, err = x509.CreateCertificate(rand.Reader, template, template, &k.PublicKey, k)
	case *ecdsa.PrivateKey:
		der, err = x509.CreateCertificate(rand.Reader, template, template, &k.PublicKey, k)
	}
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}

	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}

	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  key,
		Leaf:        leaf,
	}
}

func certificateToPEM(t *testing.T, cert tls.Certificate) (string, string) {
	t.Helper()

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})

	var (
		keyDER []byte
		err    error
	)
	switch key := cert.PrivateKey.(type) {
	case *rsa.PrivateKey:
		keyDER, err = x509.MarshalPKCS8PrivateKey(key)
	case *ecdsa.PrivateKey:
		keyDER, err = x509.MarshalPKCS8PrivateKey(key)
	default:
		t.Fatalf("unexpected key type %T", cert.PrivateKey)
	}
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	return string(certPEM), string(keyPEM)
}
