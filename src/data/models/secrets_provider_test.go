package models

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func s3Provider() CatalogManifestProvider {
	return CatalogManifestProvider{
		Type: "aws-s3", Host: "s3.example.com", Port: "443", Username: "AKIA-user-visible",
		Password: "prov-pw-canary", ApiKey: "prov-apikey-canary",
		Meta: map[string]string{
			"bucket":     "vm-images",
			"region":     "eu-west-1",
			"secret_key": "s3-secret-canary",
			"sas_token":  "sas-canary",
		},
	}
}

func TestProviderSealsEverySecretInOneEnvelope(t *testing.T) {
	withKey(t, newTestKey(t))
	in := s3Provider()

	v, err := in.Value()
	require.NoError(t, err)
	stored := v.(string)

	for _, canary := range []string{"prov-pw-canary", "prov-apikey-canary", "s3-secret-canary", "sas-canary"} {
		assert.NotContains(t, stored, canary)
	}
	for _, visible := range []string{"s3.example.com", "AKIA-user-visible", "vm-images", "eu-west-1"} {
		assert.Contains(t, stored, visible, "non-secret members stay readable")
	}
	var doc map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(stored), &doc))
	assert.Contains(t, doc["sealed"], sealedSecretPrefix)
	assert.NotContains(t, doc, "password")
	assert.NotContains(t, doc["meta"], "secret_key")

	var out CatalogManifestProvider
	require.NoError(t, out.Scan(stored))
	assert.Equal(t, in, out)
}

func TestProviderValueDoesNotMutateTheCaller(t *testing.T) {
	withKey(t, newTestKey(t))
	in := s3Provider()
	_, err := in.Value()
	require.NoError(t, err)
	assert.Equal(t, s3Provider(), in, "sealing must not strip secrets out of the in-memory provider")
}

func TestProviderWithoutSecretsNeedsNoKey(t *testing.T) {
	withKey(t, "")
	in := CatalogManifestProvider{Type: "local-http", Host: "h", Meta: map[string]string{"bucket": "b"}}
	v, err := in.Value()
	require.NoError(t, err)
	assert.NotContains(t, v.(string), "sealed")
	var out CatalogManifestProvider
	require.NoError(t, out.Scan(v))
	assert.Equal(t, in, out)
}

func TestProviderStoredAsBeforeWithoutKey(t *testing.T) {
	withKey(t, "")
	in := CatalogManifestProvider{Type: "x", Password: "p", ApiKey: "k", Meta: map[string]string{"access_key": "ak", "bucket": "b"}}
	v, err := in.Value()
	require.NoError(t, err)
	assert.NotContains(t, v.(string), providerSealedMember)
	var out CatalogManifestProvider
	require.NoError(t, out.Scan(v))
	assert.Equal(t, in, out)
}

func TestProviderUnreadableUnderAnotherKey(t *testing.T) {
	withKey(t, newTestKey(t))
	v, err := s3Provider().Value()
	require.NoError(t, err)
	SetSecretKey(newTestKey(t))

	var out CatalogManifestProvider
	err = out.Scan(v)
	assert.ErrorIs(t, err, ErrSecretUnreadable)
	assert.NotContains(t, err.Error(), "canary")
}

func TestLegacyClearTextProviderStillReadsAndIsDetected(t *testing.T) {
	withKey(t, "")
	legacy := `{"type":"aws-s3","host":"h","port":"","user":"u","password":"legacy-pw","api_key":"","meta":{"bucket":"b","secret_key":"legacy-s3-secret"}}`

	var out CatalogManifestProvider
	require.NoError(t, out.Scan(legacy))
	assert.Equal(t, "legacy-pw", out.Password)
	assert.Equal(t, "legacy-s3-secret", out.Meta["secret_key"])
	assert.True(t, ProviderHasPlaintextSecret(legacy))

	withKey(t, newTestKey(t))
	v, err := out.Value()
	require.NoError(t, err)
	assert.False(t, ProviderHasPlaintextSecret(v.(string)), "once sealed there is nothing left in clear")
	assert.False(t, ProviderHasPlaintextSecret(`{"type":"local-http","meta":{"bucket":"b"}}`))
}

func TestProviderNullColumnIsZero(t *testing.T) {
	var p CatalogManifestProvider
	require.NoError(t, p.Scan(nil))
	require.NoError(t, p.Scan("null"))
	assert.Equal(t, CatalogManifestProvider{}, p)
}

func TestIsSecretMetaKey(t *testing.T) {
	for k, want := range map[string]bool{
		"secret_key": true, "access_key": true, "SAS_TOKEN": true, "password": true, "credential_file": true,
		"signature": true, "bucket": false, "region": false, "endpoint": false, "container": false,
	} {
		assert.Equalf(t, want, IsSecretMetaKey(k), "key %q", k)
	}
}
