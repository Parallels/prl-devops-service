package database

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/security"
	"gorm.io/gorm"
)

// LegacySecretsReport counts credentials that were stored before field-level sealing existed.
// It carries counts only, never values.
type LegacySecretsReport struct {
	// Plaintext rows found, per table, before any change.
	HostAuthentication int
	ReverseProxyTls    int
	CatalogManagers    int
	ManifestProviders  int
	// Sealed is how many of those rows were encrypted in place.
	Sealed int
	// Unreadable rows hold a sealed value this node's key cannot open; they are left exactly as they are.
	Unreadable int
}

// Plaintext is the total number of rows that held a clear-text credential.
func (r LegacySecretsReport) Plaintext() int {
	return r.HostAuthentication + r.ReverseProxyTls + r.CatalogManagers + r.ManifestProviders
}

// SealLegacySecrets finds credentials stored in clear text by earlier versions and, when key is set,
// encrypts them in place. With no key it only reports. It is idempotent: sealed values are never touched,
// and a row it cannot read is left byte-for-byte as found.
func SealLegacySecrets(ctx basecontext.ApiContext, db *gorm.DB, key string) (LegacySecretsReport, error) {
	var rep LegacySecretsReport
	if db == nil {
		return rep, ErrDatabaseUnreachable
	}
	models.SetSecretKey(key)

	if err := backfillJSONColumn(db, "orchestrator_hosts", "authentication", key != "", &rep, &rep.HostAuthentication, rawHasPlaintextSecret,
		func(raw string) (string, bool, error) {
			var a models.OrchestratorHostAuthentication
			if err := a.Scan(raw); err != nil {
				return "", false, err
			}
			return rewriteIfPlaintext(raw, a.Password, a.ApiKey, func() (interface{}, error) { return a.Value() })
		}); err != nil {
		return rep, err
	}
	if err := backfillJSONColumn(db, "reverse_proxy_hosts", "tls", key != "", &rep, &rep.ReverseProxyTls, rawHasPlaintextSecret,
		func(raw string) (string, bool, error) {
			var t models.ReverseProxyHostTls
			if err := t.Scan(raw); err != nil {
				return "", false, err
			}
			return rewriteIfPlaintext(raw, t.Key, "", func() (interface{}, error) { return t.Value() })
		}); err != nil {
		return rep, err
	}
	if err := backfillJSONColumn(db, "catalog_manifests", "provider", key != "", &rep, &rep.ManifestProviders, models.ProviderHasPlaintextSecret,
		func(raw string) (string, bool, error) {
			var p models.CatalogManifestProvider
			if err := p.Scan(raw); err != nil {
				return "", false, err
			}
			v, err := p.Value()
			if err != nil {
				return "", true, err
			}
			s, _ := v.(string)
			return s, true, nil
		}); err != nil {
		return rep, err
	}
	if err := backfillCatalogManagers(db, key, &rep); err != nil {
		return rep, err
	}
	return rep, nil
}

// rewriteIfPlaintext decides whether a column needs rewriting: only when one of its secret members is
// still clear text. plainA/plainB are the opened values, so a row mixing sealed and clear members is
// sealed completely.
func rewriteIfPlaintext(raw, plainA, plainB string, seal func() (interface{}, error)) (string, bool, error) {
	if !rawHasPlaintextSecret(raw) {
		return "", false, nil
	}
	if plainA == "" && plainB == "" {
		return "", false, nil
	}
	v, err := seal()
	if err != nil {
		return "", true, err
	}
	s, _ := v.(string)
	return s, true, nil
}

