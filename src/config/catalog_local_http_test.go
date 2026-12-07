package config

import (
	"path/filepath"
	"testing"

	"github.com/Parallels/prl-devops-service/constants"
	str "github.com/stretchr/testify/require"
)

// These three keys decide whether a node exposes multi-gigabyte machine images to
// the network, which directory that is, and how large a single upload may be.
// Every one of them fails quietly when wrong, so each is pinned: a default that
// leans the wrong way opens the endpoint, and a path taken literally can point the
// catalog at the whole filesystem.

func unsetCatalogLocalEnv(t *testing.T) {
	t.Helper()

	for _, key := range []string{
		constants.CatalogLocalHTTPEnabledEnvVar,
		constants.CatalogLocalPathEnvVar,
		constants.CatalogLocalMaxUploadMBEnvVar,
	} {
		unsetEnv(t, key)
	}
}

func TestCatalogLocalDefaults(t *testing.T) {
	unsetCatalogLocalEnv(t)
	cfg := seedCfg(t, nil)

	str.False(t, cfg.CatalogLocalHTTPEnabled(), "an upgrade must not open a new endpoint by itself")
	str.Empty(t, cfg.CatalogLocalPath(), "no directory is guessed for a node that was never told one")
	str.Equal(t, constants.DefaultCatalogLocalMaxUploadMB, cfg.CatalogLocalMaxUploadMB())
	str.EqualValues(t, int64(constants.DefaultCatalogLocalMaxUploadMB)*1024*1024, cfg.CatalogLocalMaxUploadBytes())
	str.Empty(t, cfg.CatalogLocalHTTPRoot(), "the endpoints exist only when both the switch and the directory are usable")
}

func TestCatalogLocalHTTPEnabled(t *testing.T) {
	for _, raw := range []string{"true", "1", "on", "yes", "Y", " Yes "} {
		unsetCatalogLocalEnv(t)
		cfg := seedCfg(t, map[string]string{constants.CatalogLocalHTTPEnabledEnvVar: raw})
		str.Truef(t, cfg.CatalogLocalHTTPEnabled(), "raw=%q", raw)
	}

	for _, raw := range []string{"false", "0", "off", "no", "", "garbage"} {
		unsetCatalogLocalEnv(t)
		cfg := seedCfg(t, map[string]string{constants.CatalogLocalHTTPEnabledEnvVar: raw})
		str.Falsef(t, cfg.CatalogLocalHTTPEnabled(), "raw=%q must not open the endpoint", raw)
	}
}

func TestCatalogLocalPath(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		expected string
	}{
		{name: "absolute", value: "/srv/catalog", expected: "/srv/catalog"},
		{name: "trailing separator stripped", value: "/srv/catalog/", expected: "/srv/catalog"},
		{name: "surrounding space trimmed", value: "  /srv/catalog  ", expected: "/srv/catalog"},
		{name: "inner double separator collapsed", value: "/srv//catalog", expected: "/srv/catalog"},
		{name: "relative refused", value: "catalog", expected: ""},
		{name: "relative with traversal refused", value: "../catalog", expected: ""},
		{name: "filesystem root refused", value: "/", expected: ""},
		{name: "empty", value: "", expected: ""},
		{name: "whitespace only", value: "   ", expected: ""},
	}

	for _, entry := range tests {
		t.Run(entry.name, func(t *testing.T) {
			unsetCatalogLocalEnv(t)
			cfg := seedCfg(t, map[string]string{constants.CatalogLocalPathEnvVar: entry.value})
			str.Equal(t, entry.expected, cfg.CatalogLocalPath())
		})
	}
}

func TestCatalogLocalMaxUpload(t *testing.T) {
	tests := []struct {
		name          string
		value         string
		expectedMB    int
		expectedBytes int64
	}{
		{name: "unset is the default", value: "", expectedMB: constants.DefaultCatalogLocalMaxUploadMB,
			expectedBytes: int64(constants.DefaultCatalogLocalMaxUploadMB) * 1024 * 1024},
		{name: "zero is uploads off, not the default", value: "0", expectedMB: 0, expectedBytes: 0},
		{name: "a real cap", value: "1024", expectedMB: 1024, expectedBytes: 1024 * 1024 * 1024},
		{name: "negative is a typo", value: "-5", expectedMB: constants.DefaultCatalogLocalMaxUploadMB,
			expectedBytes: int64(constants.DefaultCatalogLocalMaxUploadMB) * 1024 * 1024},
		{name: "past the ceiling is a typo", value: "999999999", expectedMB: constants.DefaultCatalogLocalMaxUploadMB,
			expectedBytes: int64(constants.DefaultCatalogLocalMaxUploadMB) * 1024 * 1024},
		{name: "not a number is a typo", value: "fifty", expectedMB: constants.DefaultCatalogLocalMaxUploadMB,
			expectedBytes: int64(constants.DefaultCatalogLocalMaxUploadMB) * 1024 * 1024},
	}

	for _, entry := range tests {
		t.Run(entry.name, func(t *testing.T) {
			unsetCatalogLocalEnv(t)
			cfg := seedCfg(t, map[string]string{constants.CatalogLocalMaxUploadMBEnvVar: entry.value})
			str.Equal(t, entry.expectedMB, cfg.CatalogLocalMaxUploadMB())
			str.EqualValues(t, entry.expectedBytes, cfg.CatalogLocalMaxUploadBytes())
		})
	}
}

func TestCatalogLocalHTTPRootNeedsBothHalves(t *testing.T) {
	absolute := filepath.Join(string(filepath.Separator), "srv", "catalog")

	unsetCatalogLocalEnv(t)
	str.Empty(t, seedCfg(t, map[string]string{constants.CatalogLocalPathEnvVar: absolute}).CatalogLocalHTTPRoot(),
		"a directory nobody asked to serve is not served")

	unsetCatalogLocalEnv(t)
	str.Empty(t, seedCfg(t, map[string]string{
		constants.CatalogLocalHTTPEnabledEnvVar: "true",
		constants.CatalogLocalPathEnvVar:        "catalog",
	}).CatalogLocalHTTPRoot(), "an enabled feature with an unusable directory registers nothing")

	unsetCatalogLocalEnv(t)
	str.Equal(t, absolute, seedCfg(t, map[string]string{
		constants.CatalogLocalHTTPEnabledEnvVar: "true",
		constants.CatalogLocalPathEnvVar:        absolute,
	}).CatalogLocalHTTPRoot())
}

// A stored setting has to win here the way it does everywhere else: an operator
// who turns this on from the console is choosing to expose images, and having the
// environment silently disagree would be the worst possible outcome.
func TestCatalogLocalSettingsOverrideWins(t *testing.T) {
	restore := SetOverrideResolver(nil)
	defer func() { SetOverrideResolver(restore) }()

	unsetCatalogLocalEnv(t)
	t.Setenv(constants.CatalogLocalHTTPEnabledEnvVar, "false")
	cfg := seedCfg(t, nil)

	str.False(t, cfg.CatalogLocalHTTPEnabled())

	SetOverrideResolver(func(key string) (string, bool) {
		if key == constants.CatalogLocalHTTPEnabledEnvVar {
			return "true", true
		}

		return "", false
	})
	str.True(t, cfg.CatalogLocalHTTPEnabled())

	// A resolver that does not know the key leaves the environment answering.
	SetOverrideResolver(func(string) (string, bool) { return "", false })
	str.False(t, cfg.CatalogLocalHTTPEnabled())
}
