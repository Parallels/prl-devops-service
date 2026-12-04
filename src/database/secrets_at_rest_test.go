package database

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func secretsTestKey(t *testing.T) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "k.pem")
	require.NoError(t, security.GenPrivateRsaKey(f, 2048))
	b, err := os.ReadFile(f)
	require.NoError(t, err)
	return string(b)
}

func rawCol(t *testing.T, g *GormDatabase, table, col, id string) string {
	t.Helper()
	var s *string
	require.NoError(t, g.gormDB.Table(table).Select(col).Where("id = ?", id).Row().Scan(&s))
	if s == nil {
		return ""
	}
	return *s
}

const (
	canaryPw  = "host-pw-canary-9f3a"
	canaryKey = "host-key-canary-77c1"
	canaryTls = "-----BEGIN PRIVATE KEY-----tls-canary-51de"
)

func hostWithAuth(host string) models.OrchestratorHost {
	return models.OrchestratorHost{
		Host: host, Architecture: "arm64", Schema: "http", Port: "5090", State: "healthy", Enabled: true,
		Authentication: &models.OrchestratorHostAuthentication{Username: "svc", Password: canaryPw, ApiKey: canaryKey},
	}
}

func TestHostCredentialsAreEncryptedAtRest(t *testing.T) {
	g := newSQLDB(t)
	models.SetSecretKey(secretsTestKey(t))
	t.Cleanup(func() { models.SetSecretKey("") })
	ctx := tplRootCtx()

	created, err := g.CreateOrchestratorHost(ctx, hostWithAuth("h1.example.com"))
	require.NoError(t, err)

	raw := rawCol(t, g, "orchestrator_hosts", "authentication", created.ID)
	assert.NotContains(t, raw, canaryPw)
	assert.NotContains(t, raw, canaryKey)
	assert.Contains(t, raw, `"username":"svc"`)
	assert.Equal(t, 2, strings.Count(raw, "enc:v1:"))

	got, err := g.GetOrchestratorHost(ctx, created.ID)
	require.NoError(t, err)
	require.NotNil(t, got.Authentication)
	assert.Equal(t, canaryPw, got.Authentication.Password, "callers still see plaintext")
	assert.Equal(t, canaryKey, got.Authentication.ApiKey)
}

func TestHostUpdateRewritesCredentialsOnlyWhenTheyChange(t *testing.T) {
	g := newSQLDB(t)
	models.SetSecretKey(secretsTestKey(t))
	t.Cleanup(func() { models.SetSecretKey("") })
	ctx := tplRootCtx()

	created, err := g.CreateOrchestratorHost(ctx, hostWithAuth("h2.example.com"))
	require.NoError(t, err)
	before := rawCol(t, g, "orchestrator_hosts", "authentication", created.ID)

	// A health refresh: same credentials, different state.
	h, err := g.GetOrchestratorHost(ctx, created.ID)
	require.NoError(t, err)
	h.State = "unhealthy"
	_, err = g.UpdateOrchestratorHost(ctx, h)
	require.NoError(t, err)
	assert.Equal(t, before, rawCol(t, g, "orchestrator_hosts", "authentication", created.ID),
		"an unchanged credential must not be re-encrypted")

	// A real change is stored sealed.
	h.Authentication = &models.OrchestratorHostAuthentication{Username: "svc", Password: "rotated-pw-canary", ApiKey: canaryKey}
	_, err = g.UpdateOrchestratorHost(ctx, h)
	require.NoError(t, err)
	after := rawCol(t, g, "orchestrator_hosts", "authentication", created.ID)
	assert.NotEqual(t, before, after)
	assert.NotContains(t, after, "rotated-pw-canary")
	got, err := g.GetOrchestratorHost(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, "rotated-pw-canary", got.Authentication.Password)
}

func TestHostCredentialsStoredAsBeforeWithoutKey(t *testing.T) {
	g := newSQLDB(t) // NewDatabaseConnection reset the key to empty
	ctx := tplRootCtx()

	created, err := g.CreateOrchestratorHost(ctx, hostWithAuth("h3.example.com"))
	require.NoError(t, err, "no ENCRYPTION_PRIVATE_KEY must not block registering a host")
	assert.NotContains(t, rawCol(t, g, "orchestrator_hosts", "authentication", created.ID), "enc:v1:")
	got, err := g.GetOrchestratorHost(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, canaryPw, got.Authentication.Password)
}

