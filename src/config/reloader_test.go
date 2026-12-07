package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"

	"github.com/stretchr/testify/require"
)

// File reload contract (task 05): candidates are vetted before anything is
// swapped; invalid content keeps the old snapshot; the report speaks in
// keys/tiers only and scrubs secret-looking values.

func newFileTestConfig(t *testing.T, yamlContent string) (*Config, string) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "prldevops_config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(yamlContent), 0o600))

	cfg := &Config{
		ctx:        basecontext.NewBaseContext(),
		fileFormat: "yaml",
		filename:   path,
		isLoaded:   true,
	}
	parsed, err := parseConfigContent([]byte(yamlContent), "yaml")
	require.NoError(t, err)
	cfg.config.Store(parsed)

	return cfg, path
}

func TestFileReloader_DetectsChangesAndClassifiesTiers(t *testing.T) {
	cfg, path := newFileTestConfig(t, "environment:\n  TLS_DISABLE_VALIDATION: \"false\"\n  DATABASE_FOLDER: /var/db\n")
	reloader := NewFileReloader(cfg)

	require.NoError(t, os.WriteFile(path, []byte(
		"environment:\n  TLS_DISABLE_VALIDATION: \"true\"\n  DATABASE_FOLDER: /var/db\n  API_PORT: \"9090\"\n  LOG_TO_FILE: \"true\"\n"), 0o600))

	report, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.NoError(t, err)
	require.True(t, report.Changed)

	tiers := map[string]ReloadTier{}
	for _, applied := range report.Applied {
		tiers[applied.Key] = applied.Tier
	}
	require.Equal(t, TierHot, tiers["TLS_DISABLE_VALIDATION"])
	require.Equal(t, TierSoftRestart, tiers["API_PORT"])
	require.Equal(t, TierProcessRestart, tiers["LOG_TO_FILE"])

	require.Contains(t, report.SoftRestarted, "API_PORT")
	require.Len(t, report.NeedsProcessRestart, 1)
	require.Equal(t, "LOG_TO_FILE", report.NeedsProcessRestart[0].Key)
	require.NotEmpty(t, report.NeedsProcessRestart[0].Reason)

	// Committed snapshot reflects the new file.
	require.Equal(t, "true", cfg.current().Environment["TLS_DISABLE_VALIDATION"])
}

func TestFileReloader_RemovedKeyIsAChange(t *testing.T) {
	cfg, path := newFileTestConfig(t, "environment:\n  URL_WHITELIST: \"https://a\"\n  BASE_URL: \"https://b\"\n")
	reloader := NewFileReloader(cfg)

	require.NoError(t, os.WriteFile(path, []byte("environment:\n  URL_WHITELIST: \"https://a\"\n"), 0o600))

	report, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.NoError(t, err)
	require.True(t, report.Changed)
	require.Len(t, report.Applied, 1)
	require.Equal(t, "BASE_URL", report.Applied[0].Key)
}

func TestFileReloader_HashGateSkipsUnchangedFile(t *testing.T) {
	cfg, _ := newFileTestConfig(t, "environment:\n  BASE_URL: \"https://b\"\n")
	reloader := NewFileReloader(cfg)

	// Prime: content equals the in-memory snapshot but lastHash is empty.
	first, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.NoError(t, err)
	require.False(t, first.Changed) // nothing differs from the snapshot

	second, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.NoError(t, err)
	require.False(t, second.Changed)
	require.Empty(t, second.Applied) // hash gate short-circuits before parse
}

func TestFileReloader_InvalidYamlKeepsOldConfig(t *testing.T) {
	cfg, path := newFileTestConfig(t, "environment:\n  BASE_URL: \"https://keep\"\n")
	reloader := NewFileReloader(cfg)

	require.NoError(t, os.WriteFile(path, []byte("environment:\n\tbroken: [unclosed\n"), 0o600))

	_, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "parsing configuration file")

	require.Equal(t, "https://keep", cfg.current().Environment["BASE_URL"])
	require.Contains(t, reloader.Status().LastReloadError, "parsing configuration file")
}

func TestFileReloader_InvalidValueVetoesWholeReload(t *testing.T) {
	cfg, path := newFileTestConfig(t, "environment:\n  BASE_URL: \"https://keep\"\n")
	reloader := NewFileReloader(cfg)

	// API_PORT is fine, TLS_DISABLE_VALIDATION is not: whole reload aborts.
	require.NoError(t, os.WriteFile(path, []byte(
		"environment:\n  API_PORT: \"9090\"\n  TLS_DISABLE_VALIDATION: \"maybe\"\n  BASE_URL: \"https://changed\"\n"), 0o600))

	report, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "config validation failed")
	require.NotEmpty(t, report.Errors)

	// Nothing was applied: even the valid keys wait for a clean candidate.
	require.Equal(t, "https://keep", cfg.current().Environment["BASE_URL"])
	_, present := cfg.current().Environment["API_PORT"]
	require.False(t, present)
}

