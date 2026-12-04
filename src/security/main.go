package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" // #nosec G505 This is not a cryptographic function, it is used to calculate the certificate thumbprint
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"io"
	"os"
	"path/filepath"

	"github.com/Parallels/prl-devops-service/errors"
	cryptorand "github.com/cjlapao/common-go-cryptorand"
)

func GenerateCryptoRandomString(length int) (string, error) {
	if length <= 0 {
		return "", errors.New("length must be greater than 0")
	}

	result, err := cryptorand.GetAlphaNumericRandomString(length)
	if err != nil {
		return "", err
	}

	return result, nil
}

func GenPrivateRsaKey(filename string, size int) error {
	if filename == "" {
		return errors.New("filename is empty")
	}

	if size <= 0 {
		size = 2048
	}

	privKey, err := rsa.GenerateKey(rand.Reader, size)
	if err != nil {
		return err
	}

	privFile, err := os.Create(filepath.Clean(filename))
	if err != nil {
		return err
	}

	pemData := &pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privKey),
	}

	err = pem.Encode(privFile, pemData)
	if err != nil {
		return err
	}

	if err := privFile.Close(); err != nil {
		return err
	}
	return nil
}

// parseRSAPrivateKey accepts both PKCS#1 ("BEGIN RSA PRIVATE KEY") and PKCS#8
// ("BEGIN PRIVATE KEY") encodings. OpenSSL 3+ emits PKCS#8 from `genrsa`.
func parseRSAPrivateKey(der []byte) (*rsa.PrivateKey, error) {
	if key, err := x509.ParsePKCS1PrivateKey(der); err == nil {
		return key, nil
	}

	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}

	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("private key is not an RSA key")
	}

	return key, nil
}

func EncryptString(privateKey string, plaintext string) ([]byte, error) {
	block, _ := pem.Decode([]byte(privateKey))
	if block == nil {
		return nil, errors.New("failed to decode PEM block containing private key")
	}

	priv, err := parseRSAPrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}

	// Generate a new AES key
	aesKey := make([]byte, 32) // 256 bits
	if _, err := io.ReadFull(rand.Reader, aesKey); err != nil {
		return nil, err
	}

	// Encrypt the AES key with the RSA key
	encryptedAesKey, err := rsa.EncryptPKCS1v15(rand.Reader, &priv.PublicKey, aesKey)
	if err != nil {
		return nil, err
	}

	// Use the AES key to encrypt the message
	aesBlock, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}

	cipherText := make([]byte, len(plaintext))
	stream := cipher.NewCFBEncrypter(aesBlock, aesKey[:aesBlock.BlockSize()])
	stream.XORKeyStream(cipherText, []byte(plaintext))

	// Return the concatenation of the RSA-encrypted AES key and the AES-encrypted message
	return append(encryptedAesKey, cipherText...), nil
}

// EncryptStringToText encrypts like EncryptString but returns base64 text. The
// raw ciphertext is binary and is not valid UTF-8, which PostgreSQL rejects in
// text columns (SQLSTATE 22021); SQLite accepted it silently.
func EncryptStringToText(privateKey string, plaintext string) (string, error) {
	encrypted, err := EncryptString(privateKey, plaintext)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(encrypted), nil
}

// DecryptStringFromText decrypts a value written by EncryptStringToText. It
// also accepts the legacy format (raw ciphertext bytes stored as a string) so
// rows written before the base64 change keep working.
func DecryptStringFromText(privateKey string, value string) (string, error) {
	if decoded, err := base64.StdEncoding.DecodeString(value); err == nil && len(decoded) > 256 {
		if plain, err := DecryptString(privateKey, decoded); err == nil {
			return plain, nil
		}
	}
	if len(value) <= 256 {
		return "", errors.New("value is too short to be encrypted data")
	}
	return DecryptString(privateKey, []byte(value))
}

func DecryptString(privateKey string, cipherText []byte) (string, error) {
	block, _ := pem.Decode([]byte(privateKey))
	if block == nil {
		return "", errors.New("failed to decode PEM block containing private key")
	}

	priv, err := parseRSAPrivateKey(block.Bytes)
	if err != nil {
		return "", err
	}

	encryptedAesKey := cipherText[:256]
	cipherText = cipherText[256:]

	aesKey, err := rsa.DecryptPKCS1v15(rand.Reader, priv, encryptedAesKey)
	if err != nil {
		return "", err
	}

	aesBlock, err := aes.NewCipher(aesKey)
	if err != nil {
		return "", err
	}

	plaintext := make([]byte, len(cipherText))
	stream := cipher.NewCFBDecrypter(aesBlock, aesKey[:aesBlock.BlockSize()])
	stream.XORKeyStream(plaintext, cipherText)

	return string(plaintext), nil
}

func Base64Decode(input string) ([]byte, error) {
	decoded, err := base64.StdEncoding.DecodeString(input)
	if err != nil {
		return nil, err
	}
	return decoded, nil
}

func Base64Encode(input []byte) string {
	return base64.StdEncoding.EncodeToString(input)
}

func CalculatePrivateKeyThumbprint(privateKey *rsa.PrivateKey) (string, error) {
	publicKeyDer := x509.MarshalPKCS1PublicKey(&privateKey.PublicKey)
	hash := sha1.Sum(publicKeyDer) // #nosec G401 This is not a cryptographic function, it is used to calculate the certificate thumbprint
	return hex.EncodeToString(hash[:]), nil
}

// LooksLikeCiphertext reports whether a stored value has the shape EncryptStringToText produces: base64 of
// at least one RSA block (256 bytes for a 2048-bit key). It tells a stored ciphertext from a clear-text
// value written before encryption existed. It says nothing about which key sealed it.
func LooksLikeCiphertext(value string) bool {
	decoded, err := base64.StdEncoding.DecodeString(value)
	return err == nil && len(decoded) >= 256
}

// GenPrivateRsaKeyPEM returns a new RSA private key PEM in memory, for callers that must control how and
// with which permissions it reaches the disk.
func GenPrivateRsaKeyPEM(size int) (string, error) {
	if size <= 0 {
		size = 2048
	}
	privKey, err := rsa.GenerateKey(rand.Reader, size)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privKey),
	})), nil
}
