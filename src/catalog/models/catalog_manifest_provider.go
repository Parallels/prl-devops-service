package models

import (
	"sort"
	"strings"
)

type CatalogManifestProvider struct {
	Type     string            `json:"type"`
	Host     string            `json:"host"`
	Port     string            `json:"port"`
	Username string            `json:"user"`
	Password string            `json:"password"`
	ApiKey   string            `json:"api_key"`
	Meta     map[string]string `json:"meta"`
}

// String renders the connection string in the shape Parse consumes, which is the
// shape every provider's Check() is handed (catalog/pull.go). Each field is
// emitted only when it carries a value: the guards here used to be inverted, so
// the string a provider was asked to recognise contained the provider name and
// the Meta map and nothing else — no host, no credentials. A provider that needs
// its host to decide whether it can serve a manifest could never see it, and a
// credential-bearing connection looked like a bare provider name to every Check()
// in the loop.
//
// The result contains credentials. For a log line use SafeString.
func (m *CatalogManifestProvider) String() string {
	return m.serialize(false)
}

// SafeString is String with credential values masked, for the places that log a
// connection string while explaining why something failed. The shape stays
// readable — provider, host, port, which keys were set — only the secrets become
// opaque, which is what makes it usable in a support ticket.
func (m *CatalogManifestProvider) SafeString() string {
	return m.serialize(true)
}

func (m *CatalogManifestProvider) serialize(redact bool) string {
	r := "provider=" + m.Type
	r += connectionField("host", m.Host, false, redact)
	r += connectionField("port", m.Port, false, redact)
	r += connectionField("user", m.Username, false, redact)
	r += connectionField("password", m.Password, true, redact)
	r += connectionField("api_key", m.ApiKey, true, redact)

	// Sorted so two calls on the same value agree: providers compare, match and
	// log these strings, and a map order that varies between calls makes both a
	// Check() and a log diff needlessly unpredictable.
	keys := make([]string, 0, len(m.Meta))
	for key := range m.Meta {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	for _, key := range keys {
		if m.Meta[key] == "" {
			continue
		}

		r += ";" + key + "=" + maskSecret(m.Meta[key], redact && isSecretMetaKey(key))
	}

	return strings.TrimRight(r, ";")
}

func connectionField(key, value string, secret, redact bool) string {
	if value == "" {
		return ""
	}

	return ";" + key + "=" + maskSecret(value, redact && secret)
}

// secretMetaKeyParts mark a Meta entry whose value is a credential. The first-class
// fields above only cover password and api_key; the cloud providers keep their real
// secrets in Meta, so a mask that stopped at the struct fields would print an S3
// secret key verbatim.
var secretMetaKeyParts = []string{
	"key", "secret", "password", "token", "credential", "signature", "sas",
}

func isSecretMetaKey(key string) bool {
	normalized := strings.ToLower(key)
	for _, part := range secretMetaKeyParts {
		if strings.Contains(normalized, part) {
			return true
		}
	}

	return false
}

// maskSecret replaces the whole value rather than all but a prefix: how much of a
// credential is visible is itself a leak, and "which of my keys is set" is the
// only thing a log line needs to answer.
func maskSecret(value string, redact bool) string {
	if !redact {
		return value
	}

	return "***"
}

func (m *CatalogManifestProvider) GetMeta(key string) string {
	if key == "" {
		return ""
	}
	if key == "provider" {
		return m.Type
	}
	if key == "host" {
		return m.Host
	}
	if key == "port" {
		return m.Port
	}
	if key == "user" {
		return m.Username
	}
	if key == "password" {
		return m.Password
	}

	if m.Meta == nil {
		return ""
	}

	return m.Meta[key]
}

func (m *CatalogManifestProvider) SetMeta(key, value string) {
	if key == "" {
		return
	}
	if key == "provider" {
		m.Type = value
		return
	}
	if key == "host" {
		m.Host = value
		return
	}
	if key == "port" {
		m.Port = value
		return
	}
	if key == "user" {
		m.Username = value
		return
	}
	if key == "password" {
		m.Password = value
		return
	}

	if m.Meta == nil {
		m.Meta = make(map[string]string)
	}

	m.Meta[key] = value
}

func (m *CatalogManifestProvider) IsRemote() bool {
	return m.Host != "" && ((m.Username != "" && m.Password != "") || m.ApiKey != "") && m.Host != "localhost1" && m.Host != "127.0.0.1"
}

func (m *CatalogManifestProvider) GetUrl() string {
	host := m.Host
	if m.Host == "" {
		return host
	}
	if m.Port != "" {
		host = m.Host + ":" + m.Port
	}

	if strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://") {
		return host
	} else {
		return "http://" + host
	}
}