func TestFileReloader_SecretValueRedactedInErrors(t *testing.T) {
	cfg, path := newFileTestConfig(t, "environment:\n  BASE_URL: \"https://keep\"\n")
	reloader := NewFileReloader(cfg)

	// SECURITY_PASSWORD_SALT_PASSWORD is validated as bool; the candidate is
	// not a bool, and the key name marks it secret — the message must not
	// echo the value.
	require.NoError(t, os.WriteFile(path, []byte(
		"environment:\n  SECURITY_PASSWORD_SALT_PASSWORD: \"s3cr3t-maybe\"\n"), 0o600))

	report, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.Error(t, err)
	require.NotEmpty(t, report.Errors)
	require.Contains(t, report.Errors[0], "details redacted")
	require.NotContains(t, report.Errors[0], "s3cr3t-maybe")
}

func TestFileReloader_DryRunChangesNothing(t *testing.T) {
	cfg, path := newFileTestConfig(t, "environment:\n  BASE_URL: \"https://keep\"\n")
	reloader := NewFileReloader(cfg)

	require.NoError(t, os.WriteFile(path, []byte(
		"environment:\n  BASE_URL: \"https://new\"\n  API_PORT: \"9090\"\n"), 0o600))

	report, err := reloader.Reload(basecontext.NewBaseContext(), true)
	require.NoError(t, err)
	require.True(t, report.Changed)
	require.Len(t, report.Applied, 2)

	require.Equal(t, "https://keep", cfg.current().Environment["BASE_URL"], "dry run must not swap the snapshot")

	// After the dry run, a real reload still sees the pending change (the
	// dry run must not prime the hash gate).
	second, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.NoError(t, err)
	require.True(t, second.Changed)
	require.Equal(t, "https://new", cfg.current().Environment["BASE_URL"])
}

func TestFileReloader_SubscriberSeesOldAndNewValues(t *testing.T) {
	cfg, path := newFileTestConfig(t, "environment:\n  TLS_DISABLE_VALIDATION: \"false\"\n")
	reloader := NewFileReloader(cfg)

	var gotOld, gotNew string
	calls := 0
	require.NoError(t, AttachSubscriber(constants.TLS_DISABLE_VALIDATION_ENV_VAR, func(oldValue, newValue string) error {
		gotOld, gotNew, calls = oldValue, newValue, calls+1
		return nil
	}))
	defer func() {
		require.NoError(t, AttachSubscriber(constants.TLS_DISABLE_VALIDATION_ENV_VAR, nil))
	}()

	require.NoError(t, os.WriteFile(path, []byte("environment:\n  TLS_DISABLE_VALIDATION: \"true\"\n"), 0o600))

	report, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, "false", gotOld)
	require.Equal(t, "true", gotNew)
	require.Empty(t, report.Errors)
}

func TestFileReloader_SubscriberFailureIsReportedNotFatal(t *testing.T) {
	cfg, path := newFileTestConfig(t, "environment:\n  TLS_DISABLE_VALIDATION: \"false\"\n")
	reloader := NewFileReloader(cfg)

	require.NoError(t, AttachSubscriber(constants.TLS_DISABLE_VALIDATION_ENV_VAR, func(_, _ string) error {
		return os.ErrInvalid
	}))
	defer func() {
		require.NoError(t, AttachSubscriber(constants.TLS_DISABLE_VALIDATION_ENV_VAR, nil))
	}()

	require.NoError(t, os.WriteFile(path, []byte("environment:\n  TLS_DISABLE_VALIDATION: \"true\"\n"), 0o600))

	report, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.NoError(t, err) // the swap happened; the failure is per-key
	require.Equal(t, "true", cfg.current().Environment["TLS_DISABLE_VALIDATION"])
	require.Len(t, report.Errors, 1)
	require.Contains(t, report.Errors[0], "subscriber for TLS_DISABLE_VALIDATION failed")
}

func TestFileReloader_ReverseProxyChangeIsSoftRestart(t *testing.T) {
	cfg, path := newFileTestConfig(t, "reverse_proxy:\n  port: \"8443\"\n")
	reloader := NewFileReloader(cfg)

	require.NoError(t, os.WriteFile(path, []byte("reverse_proxy:\n  port: \"9443\"\n"), 0o600))

	report, err := reloader.Reload(basecontext.NewBaseContext(), false)
	require.NoError(t, err)
	require.Contains(t, report.SoftRestarted, "reverse_proxy")
}

func TestAttachSubscriber_RejectsUnclassifiedKey(t *testing.T) {
	err := AttachSubscriber("SOMETHING_NOT_IN_THE_REGISTRY", nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not classified")
}

func TestConfigReloadInterval_DefaultsAndDisables(t *testing.T) {
	cfg := newTestConfig(nil)
	require.Equal(t, constants.DEFAULT_CONFIG_RELOAD_INTERVAL_SECONDS,
		int(cfg.ConfigReloadInterval().Seconds()))

	cfg = newTestConfig(map[string]string{constants.CONFIG_RELOAD_INTERVAL_SECONDS_ENV_VAR: "0"})
	require.Equal(t, time.Duration(0), cfg.ConfigReloadInterval())
}
