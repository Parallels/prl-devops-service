package config

// Cohesive getter group moved from main.go (pure move, no behaviour
// change) - see .ai-agents/features/417-gorm-database-layer/420-database-configuration/plan.md D-6

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/common"
	"github.com/Parallels/prl-devops-service/constants"

	"github.com/cjlapao/common-go/security"
)

func (c *Config) ApiPort() string {
	port := c.GetKey(constants.API_PORT_ENV_VAR)

	if port == "" {
		port = constants.DEFAULT_API_PORT
	}

	return port
}

func (c *Config) ApiPrefix() string {
	apiPrefix := c.GetKey(constants.API_PREFIX_ENV_VAR)
	if apiPrefix == "" {
		apiPrefix = constants.DEFAULT_API_PREFIX
	}

	return apiPrefix
}

func (c *Config) IsCorsEnabled() bool {
	// Module takes precedence; fall back to the direct env var for backward
	// compatibility with plists that set ENABLE_CORS=true directly.
	return c.IsModuleEnabled(constants.CORS_MODE) || c.GetBoolKey(constants.ENABLE_CORS_ENV_VAR)
}

func (c *Config) TlsCertificate() string {
	tlsCertificate := c.GetKey(constants.TLS_CERTIFICATE_ENV_VAR)
	decoded, err := security.DecodeBase64String(tlsCertificate)
	if err != nil {
		common.Logger.Error("Error decoding TLS Private Key: %v", err.Error())
		return ""
	}
	tlsCertificate = string(decoded)
	return tlsCertificate
}

func (c *Config) TlsPrivateKey() string {
	tlsPrivateKey := c.GetKey(constants.TLS_PRIVATE_KEY_ENV_VAR)
	decoded, err := security.DecodeBase64String(tlsPrivateKey)
	if err != nil {
		common.Logger.Error("Error decoding TLS Private Key: %v", err.Error())
		return ""
	}

	tlsPrivateKey = string(decoded)
	return tlsPrivateKey
}

func (c *Config) TlsPort() string {
	tlsPort := c.GetKey(constants.TLS_PORT_ENV_VAR)
	if tlsPort == "" {
		tlsPort = constants.DEFAULT_API_TLS_PORT
	}

	return tlsPort
}

// TlsCertificateSource returns the configured certificate source:
// "env" (base64 TLS_CERTIFICATE/TLS_PRIVATE_KEY, the historical default),
// "file" (PEM paths) or "keychain" (macOS only). An unset value keeps the
// historical behaviour: existing installs are unchanged.
func (c *Config) TlsCertificateSource() string {
	source := strings.ToLower(strings.TrimSpace(c.GetKey(constants.TLS_CERTIFICATE_SOURCE_ENV_VAR)))
	if source == "" {
		return "env"
	}

	return source
}

// TlsCertificateFile returns the PEM certificate path for the "file" source.
// It should point at the full chain (leaf first, intermediates after), e.g.
// certbot's live/<name>/fullchain.pem.
func (c *Config) TlsCertificateFile() string {
	return c.GetKey(constants.TLS_CERTIFICATE_FILE_ENV_VAR)
}

// TlsPrivateKeyFile returns the PEM private key path for the "file" source.
func (c *Config) TlsPrivateKeyFile() string {
	return c.GetKey(constants.TLS_PRIVATE_KEY_FILE_ENV_VAR)
}

// TlsCertReloadInterval is how often the certificate source is re-checked
// (timer plus a stat/SHA-256 poll of the PEM files). Defaults to 60 seconds.
func (c *Config) TlsCertReloadInterval() time.Duration {
	seconds := c.GetIntKey(constants.TLS_CERT_RELOAD_INTERVAL_ENV_VAR)
	if seconds <= 0 {
		seconds = constants.DEFAULT_TLS_CERT_RELOAD_INTERVAL_SECONDS
	}

	return time.Duration(seconds) * time.Second
}

// DefaultKeychainSystemPath is what TLS_KEYCHAIN=system (or unset) resolves
// to: the System keychain, where a LaunchDaemon has access to identities
// trusted for its binary (plan section 7, S1d).
const DefaultKeychainSystemPath = "/Library/Keychains/System.keychain"

