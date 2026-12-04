package credentialkey

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// node configures the process as a node with the given modules and a private data folder, and no key.
func node(t *testing.T, modules string, extra map[string]string) string {
	t.Helper()
	skipWithoutHostModule(t)
	reset()
	t.Cleanup(reset)
	dir := t.TempDir()
	t.Setenv(constants.ENABLED_MODULES_ENV_VAR, modules)
	t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, dir)
	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, "")
	t.Setenv(constants.ENCRYPTION_AUTO_KEY_ENV_VAR, "")
	t.Setenv(constants.DB_TYPE_ENV_VAR, "")
	for k, v := range extra {
		t.Setenv(k, v)
	}
	return dir
}

func TestExplicitKeyAlwaysWinsAndCreatesNothing(t *testing.T) {
	dir := node(t, "api,host", nil)
	pem, err := security.GenPrivateRsaKeyPEM(2048)
	require.NoError(t, err)
	t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, base64.StdEncoding.EncodeToString([]byte(pem)))

	key, source, path := Resolve()
	assert.Equal(t, pem, key)
	assert.Equal(t, SourceExplicit, source)
	assert.Empty(t, path)
	assert.NoFileExists(t, filepath.Join(dir, FileName))
}

func TestHostOnlySqliteGeneratesAPrivateStableKey(t *testing.T) {
	dir := node(t, "api,cors,host,cache", nil)

	key, source, path := Resolve()
	require.NotEmpty(t, key)
	assert.Equal(t, SourceLocal, source)
	assert.Equal(t, filepath.Join(dir, FileName), path)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the key file is private to its owner")

	// It is a working key.
	sealed, err := security.EncryptStringToText(key, "secret")
	require.NoError(t, err)
	opened, err := security.DecryptStringFromText(key, sealed)
	require.NoError(t, err)
	assert.Equal(t, "secret", opened)

	// Stable across restarts: a fresh process (cache cleared) reads the same file back.
	reset()
	again, _, _ := Resolve()
	assert.Equal(t, key, again)
}

func TestExistingKeyFileIsNeverOverwritten(t *testing.T) {
	dir := node(t, "api,host", nil)
	pem, err := security.GenPrivateRsaKeyPEM(2048)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, FileName), []byte(pem), 0o600))

	key, source, _ := Resolve()
	assert.Equal(t, pem, key)
	assert.Equal(t, SourceLocal, source)
}

func TestEmptyKeyFileIsAnErrorNotAnExcuseToReplaceIt(t *testing.T) {
	dir := node(t, "api,host", nil)
	require.NoError(t, os.WriteFile(filepath.Join(dir, FileName), nil, 0o600))

	key, source, _ := Resolve()
	assert.Empty(t, key, "never silently replace a key file that exists")
	assert.Equal(t, SourceNone, source)
}

func TestNodesThatMustUseAnExplicitKeyNeverGenerateOne(t *testing.T) {
	cases := map[string]struct {
		modules string
		extra   map[string]string
	}{
		"orchestrator":                   {"api,cors,orchestrator,catalog_manager", nil},
		"host that is also orchestrator": {"api,host,orchestrator", nil},
		"catalog node":                   {"api,catalog", nil},
		"host on postgres":               {"api,host", map[string]string{constants.DB_TYPE_ENV_VAR: "postgres"}},
		"opted out":                      {"api,host", map[string]string{constants.ENCRYPTION_AUTO_KEY_ENV_VAR: "false"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := node(t, c.modules, c.extra)
			key, source, _ := Resolve()
			assert.Empty(t, key)
			assert.Equal(t, SourceNone, source)
			assert.False(t, LocalKeyAllowed())
			assert.NoFileExists(t, filepath.Join(dir, FileName))
		})
	}
}

func TestConcurrentFirstUseAgreesOnOneKey(t *testing.T) {
	node(t, "api,host", nil)
	const n = 12
	keys := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			reset() // each goroutine behaves like a separate process with a cold cache
			keys[i], _, _ = Resolve()
		}(i)
	}
	wg.Wait()
	for _, k := range keys {
		assert.NotEmpty(t, k)
	}
	final, _, _ := Resolve()
	reset()
	onDisk, _, _ := Resolve()
	assert.Equal(t, onDisk, final)
}

// The host module only exists on macOS (config.GetEnabledModules strips it elsewhere, even when listed), so a
// host-only node, the one shape that generates its own key, cannot be built on Linux or Windows.
func skipWithoutHostModule(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the host module, and so a host-only node, exists only on macOS")
	}
}
