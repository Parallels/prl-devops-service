package security

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"unicode/utf8"
)

func TestEncryptDecryptAcceptsPKCS1AndPKCS8Keys(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	tests := map[string]*pem.Block{
		"pkcs1": {Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)},
		"pkcs8": {Type: "PRIVATE KEY", Bytes: pkcs8},
	}
	for name, block := range tests {
		t.Run(name, func(t *testing.T) {
			pemKey := string(pem.EncodeToMemory(block))
			encrypted, err := EncryptString(pemKey, "secret")
			if err != nil {
				t.Fatalf("encrypt: %v", err)
			}
			decrypted, err := DecryptString(pemKey, encrypted)
			if err != nil || decrypted != "secret" {
				t.Fatalf("decrypt = %q, %v", decrypted, err)
			}
		})
	}
}

func TestEncryptStringToTextIsUTF8AndReadsLegacy(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))

	text, err := EncryptStringToText(pemKey, "secret")
	if err != nil || !utf8.ValidString(text) {
		t.Fatalf("expected valid utf8 text, err=%v", err)
	}
	if got, err := DecryptStringFromText(pemKey, text); err != nil || got != "secret" {
		t.Fatalf("roundtrip = %q, %v", got, err)
	}

	raw, _ := EncryptString(pemKey, "legacy")
	if got, err := DecryptStringFromText(pemKey, string(raw)); err != nil || got != "legacy" {
		t.Fatalf("legacy = %q, %v", got, err)
	}
}
