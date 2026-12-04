package models

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Parallels/prl-devops-service/security"
)

// Field-level encryption for credentials that live inside JSON columns
// (orchestrator_hosts.authentication, reverse_proxy_hosts.tls).
//
// Only the secret sub-fields are sealed; the rest of the JSON stays readable so an operator can still
// inspect a row. A sealed value is "enc:v1:" + the base64 text produced by security.EncryptStringToText,
// so a stored value can always tell a ciphertext from a legacy plaintext one.
//
// In memory the structs always hold plaintext: Scan opens, Value seals. That keeps every consumer
// (orchestrator calls to a host, the reverse proxy) unchanged. Without ENCRYPTION_PRIVATE_KEY nothing is
// sealed and values are stored in clear text, exactly as earlier versions did.

const sealedSecretPrefix = "enc:v1:"

// ErrSecretUnreadable is returned when a stored sealed value cannot be opened, typically because the
// node is running with a different ENCRYPTION_PRIVATE_KEY than the one that wrote it. Reads fail loudly
// rather than returning an empty credential that a later update would write back over the ciphertext.
var ErrSecretUnreadable = errors.New("stored credential cannot be decrypted: check that ENCRYPTION_PRIVATE_KEY is the key that was used to store it")

var secretKey atomic.Value // string

// SetSecretKey installs the (decoded) private key used to seal and open secrets. The database
// connection setup calls it from the application config; empty disables sealing: credentials are then stored
// as they always were (clear text), so a node that never configured a key keeps working through an upgrade.
func SetSecretKey(key string) { secretKey.Store(key) }

func currentSecretKey() string {
	if v, ok := secretKey.Load().(string); ok {
		return v
	}
	return ""
}

// openCache avoids an RSA private-key operation per field on every read of a host list.
// It is keyed by ciphertext, so it is naturally invalidated when a credential changes.
var (
	openCacheMu sync.Mutex
	openCache   = map[string]string{}
)

// Whole-table scans (every catalog request reads every manifest) make this a hot path: size it for a large
// catalog so a warm node never repeats an RSA operation. Entries are one per stored envelope.
const openCacheMax = 32768

// FlushSecretCache forgets every decrypted value held in memory. A node calls it when its key changes; tests
// use it to measure a cold read.
func FlushSecretCache() {
	openCacheMu.Lock()
	openCache = map[string]string{}
	openCacheMu.Unlock()
}

func sealSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	key := currentSecretKey()
	if key == "" {
		return plain, nil // no ENCRYPTION_PRIVATE_KEY: stored unencrypted, as before
	}
	text, err := security.EncryptStringToText(key, plain)
	if err != nil {
		return "", fmt.Errorf("encrypting credential: %w", err)
	}
	return sealedSecretPrefix + text, nil
}

func openSecret(stored string) (string, error) {
	if !strings.HasPrefix(stored, sealedSecretPrefix) {
		return stored, nil // legacy plaintext, sealed by the startup backfill
	}
	openCacheMu.Lock()
	if v, ok := openCache[stored]; ok {
		openCacheMu.Unlock()
		return v, nil
	}
	openCacheMu.Unlock()

	key := currentSecretKey()
	if key == "" {
		return "", ErrSecretUnreadable
	}
	plain, err := security.DecryptStringFromText(key, strings.TrimPrefix(stored, sealedSecretPrefix))
	if err != nil {
		return "", ErrSecretUnreadable
	}
	openCacheMu.Lock()
	if len(openCache) >= openCacheMax {
		openCache = map[string]string{}
	}
	openCache[stored] = plain
	openCacheMu.Unlock()
	return plain, nil
}

// IsSealedSecret reports whether a stored value carries the envelope.
func IsSealedSecret(stored string) bool { return strings.HasPrefix(stored, sealedSecretPrefix) }

// sealedJSON marshals v and seals the named string fields of the resulting object.
func sealedJSON(v interface{}, secretFields ...string) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	m := map[string]interface{}{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", err
	}
	for _, f := range secretFields {
		s, ok := m[f].(string)
		if !ok || s == "" {
			continue
		}
		sealed, err := sealSecret(s)
		if err != nil {
			return "", err
		}
		m[f] = sealed
	}
	out, err := json.Marshal(m)
	return string(out), err
}

// openJSON parses a stored column into dst, opening the named string fields. NULL and the literal
// "null" leave dst at its zero value.
func openJSON(src interface{}, dst interface{}, secretFields ...string) error {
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
	m := map[string]interface{}{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	for _, f := range secretFields {
		s, ok := m[f].(string)
		if !ok || s == "" {
			continue
		}
		plain, err := openSecret(s)
		if err != nil {
			return err
		}
		m[f] = plain
	}
	out, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(out, dst)
}

// ColumnValue returns the storage form of v when it is one of the sealed JSON types, for the
// hand-built column maps in the database layer. ok is false for every other type.
func ColumnValue(v interface{}) (stored interface{}, ok bool, err error) {
	if v == nil {
		return nil, false, nil
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Ptr && rv.IsNil() {
		return nil, false, nil
	}
	valuer, isValuer := v.(driver.Valuer)
	if !isValuer {
		return nil, false, nil
	}
	switch v.(type) {
	case OrchestratorHostAuthentication, *OrchestratorHostAuthentication, ReverseProxyHostTls, *ReverseProxyHostTls,
		CatalogManifestProvider, *CatalogManifestProvider:
		out, err := valuer.Value()
		return out, true, err
	}
	return nil, false, nil
}

// IsPlaintextSecret reports whether a raw stored secret is non-empty and not sealed (startup backfill).
func IsPlaintextSecret(stored string) bool {
	return stored != "" && !strings.HasPrefix(stored, sealedSecretPrefix)
}

// SealForStorage seals one secret; exported for the backfill, which rewrites rows in place.
func SealForStorage(plain string) (string, error) { return sealSecret(plain) }

// authSecretFields / tlsSecretFields name the sealed JSON members of each type.
var (
	authSecretFields = []string{"password", "api_key"}
	tlsSecretFields  = []string{"key"}
)

// Value implements driver.Valuer: the stored JSON with password and api_key sealed.
func (c OrchestratorHostAuthentication) Value() (driver.Value, error) {
	return sealedJSON(c, authSecretFields...)
}

// Scan implements sql.Scanner: opens password and api_key.
func (c *OrchestratorHostAuthentication) Scan(src interface{}) error {
	*c = OrchestratorHostAuthentication{}
	return openJSON(src, c, authSecretFields...)
}

// Value implements driver.Valuer: the stored JSON with the TLS private key sealed.
func (o ReverseProxyHostTls) Value() (driver.Value, error) {
	return sealedJSON(o, tlsSecretFields...)
}

// Scan implements sql.Scanner: opens the TLS private key.
func (o *ReverseProxyHostTls) Scan(src interface{}) error {
	*o = ReverseProxyHostTls{}
	return openJSON(src, o, tlsSecretFields...)
}
