package database

import (
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedLegacyRows writes rows exactly as a pre-sealing version did: clear-text credentials.
func seedLegacyRows(t *testing.T, g *GormDatabase) {
	t.Helper()
	require.NoError(t, g.gormDB.Exec(
		`INSERT INTO orchestrator_hosts (id, host, architecture, schema, port, state, enabled, authentication)
		 VALUES ('lh1','a.example.com','arm64','http','5090','healthy',1,?)`,
		`{"username":"svc","password":"`+canaryPw+`","api_key":"`+canaryKey+`"}`).Error)
	require.NoError(t, g.gormDB.Exec(
		`INSERT INTO orchestrator_hosts (id, host, architecture, schema, port, state, enabled, authentication)
		 VALUES ('lh2','b.example.com','arm64','http','5090','healthy',1,?)`,
		`{"username":"only-user"}`).Error) // no secret: not a finding
	require.NoError(t, g.gormDB.Exec(
		`INSERT INTO reverse_proxy_hosts (id, name, host, port, tls) VALUES ('lr1','rp','rp.example.com','443',?)`,
		`{"enabled":true,"cert":"PUBLIC-CERT","key":"`+canaryTls+`"}`).Error)
	require.NoError(t, g.gormDB.Exec(
		`INSERT INTO catalog_managers (id, name, url, username, password, api_key) VALUES ('lc1','cm','https://c','svc','plain-pw','plain-api-key')`).Error)
}

func TestSealLegacySecretsEncryptsEverythingInPlace(t *testing.T) {
	g := newSQLDB(t)
	seedLegacyRows(t, g)
	key := secretsTestKey(t)
	ctx := basecontext.NewBaseContext()

	rep, err := SealLegacySecrets(ctx, g.gormDB, key)
	require.NoError(t, err)
	assert.Equal(t, 1, rep.HostAuthentication)
	assert.Equal(t, 1, rep.ReverseProxyTls)
	assert.Equal(t, 1, rep.CatalogManagers)
	assert.Equal(t, 3, rep.Sealed)
	assert.Equal(t, 0, rep.Unreadable)

	auth := rawCol(t, g, "orchestrator_hosts", "authentication", "lh1")
	assert.NotContains(t, auth, canaryPw)
	assert.NotContains(t, auth, canaryKey)
	assert.Contains(t, auth, `"username":"svc"`)
	assert.NotContains(t, rawCol(t, g, "reverse_proxy_hosts", "tls", "lr1"), "tls-canary-51de")
	assert.NotContains(t, rawCol(t, g, "catalog_managers", "password", "lc1"), "plain-pw")
	assert.NotContains(t, rawCol(t, g, "catalog_managers", "api_key", "lc1"), "plain-api-key")
	assert.Equal(t, `{"username":"only-user"}`, rawCol(t, g, "orchestrator_hosts", "authentication", "lh2"), "rows without a secret are left alone")

	// The service reads them back as before.
	h, err := g.GetOrchestratorHost(tplRootCtx(), "lh1")
	require.NoError(t, err)
	assert.Equal(t, canaryPw, h.Authentication.Password)
	rp, err := g.GetReverseProxyHost(ctx, "lr1")
	require.NoError(t, err)
	assert.Equal(t, canaryTls, rp.Tls.Key)
	pw, err := security.DecryptStringFromText(key, rawCol(t, g, "catalog_managers", "password", "lc1"))
	require.NoError(t, err)
	assert.Equal(t, "plain-pw", pw)
}

func TestSealLegacySecretsIsIdempotentAndLeavesSealedValuesAlone(t *testing.T) {
	g := newSQLDB(t)
	seedLegacyRows(t, g)
	key := secretsTestKey(t)
	ctx := basecontext.NewBaseContext()
	_, err := SealLegacySecrets(ctx, g.gormDB, key)
	require.NoError(t, err)
	authBefore := rawCol(t, g, "orchestrator_hosts", "authentication", "lh1")
	pwBefore := rawCol(t, g, "catalog_managers", "password", "lc1")

	rep, err := SealLegacySecrets(ctx, g.gormDB, key)
	require.NoError(t, err)
	assert.Equal(t, LegacySecretsReport{}, rep, "nothing left to do")
	assert.Equal(t, authBefore, rawCol(t, g, "orchestrator_hosts", "authentication", "lh1"), "no re-encryption churn")
	assert.Equal(t, pwBefore, rawCol(t, g, "catalog_managers", "password", "lc1"))
}

func TestSealLegacySecretsWithoutKeyOnlyReports(t *testing.T) {
	g := newSQLDB(t)
	seedLegacyRows(t, g)
	before := rawCol(t, g, "orchestrator_hosts", "authentication", "lh1")

	rep, err := SealLegacySecrets(basecontext.NewBaseContext(), g.gormDB, "")
	require.NoError(t, err)
	assert.Equal(t, 3, rep.Plaintext())
	assert.Equal(t, 0, rep.Sealed)
	assert.Equal(t, before, rawCol(t, g, "orchestrator_hosts", "authentication", "lh1"))
	assert.Equal(t, "plain-pw", rawCol(t, g, "catalog_managers", "password", "lc1"))
}

func TestSealLegacySecretsNeverTouchesWhatItCannotRead(t *testing.T) {
	g := newSQLDB(t)
	ctx := basecontext.NewBaseContext()
	writer := secretsTestKey(t)
	models.SetSecretKey(writer)
	t.Cleanup(func() { models.SetSecretKey("") })
	h, err := g.CreateOrchestratorHost(tplRootCtx(), hostWithAuth("sealed.example.com"))
	require.NoError(t, err)
	sealedAuth := rawCol(t, g, "orchestrator_hosts", "authentication", h.ID)
	cmCipher, err := security.EncryptStringToText(writer, "cm-secret")
	require.NoError(t, err)
	require.NoError(t, g.gormDB.Exec(`INSERT INTO catalog_managers (id, name, url, password) VALUES ('lc9','cm','https://c',?)`, cmCipher).Error)

	// A node started with a different key must not "repair" or overwrite them.
	rep, err := SealLegacySecrets(ctx, g.gormDB, secretsTestKey(t))
	require.NoError(t, err)
	assert.Equal(t, 0, rep.Sealed)
	assert.Equal(t, sealedAuth, rawCol(t, g, "orchestrator_hosts", "authentication", h.ID))
	assert.Equal(t, cmCipher, rawCol(t, g, "catalog_managers", "password", "lc9"))
	assert.Equal(t, 1, rep.Unreadable, "the catalog manager ciphertext is reported, not rewritten")

	// And with no key at all, a ciphertext is not miscounted as clear text.
	rep, err = SealLegacySecrets(ctx, g.gormDB, "")
	require.NoError(t, err)
	assert.Equal(t, 0, rep.Plaintext())
}