// backfillJSONColumn scans table.col; for each row whose JSON holds a clear-text secret it counts it and,
// when sealing is enabled, writes the sealed form back.
func backfillJSONColumn(db *gorm.DB, table, col string, sealing bool, rep *LegacySecretsReport, found *int,
	needsSealing func(raw string) bool, rewrite func(raw string) (string, bool, error)) error {
	type fix struct{ id, value string }
	var fixes []fix

	rows, err := db.Table(table).Select("id", col).Rows()
	if err != nil {
		return fmt.Errorf("scanning %s.%s for clear-text credentials: %w", table, col, mapGormError(err, nil, nil))
	}
	for rows.Next() {
		var id string
		var raw sql.NullString
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		if !raw.Valid || raw.String == "" || !needsSealing(raw.String) {
			continue
		}
		*found++
		if !sealing {
			continue
		}
		out, changed, err := rewrite(raw.String)
		if err != nil {
			rep.Unreadable++
			continue
		}
		if changed {
			fixes = append(fixes, fix{id, out})
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, f := range fixes {
		if err := db.Table(table).Where("id = ?", f.id).Update(col, f.value).Error; err != nil {
			return fmt.Errorf("sealing %s.%s: %w", table, col, mapGormError(err, nil, nil))
		}
		rep.Sealed++
	}
	return nil
}

// rawHasPlaintextSecret reports whether a stored JSON column has any secret member that is not sealed.
func rawHasPlaintextSecret(raw string) bool {
	for _, field := range []string{"password", "api_key", "key"} {
		if v := jsonStringMember(raw, field); models.IsPlaintextSecret(v) {
			return true
		}
	}
	return false
}

func backfillCatalogManagers(db *gorm.DB, key string, rep *LegacySecretsReport) error {
	type row struct{ id, password, apiKey string }
	var rows []row

	r, err := db.Table("catalog_managers").Select("id", "password", "api_key").Rows()
	if err != nil {
		return fmt.Errorf("scanning catalog_managers for clear-text credentials: %w", mapGormError(err, nil, nil))
	}
	for r.Next() {
		var id string
		var pw, ak sql.NullString
		if err := r.Scan(&id, &pw, &ak); err != nil {
			_ = r.Close()
			return err
		}
		rows = append(rows, row{id, pw.String, ak.String})
	}
	if err := r.Close(); err != nil {
		return err
	}

	for _, rw := range rows {
		set := map[string]interface{}{}
		plain := false
		for col, v := range map[string]string{"password": rw.password, "api_key": rw.apiKey} {
			switch classifyCatalogSecret(key, v) {
			case secretEmpty, secretSealed:
			case secretUnreadable:
				rep.Unreadable++
			case secretPlaintext:
				plain = true
				if key == "" {
					continue
				}
				sealed, err := security.EncryptStringToText(key, v)
				if err != nil {
					return fmt.Errorf("sealing catalog_managers.%s: %w", col, err)
				}
				set[col] = sealed
			}
		}
		if plain {
			rep.CatalogManagers++
		}
		if len(set) > 0 {
			if err := db.Table("catalog_managers").Where("id = ?", rw.id).Updates(set).Error; err != nil {
				return fmt.Errorf("sealing catalog_managers: %w", mapGormError(err, nil, nil))
			}
			rep.Sealed++
		}
	}
	return nil
}

type catalogSecretState int

const (
	secretEmpty catalogSecretState = iota
	secretSealed
	secretUnreadable
	secretPlaintext
)

// classifyCatalogSecret tells a catalog manager credential written by the mapper (base64 of an RSA-wrapped
// value, no prefix) from one stored in clear. It opens the value with the key when it can; a value that
// looks like a ciphertext (base64, at least one RSA block) but does not open is treated as sealed under
// another key and left alone, never "fixed".
func classifyCatalogSecret(key, v string) catalogSecretState {
	if v == "" {
		return secretEmpty
	}
	if key != "" {
		if _, err := security.DecryptStringFromText(key, v); err == nil {
			return secretSealed
		}
	}
	if security.LooksLikeCiphertext(v) {
		if key == "" {
			return secretSealed // cannot tell without a key; do not report a ciphertext as clear text
		}
		return secretUnreadable
	}
	return secretPlaintext
}

// jsonStringMember returns the string value of a top-level member of a JSON object, or "".
func jsonStringMember(raw, member string) string {
	m := map[string]interface{}{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return ""
	}
	s, _ := m[member].(string)
	return s
}