// TlsKeychain resolves TLS_KEYCHAIN: "system" or empty means the System
// keychain; any other value is an explicit keychain file path.
func (c *Config) TlsKeychain() string {
	value := strings.TrimSpace(c.GetKey(constants.TLS_KEYCHAIN_ENV_VAR))
	if value == "" || strings.EqualFold(value, "system") {
		return DefaultKeychainSystemPath
	}

	return value
}

// TlsKeychainIdentityLabel is the certificate CN to select (primary filter;
// direct label lookups proved unreliable in S1, so the provider lists all
// identities and filters in Go).
func (c *Config) TlsKeychainIdentityLabel() string {
	return strings.TrimSpace(c.GetKey(constants.TLS_KEYCHAIN_IDENTITY_LABEL_ENV_VAR))
}

// TlsKeychainIdentitySHA1 is the leaf certificate SHA-1 fingerprint (hex),
// the filter that survives renames and renewals with the same key.
func (c *Config) TlsKeychainIdentitySHA1() string {
	return strings.ToLower(strings.TrimSpace(c.GetKey(constants.TLS_KEYCHAIN_IDENTITY_SHA1_ENV_VAR)))
}

// TlsKeychainIssuerCN restricts selection to identities issued by this CA
// (optional extra filter, e.g. an internal SCEP CA).
func (c *Config) TlsKeychainIssuerCN() string {
	return strings.TrimSpace(c.GetKey(constants.TLS_KEYCHAIN_ISSUER_CN_ENV_VAR))
}

// TlsEnabled reports whether the HTTPS listener should start. TLS_ENABLED
// must be true for every source; the second condition depends on the
// source: env needs the base64 values, file needs both paths, keychain is
// validated by ValidateTlsConfiguration (platform, identity filters).
func (c *Config) TlsEnabled() bool {
	TLSEnabled := c.GetKey(constants.TLS_ENABLED_ENV_VAR)
	if TLSEnabled == "" || TLSEnabled == "false" {
		return false
	}

	switch c.TlsCertificateSource() {
	case "file":
		return c.TlsCertificateFile() != "" && c.TlsPrivateKeyFile() != ""
	case "keychain":
		// The service runs as a root LaunchDaemon on macOS; this is the
		// intended production path. Platform and filter validation happens
		// in ValidateTlsConfiguration / at provider load.
		return true
	}

	if c.TlsCertificate() == "" || c.TlsPrivateKey() == "" {
		return false
	}
	return true
}

// ValidateTlsConfiguration performs comprehensive validation of TLS
// configuration for the configured source, at startup and before it can
// affect the listener.
// Returns (isValid bool, errorMessage string)
func (c *Config) ValidateTlsConfiguration() (bool, string) {
	source := c.TlsCertificateSource()
	switch source {
	case "env", "file", "keychain":
	default:
		return false, fmt.Sprintf("unknown TLS_CERTIFICATE_SOURCE '%s' (expected env, file or keychain)", source)
	}

	if !c.TlsEnabled() {
		return false, "TLS is not enabled or the certificate source is not fully configured"
	}

	switch source {
	case "file":
		return validateTlsFiles(c.TlsCertificateFile(), c.TlsPrivateKeyFile())
	case "keychain":
		// Fail at startup validation with an explicit message, never at the
		// first handshake: the Keychain signer only exists on macOS.
		if runtime.GOOS != "darwin" {
			return false, fmt.Sprintf("TLS_CERTIFICATE_SOURCE=keychain is only supported on macOS (running %s)", runtime.GOOS)
		}
		// An unfiltered identity search is ambiguous by design: require at
		// least one selector (S1: listing + filtering, never label lookup).
		if c.TlsKeychainIdentityLabel() == "" && c.TlsKeychainIdentitySHA1() == "" && c.TlsKeychainIssuerCN() == "" {
			return false, "TLS_CERTIFICATE_SOURCE=keychain requires at least one identity filter: " +
				constants.TLS_KEYCHAIN_IDENTITY_LABEL_ENV_VAR + ", " +
				constants.TLS_KEYCHAIN_IDENTITY_SHA1_ENV_VAR + " or " +
				constants.TLS_KEYCHAIN_ISSUER_CN_ENV_VAR
		}
		return true, ""
	}

	cert := c.TlsCertificate()
	key := c.TlsPrivateKey()

	// Validate certificate and key can form a valid keypair
	_, err := tls.X509KeyPair([]byte(cert), []byte(key))
	if err != nil {
		return false, fmt.Sprintf("Invalid TLS certificate/key pair: %v", err)
	}

	return validateTlsPairValidity([]byte(cert))
}