func (m *CatalogManifestProvider) Parse(connection string) error {
	userParts := strings.Split(connection, ";")
	for _, part := range userParts {
		part = strings.TrimSpace(part)
		if strings.Contains(strings.ToLower(part), "provider=") {
			m.Type = strings.ReplaceAll(part, "provider=", "")
		} else if strings.Contains(strings.ToLower(part), "host=") {
			m.Host = strings.ReplaceAll(part, "host=", "")
		} else if strings.Contains(strings.ToLower(part), "port=") {
			m.Port = strings.ReplaceAll(part, "port=", "")
		} else if strings.Contains(strings.ToLower(part), "username=") {
			m.Username = strings.ReplaceAll(part, "username=", "")
		} else if strings.Contains(strings.ToLower(part), "password=") {
			m.Password = strings.ReplaceAll(part, "password=", "")
		} else if strings.Contains(strings.ToLower(part), "api_key=") {
			m.ApiKey = strings.ReplaceAll(part, "api_key=", "")
		} else {
			if m.Meta == nil {
				m.Meta = make(map[string]string)
			}
			keyValue := strings.SplitN(part, "=", 2)
			if len(keyValue) == 2 {
				key := strings.TrimSpace(keyValue[0])
				value := strings.TrimSpace(keyValue[1])
				m.Meta[key] = value
			}
		}
	}

	var schema string
	if strings.HasPrefix(m.Host, "http://") || strings.HasPrefix(m.Host, "https://") {
		schemaParts := strings.Split(m.Host, "://")
		if len(schemaParts) == 2 {
			schema = schemaParts[0]
			m.Host = schemaParts[1]
		}
	}

	if strings.ContainsAny(m.Host, "@") {
		var parts []string
		if strings.Count(m.Host, "@") > 1 {
			lastIndexOfAt := strings.LastIndex(m.Host, "@")
			parts = []string{m.Host[:lastIndexOfAt], m.Host[lastIndexOfAt+1:]}
		} else {
			parts = strings.Split(m.Host, "@")
		}
		if len(parts) == 2 {
			m.Host = parts[1]
		} else if len(parts) > 2 {
			lastIndex := len(userParts) - 1
			otherParts := strings.Join(userParts[:lastIndex], ";")
			parts = []string{otherParts, userParts[lastIndex]}
		}

		m.Username = parts[0]
		if strings.ContainsAny(m.Username, ":") {
			userParts = strings.Split(m.Username, ":")
			m.Username = userParts[0]
			m.Password = userParts[1]
		} else {
			m.ApiKey = parts[0]
			m.Username = ""
			m.Password = ""
		}

		if strings.HasPrefix(parts[1], "http://") || strings.HasPrefix(parts[1], "https://") {
			schemaParts := strings.Split(parts[1], "://")
			if len(schemaParts) == 2 {
				schema = schemaParts[0]
				parts[1] = schemaParts[1]
			}
		}

		if strings.ContainsAny(parts[1], ":") {
			hostParts := strings.Split(parts[1], ":")
			if len(hostParts) == 2 {
				m.Host = hostParts[0]
				m.Port = hostParts[1]
			}
		} else {
			m.Host = parts[1]
		}
	}

	if strings.Contains(m.Host, ":") {
		lastIndexOfAt := strings.LastIndex(m.Host, ":")
		hostParts := []string{m.Host[:lastIndexOfAt], m.Host[lastIndexOfAt+1:]}
		if len(hostParts) == 2 {
			m.Host = hostParts[0]
			m.Port = hostParts[1]
		}
	}

	if schema != "" {
		m.Host = schema + "://" + m.Host
	}

	return nil
}
