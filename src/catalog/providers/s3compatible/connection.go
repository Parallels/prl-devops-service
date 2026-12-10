package s3compatible

import (
	"fmt"
	"strconv"
	"strings"
)

// Bucket is the parsed connection to an S3 compatible bucket.
type Bucket struct {
	Name                         string
	Endpoint                     string
	Region                       string
	AccessKey                    string
	SecretKey                    string
	SessionToken                 string
	UseEnvironmentAuthentication string
	Profile                      string

	// Optional overrides, nil/empty means "use the profile default".
	UseSSL         *bool
	IgnoreCert     bool
	PathStyle      *bool
	PayloadSigning string // "", "signed" or "unsigned"
}

// parseConnection splits a `key=value;key=value` connection string. Keys are
// matched exactly (case-insensitive) so `access_key` can never be confused with
// a longer key that merely contains it. Only the first `=` splits, so values
// may contain `=` (base64 secrets).
func parseConnection(connection string) (provider string, b Bucket, err error) {
	for _, part := range strings.Split(connection, ";") {
		part = strings.TrimSpace(part)
		key, value, found := strings.Cut(part, "=")
		if !found {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)

		switch key {
		case "provider":
			provider = value
		case "bucket":
			b.Name = value
		case "endpoint":
			b.Endpoint = value
		case "region":
			b.Region = value
		case "access_key":
			b.AccessKey = value
		case "secret_key":
			b.SecretKey = value
		case "session_token":
			b.SessionToken = value
		case "use_environment_authentication":
			b.UseEnvironmentAuthentication = value
		case "profile":
			b.Profile = value
		case "use_ssl":
			v, perr := parseBool(key, value)
			if perr != nil {
				return provider, b, perr
			}
			b.UseSSL = &v
		case "ignore_cert":
			v, perr := parseBool(key, value)
			if perr != nil {
				return provider, b, perr
			}
			b.IgnoreCert = v
		case "path_style":
			v, perr := parseBool(key, value)
			if perr != nil {
				return provider, b, perr
			}
			b.PathStyle = &v
		case "payload_signing":
			switch strings.ToLower(value) {
			case "", "auto":
			case "signed", "unsigned":
				b.PayloadSigning = strings.ToLower(value)
			default:
				return provider, b, fmt.Errorf("invalid payload_signing %q, expected signed, unsigned or auto", value)
			}
		}
	}
	return provider, b, nil
}

func parseBool(key, value string) (bool, error) {
	v, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("invalid %s %q, expected true or false", key, value)
	}
	return v, nil
}
