package database

import (
	"fmt"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/data/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	provPw     = "prov-pw-canary-7a1"
	provSecret = "s3-secret-canary-5c2"
)

func providerWithSecrets() *models.CatalogManifestProvider {
	return &models.CatalogManifestProvider{
		Type: "aws-s3", Host: "s3.example.com", Username: "AKIA-visible", Password: provPw,
		Meta: map[string]string{"bucket": "vm-images", "secret_key": provSecret},
	}
}

func newManifest(id string, p *models.CatalogManifestProvider) models.CatalogManifest {
	return models.CatalogManifest{ID: id, CatalogId: "CAT-" + id, Name: id, Version: "1.0", Architecture: "arm64", Provider: p}
}

func TestManifestProviderCredentialsAreEncryptedAtRest(t *testing.T) {
	g := newSQLDB(t)
	models.SetSecretKey(secretsTestKey(t))
	t.Cleanup(func() { models.SetSecretKey("") })
	ctx := maniRootCtx()

	created, err := g.CreateCatalogManifest(ctx, newManifest("m1", providerWithSecrets()))
	require.NoError(t, err)

	raw := rawCol(t, g, "catalog_manifests", "provider", created.ID)
	assert.NotContains(t, raw, provPw)
	assert.NotContains(t, raw, provSecret)
	assert.Contains(t, raw, "vm-images", "non-secret meta stays readable")
	assert.Contains(t, raw, "enc:v1:")

	got, err := g.GetCatalogManifests(ctx, "")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.NotNil(t, got[0].Provider)
	assert.Equal(t, provPw, got[0].Provider.Password, "a node that needs the credential reads it in clear")
	assert.Equal(t, provSecret, got[0].Provider.Meta["secret_key"])
}

func TestUpdateManifestProviderSealsAndReplaces(t *testing.T) {
	g := newSQLDB(t)
	models.SetSecretKey(secretsTestKey(t))
	t.Cleanup(func() { models.SetSecretKey("") })
	ctx := maniRootCtx()
	created, err := g.CreateCatalogManifest(ctx, newManifest("m2", providerWithSecrets()))
	require.NoError(t, err)

	rotated := providerWithSecrets()
	rotated.Password = "rotated-pw-canary-9d"
	require.NoError(t, g.UpdateCatalogManifestProvider(ctx, created.ID, *rotated))

	raw := rawCol(t, g, "catalog_manifests", "provider", created.ID)
	assert.NotContains(t, raw, "rotated-pw-canary-9d")
	assert.NotContains(t, raw, provPw)
	got, err := g.GetCatalogManifests(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, "rotated-pw-canary-9d", got[0].Provider.Password)
}

func TestManifestProviderCredentialsStoredAsBeforeWithoutKey(t *testing.T) {
	g := newSQLDB(t) // no key
	ctx := maniRootCtx()

	created, err := g.CreateCatalogManifest(ctx, newManifest("m3", providerWithSecrets()))
	require.NoError(t, err, "no ENCRYPTION_PRIVATE_KEY must not block storing a manifest")
	assert.Contains(t, rawCol(t, g, "catalog_manifests", "provider", created.ID), provPw)
	got, err := g.GetCatalogManifests(ctx, "")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, provPw, got[0].Provider.Password)
}

func TestManifestListFailsLoudlyUnderWrongKeyAndTouchesNothing(t *testing.T) {
	g := newSQLDB(t)
	models.SetSecretKey(secretsTestKey(t))
	t.Cleanup(func() { models.SetSecretKey("") })
	ctx := maniRootCtx()
	created, err := g.CreateCatalogManifest(ctx, newManifest("m6", providerWithSecrets()))
	require.NoError(t, err)
	before := rawCol(t, g, "catalog_manifests", "provider", created.ID)

	models.SetSecretKey(secretsTestKey(t))
	_, err = g.GetCatalogManifests(ctx, "")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), provPw)
	assert.Equal(t, before, rawCol(t, g, "catalog_manifests", "provider", created.ID))
}

func TestBackfillSealsLegacyManifestProviders(t *testing.T) {
	g := newSQLDB(t)
	ctx := maniRootCtx()
	seedMani(t, g, "legacy-m", "LIN", "1.0", "arm64")
	require.NoError(t, g.gormDB.Exec(`UPDATE catalog_manifests SET provider = ? WHERE id = 'legacy-m'`,
		`{"type":"aws-s3","host":"h","port":"","user":"u","password":"`+provPw+`","api_key":"","meta":{"bucket":"b","secret_key":"`+provSecret+`"}}`).Error)

	key := secretsTestKey(t)
	rep, err := SealLegacySecrets(basecontext.NewBaseContext(), g.gormDB, key)
	require.NoError(t, err)
	assert.Equal(t, 1, rep.ManifestProviders)
	assert.Equal(t, 1, rep.Sealed)

	raw := rawCol(t, g, "catalog_manifests", "provider", "legacy-m")
	assert.NotContains(t, raw, provPw)
	assert.NotContains(t, raw, provSecret)
	got, err := g.GetCatalogManifests(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, provPw, got[0].Provider.Password)
	assert.Equal(t, provSecret, got[0].Provider.Meta["secret_key"])

	again, err := SealLegacySecrets(basecontext.NewBaseContext(), g.gormDB, key)
	require.NoError(t, err)
	assert.Equal(t, LegacySecretsReport{}, again, "idempotent")
}

// Every catalog request scans every manifest, so reading a large catalog must be served from the decrypt
// cache once warm, not by one RSA operation per manifest per request.
func TestLargeCatalogScanIsServedFromTheDecryptCache(t *testing.T) {
	g := newSQLDB(t)
	models.SetSecretKey(secretsTestKey(t))
	t.Cleanup(func() { models.SetSecretKey("") })
	ctx := maniRootCtx()
	const n = 300
	for i := 0; i < n; i++ {
		_, err := g.CreateCatalogManifest(ctx, newManifest(fmt.Sprintf("big-%d", i), providerWithSecrets()))
		require.NoError(t, err)
	}

	models.FlushSecretCache() // creating re-reads each row and so warms the cache; measure a real cold scan
	start := time.Now()
	first, err := g.GetCatalogManifests(ctx, "")
	cold := time.Since(start)
	require.NoError(t, err)
	require.Len(t, first, n)

	start = time.Now()
	second, err := g.GetCatalogManifests(ctx, "")
	warm := time.Since(start)
	require.NoError(t, err)
	require.Len(t, second, n)
	for _, m := range second {
		require.Equal(t, provPw, m.Provider.Password)
	}
	t.Logf("%d manifests: cold %v, warm %v", n, cold, warm)
	assert.Less(t, warm, cold/2, "a warm scan must not pay for decryption again")
}
