package models

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
)

// Catalog manifest providers (catalog_manifests.provider) carry the credentials of a remote storage: a
// password, an API key and, for the cloud providers, the real secrets inside Meta (an S3 secret key, a SAS
// token). All of them are sealed together in ONE envelope per provider, because every catalog request scans
// every manifest and one RSA operation per manifest is what that can afford. The stored JSON keeps type, host,
// port, user and the non-secret Meta readable and adds:
//
//	"sealed": "enc:v1:<ciphertext of {"password":..,"api_key":..,"meta":{secret entries}}>"
//
// A row written before sealing existed has the secrets in clear and no "sealed" member; it still reads, and
// the startup backfill rewrites it.

const providerSealedMember = "sealed"

// secretMetaKeyParts mark a Meta entry whose value is a credential. It is the same rule
// catalog/models.isSecretMetaKey uses to mask them in logs (a test keeps the two identical), so what is hidden
// in a log line is exactly what is encrypted at rest.
var secretMetaKeyParts = []string{"key", "secret", "password", "token", "credential", "signature", "sas"}

// IsSecretMetaKey reports whether a provider Meta entry holds a credential.
func IsSecretMetaKey(key string) bool {
	normalized := strings.ToLower(key)
	for _, part := range secretMetaKeyParts {
		if strings.Contains(normalized, part) {
			return true
		}
	}
	return false
}

type providerSecrets struct {
	Password string            `json:"password,omitempty"`
	ApiKey   string            `json:"api_key,omitempty"`
	Meta     map[string]string `json:"meta,omitempty"`
}

func (s providerSecrets) empty() bool { return s.Password == "" && s.ApiKey == "" && len(s.Meta) == 0 }

// Value implements driver.Valuer: the provider as JSON with every secret moved into the sealed envelope.
// A provider with no secret, or a node with no key, is stored as plain JSON.
func (m CatalogManifestProvider) Value() (driver.Value, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	doc := map[string]interface{}{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}

	if currentSecretKey() == "" {
		return string(raw), nil // no ENCRYPTION_PRIVATE_KEY: stored unencrypted, as before
	}

	secrets := providerSecrets{Password: m.Password, ApiKey: m.ApiKey}
	delete(doc, "password")
	delete(doc, "api_key")
	if meta, ok := doc["meta"].(map[string]interface{}); ok {
		for k, v := range meta {
			if val, isStr := v.(string); isStr && val != "" && IsSecretMetaKey(k) {
				if secrets.Meta == nil {
					secrets.Meta = map[string]string{}
				}
				secrets.Meta[k] = val
				delete(meta, k)
			}
		}
	}

	if !secrets.empty() {
		blob, err := json.Marshal(secrets)
		if err != nil {
			return nil, err
		}
		sealed, err := sealSecret(string(blob))
		if err != nil {
			return nil, err
		}
		doc[providerSealedMember] = sealed
	}

	out, err := json.Marshal(doc)
	return string(out), err
}

// Scan implements sql.Scanner: opens the envelope back into the struct. Legacy clear-text rows pass through.
func (m *CatalogManifestProvider) Scan(src interface{}) error {
	*m = CatalogManifestProvider{}
	var raw []byte
	switch s := src.(type) {
	case nil:
		return nil
	case []byte:
		raw = s
	case string:
		raw = []byte(s)
	default:
		return fmt.Errorf("unsupported column type %T", src)
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}

	doc := map[string]interface{}{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	sealed, _ := doc[providerSealedMember].(string)
	delete(doc, providerSealedMember)
	rest, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(rest, m); err != nil {
		return err
	}
	if sealed == "" {
		return nil
	}

	blob, err := openSecret(sealed)
	if err != nil {
		return err
	}
	var secrets providerSecrets
	if err := json.Unmarshal([]byte(blob), &secrets); err != nil {
		return ErrSecretUnreadable
	}
	m.Password = secrets.Password
	m.ApiKey = secrets.ApiKey
	if len(secrets.Meta) > 0 {
		if m.Meta == nil {
			m.Meta = map[string]string{}
		}
		for k, v := range secrets.Meta {
			m.Meta[k] = v
		}
	}
	return nil
}

// ProviderHasPlaintextSecret reports whether a stored provider column still holds a credential in clear:
// a password, an API key or a secret-named Meta entry outside the sealed envelope. For the startup backfill.
func ProviderHasPlaintextSecret(stored string) bool {
	doc := map[string]interface{}{}
	if err := json.Unmarshal([]byte(stored), &doc); err != nil {
		return false
	}
	if s, _ := doc["password"].(string); s != "" {
		return true
	}
	if s, _ := doc["api_key"].(string); s != "" {
		return true
	}
	if meta, ok := doc["meta"].(map[string]interface{}); ok {
		for k, v := range meta {
			if s, isStr := v.(string); isStr && s != "" && IsSecretMetaKey(k) {
				return true
			}
		}
	}
	return false
}
