package models

import (
	"strings"
	"testing"

	str "github.com/stretchr/testify/require"
)

// String() is what every provider's Check() is handed (catalog/pull.go). Its field
// guards used to be inverted — `if m.Host == ""` — so the string a provider was
// asked to recognise contained the provider name and Meta and nothing else: no
// host, no credentials. A provider that needs its host to decide whether it can
// serve a manifest never saw it. These tests pin the fields being present, and pin
// the redaction that has to exist the moment they are.

func TestProviderStringCarriesEveryPopulatedField(t *testing.T) {
	provider := &CatalogManifestProvider{
		Type:     "s3",
		Host:     "s3.amazonaws.com",
		Port:     "443",
		Username: "access-key",
		Password: "secret-password",
		ApiKey:   "api-key-value",
		Meta:     map[string]string{"bucket": "catalog", "region": "eu-west-1"},
	}

	serialized := provider.String()

	for _, expected := range []string{
		"provider=s3",
		";host=s3.amazonaws.com",
		";port=443",
		";user=access-key",
		";password=secret-password",
		";api_key=api-key-value",
		";bucket=catalog",
		";region=eu-west-1",
	} {
		str.Containsf(t, serialized, expected, "String() dropped %q", expected)
	}

	str.False(t, strings.HasSuffix(serialized, ";"), "the trailing separator is trimmed")
}

// The counterpart of the same bug: an empty field must not appear at all, or a
// provider matching on `host=` finds one with an empty value and takes a manifest
// it cannot serve.
func TestProviderStringOmitsEmptyFields(t *testing.T) {
	serialized := (&CatalogManifestProvider{Type: "local-storage", Meta: map[string]string{"catalog_path": "/srv/catalog"}}).String()

	str.Equal(t, "provider=local-storage;catalog_path=/srv/catalog", serialized)
	str.NotContains(t, serialized, ";host=")
	str.NotContains(t, serialized, ";password=")
}

// Parse then String is the round trip a stored connection string takes before Check
// sees it. A credential-bearing string has to come out still naming the host it
// belongs to, which is exactly what used to be lost.
func TestProviderStringRoundTripKeepsTheConnectionUsable(t *testing.T) {
	tests := []struct {
		name          string
		connection    string
		wantType      string
		wantHost      string
		wantPort      string
		wantMetaKey   string
		wantMetaValue string
	}{
		{
			name:        "local storage",
			connection:  "provider=local-storage;catalog_path=/srv/catalog",
			wantType:    "local-storage",
			wantMetaKey: "catalog_path", wantMetaValue: "/srv/catalog",
		},
		{
			name:        "s3 with credentials",
			connection:  "provider=s3;host=s3.amazonaws.com;username=akia;password=skra;bucket=catalog",
			wantType:    "s3",
			wantHost:    "s3.amazonaws.com",
			wantMetaKey: "bucket", wantMetaValue: "catalog",
		},
		{
			name:        "artifactory over https with an api key",
			connection:  "provider=artifactory;host=https://repo.example.com:443;api_key=abc123;repo=catalog",
			wantType:    "artifactory",
			wantHost:    "https://repo.example.com",
			wantPort:    "443",
			wantMetaKey: "repo", wantMetaValue: "catalog",
		},
	}

	for _, entry := range tests {
		t.Run(entry.name, func(t *testing.T) {
			provider := &CatalogManifestProvider{}
			str.NoError(t, provider.Parse(entry.connection))

			reparsed := &CatalogManifestProvider{}
			str.NoError(t, reparsed.Parse(provider.String()))

			str.Equal(t, entry.wantType, reparsed.Type)
			str.Equal(t, entry.wantHost, reparsed.Host)
			str.Equal(t, entry.wantPort, reparsed.Port)
			str.Equal(t, entry.wantMetaValue, reparsed.GetMeta(entry.wantMetaKey))
		})
	}
}

// SafeString exists because a connection string reaches log lines and user-visible
// errors (push.go, import_vm.go). Masking must cover Meta too: the cloud providers
// keep their real secrets there, and a mask that stopped at the struct fields would
// print an S3 secret key verbatim.
func TestSafeStringMasksEveryCredential(t *testing.T) {
	const (
		secretPassword = "hunter2-super-secret"
		secretApiKey   = "api-key-super-secret"
		secretMeta     = "azure-account-key-super-secret"
	)

	provider := &CatalogManifestProvider{
		Type:     "azurestorageaccount",
		Host:     "https://account.blob.core.windows.net",
		Port:     "443",
		Username: "container-name",
		Password: secretPassword,
		ApiKey:   secretApiKey,
		Meta:     map[string]string{"account_key": secretMeta, "container": "catalog", "folder": "images"},
	}

	safe := provider.SafeString()

	for _, secret := range []string{secretPassword, secretApiKey, secretMeta} {
		str.NotContainsf(t, safe, secret, "SafeString leaked a credential")
	}

	str.Contains(t, safe, "***")
	str.Contains(t, safe, "provider=azurestorageaccount")
	str.Contains(t, safe, "container=catalog", "the shape stays readable; only secrets go opaque")

	// String() still carries them: callers that need the real value need all of it.
	str.Contains(t, provider.String(), secretPassword)
}

// Providers compare and log these strings; a map order that varies between calls
// makes a Check() and a log diff needlessly unpredictable.
func TestProviderStringIsDeterministic(t *testing.T) {
	provider := &CatalogManifestProvider{
		Type: "minio",
		Meta: map[string]string{"zeta": "1", "alpha": "2", "middle": "3", "bucket": "catalog"},
	}

	str.Equal(t, provider.String(), provider.String())
	str.Equal(t, "provider=minio;alpha=2;bucket=catalog;middle=3;zeta=1", provider.String())
}