// validateTlsFiles checks the file source: both paths set, both readable,
// forming a valid keypair with a valid time window.
func validateTlsFiles(certPath string, keyPath string) (bool, string) {
	if certPath == "" || keyPath == "" {
		return false, "TLS source 'file' requires both TLS_CERTIFICATE_FILE and TLS_PRIVATE_KEY_FILE"
	}

	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return false, fmt.Sprintf("TLS_CERTIFICATE_FILE %s: %v", certPath, err)
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return false, fmt.Sprintf("TLS_PRIVATE_KEY_FILE %s: %v", keyPath, err)
	}

	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return false, fmt.Sprintf("Invalid TLS certificate/key pair (%s + %s): %v", certPath, keyPath, err)
	}

	return validateTlsPairValidity(certPEM)
}

// validateTlsPairValidity parses the leaf from a PEM certificate and checks
// the validity window, warning when expiry is near.
func validateTlsPairValidity(certPEM []byte) (bool, string) {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return false, "Failed to parse certificate PEM"
	}

	certObj, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false, fmt.Sprintf("Failed to parse certificate: %v", err)
	}

	// Check if certificate is expired or not yet valid
	now := time.Now()
	if now.Before(certObj.NotBefore) {
		return false, fmt.Sprintf("Certificate not yet valid (valid from: %v)", certObj.NotBefore)
	}
	if now.After(certObj.NotAfter) {
		return false, fmt.Sprintf("Certificate expired on: %v", certObj.NotAfter)
	}

	// Warn if certificate expires soon (30 days)
	daysUntilExpiry := certObj.NotAfter.Sub(now).Hours() / 24
	if daysUntilExpiry < 30 {
		common.Logger.Warn("TLS certificate expires in %.0f days", daysUntilExpiry)
	}

	return true, ""
}

// ShouldDisableHttpWhenTls checks if HTTP should be disabled when TLS is enabled
func (c *Config) ShouldDisableHttpWhenTls() bool {
	// Check environment variable (default: false for backward compatibility)
	disableHttp := c.GetBoolKey(constants.DISABLE_HTTP_WHEN_TLS_ENV_VAR)
	if !disableHttp {
		return false
	}

	// Only disable HTTP if TLS is properly validated
	isValid, errMsg := c.ValidateTlsConfiguration()
	if !isValid {
		common.Logger.Warn("⚠ DISABLE_HTTP_WHEN_TLS ignored: %s", errMsg)
		common.Logger.Warn("⚠ Falling back to dual-protocol mode (HTTP + HTTPS)")
		return false
	}

	return true
}

func (c *Config) Localhost() string {
	schema := "http"
	host := "localhost"
	port := c.ApiPort()
	if c.TlsEnabled() {
		schema = "https"
		port = c.TlsPort()
	}

	return schema + "://" + host + ":" + port
}

func (c *Config) DisableTlsValidation() bool {
	val := c.GetBoolKey(constants.TLS_DISABLE_VALIDATION_ENV_VAR)

	return val
}

func (c *Config) IsReverseProxyEnable() bool {
	envVar := c.GetKey(constants.DISABLE_REVERSE_PROXY_ENV_VAR)
	if envVar == "true" || envVar == "1" {
		return false
	}

	return true
}

func (c *Config) IsReverseProxyEnabled() bool {
	return c.IsModuleEnabled(constants.REVERSE_PROXY_MODE)
}

func (c *Config) ReverseProxyHost() string {
	host := c.GetKey(constants.REVERSE_PROXY_HOST_ENV_VAR)
	if host == "" {
		host = constants.DEFAULT_REVERSE_PROXY_HOST
	}

	return host
}

func (c *Config) ReverseProxyPort() string {
	port := c.GetKey(constants.REVERSE_PROXY_PORT_ENV_VAR)
	if port == "" {
		port = constants.DEFAULT_REVERSE_PROXY_PORT
	}

	return port
}

func (c *Config) GetReverseProxyConfig() *ReverseProxyConfig {
	return c.current().ReverseProxy
}