func TestLegacyPlaintextHostStillWorksWithoutKeyUntilCredentialsChange(t *testing.T) {
	g := newSQLDB(t)
	ctx := tplRootCtx()
	// A row written before sealing existed: plaintext JSON in the column.
	require.NoError(t, g.gormDB.Exec(
		`INSERT INTO orchestrator_hosts (id, host, architecture, schema, port, state, enabled, authentication)
		 VALUES ('legacy1','legacy.example.com','arm64','http','5090','healthy',1,?)`,
		`{"username":"svc","password":"`+canaryPw+`"}`).Error)

	h, err := g.GetOrchestratorHost(ctx, "legacy1")
	require.NoError(t, err)
	assert.Equal(t, canaryPw, h.Authentication.Password)

	// Routine refresh keeps working on a node that has no key: the credential is not rewritten.
	h.State = "unhealthy"
	_, err = g.UpdateOrchestratorHost(ctx, h)
	require.NoError(t, err)
	assert.Contains(t, rawCol(t, g, "orchestrator_hosts", "authentication", "legacy1"), canaryPw,
		"left alone, not silently re-encrypted or dropped")
}

func TestHostReadFailsLoudlyWithWrongKey(t *testing.T) {
	g := newSQLDB(t)
	models.SetSecretKey(secretsTestKey(t))
	t.Cleanup(func() { models.SetSecretKey("") })
	ctx := tplRootCtx()
	created, err := g.CreateOrchestratorHost(ctx, hostWithAuth("h4.example.com"))
	require.NoError(t, err)
	before := rawCol(t, g, "orchestrator_hosts", "authentication", created.ID)

	models.SetSecretKey(secretsTestKey(t)) // a different key
	_, err = g.GetOrchestratorHost(ctx, created.ID)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), canaryPw)
	assert.Equal(t, before, rawCol(t, g, "orchestrator_hosts", "authentication", created.ID), "a failed read changes nothing")
}

func TestReverseProxyTlsKeyIsEncryptedAtRest(t *testing.T) {
	g := newSQLDB(t)
	models.SetSecretKey(secretsTestKey(t))
	t.Cleanup(func() { models.SetSecretKey("") })
	ctx := basecontext.NewBaseContext()

	created, err := g.CreateReverseProxyHost(ctx, models.ReverseProxyHost{
		Name: "rp1", Host: "rp1.example.com", Port: "443",
		Tls: &models.ReverseProxyHostTls{Enabled: true, Cert: "PUBLIC-CERT", Key: canaryTls},
	})
	require.NoError(t, err)
	raw := rawCol(t, g, "reverse_proxy_hosts", "tls", created.ID)
	assert.NotContains(t, raw, "tls-canary-51de")
	assert.Contains(t, raw, "PUBLIC-CERT")
	got, err := g.GetReverseProxyHost(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, canaryTls, got.Tls.Key)

	// The hand-built update path seals too.
	got.Tls = &models.ReverseProxyHostTls{Enabled: true, Cert: "PUBLIC-CERT", Key: "updated-tls-canary-8b"}
	_, err = g.UpdateReverseProxyHost(ctx, got)
	require.NoError(t, err)
	raw = rawCol(t, g, "reverse_proxy_hosts", "tls", created.ID)
	assert.NotContains(t, raw, "updated-tls-canary-8b")
	again, err := g.GetReverseProxyHost(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, "updated-tls-canary-8b", again.Tls.Key)
}

func TestReverseProxyTlsKeyStoredAsBeforeWithoutKey(t *testing.T) {
	g := newSQLDB(t)
	ctx := basecontext.NewBaseContext()
	rp, err := g.CreateReverseProxyHost(ctx, models.ReverseProxyHost{
		Name: "rp2", Host: "rp2.example.com", Port: "443",
		Tls: &models.ReverseProxyHostTls{Enabled: true, Key: canaryTls},
	})
	require.NoError(t, err, "no ENCRYPTION_PRIVATE_KEY must not block storing a TLS key")
	got, err := g.GetReverseProxyHost(ctx, rp.ID)
	require.NoError(t, err)
	assert.Equal(t, canaryTls, got.Tls.Key)
}

func countRows(t *testing.T, g *GormDatabase, table string) int {
	t.Helper()
	var n int64
	require.NoError(t, g.gormDB.Table(table).Count(&n).Error)
	return int(n)
}
