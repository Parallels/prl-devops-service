package jwt

import (
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"

	"github.com/stretchr/testify/require"
)

// ReloadFromEnvironment contract (task 05): hot re-application of JWT_*
// settings without regenerating auto-generated signing material, and an
// all-or-nothing rollback when a re-read fails.

// clearJwtEnv neutralises the JWT_* variables this package's older tests
// leave behind (they use os.Setenv without cleanup).
func clearJwtEnv(t *testing.T) {
	t.Helper()

	for _, key := range []string{
		constants.JWT_SIGN_ALGORITHM_ENV_VAR,
		constants.JWT_HMACS_SECRET_ENV_VAR,
		constants.JWT_PRIVATE_KEY_ENV_VAR,
		constants.JWT_DURATION_ENV_VAR,
	} {
		t.Setenv(key, "")
	}
}

func TestReloadFromEnvironment_KeepsGeneratedSecretStable(t *testing.T) {
	clearJwtEnv(t)

	svc := New(basecontext.NewBaseContext())
	require.NotEmpty(t, svc.Options.Secret, "New() auto-generates an HMAC secret")

	before := svc.Options.Secret
	require.NoError(t, svc.ReloadFromEnvironment())
	require.Equal(t, before, svc.Options.Secret,
		"reload must not rotate an auto-generated secret: it would invalidate issued tokens")
}

func TestReloadFromEnvironment_PicksUpConfiguredValues(t *testing.T) {
	clearJwtEnv(t)
	t.Setenv(constants.JWT_HMACS_SECRET_ENV_VAR, "reloaded-secret")
	t.Setenv(constants.JWT_DURATION_ENV_VAR, "30m")

	svc := New(basecontext.NewBaseContext())
	require.Equal(t, "reloaded-secret", svc.Options.Secret)
	require.Equal(t, "30m", svc.Options.TokenDuration)

	t.Setenv(constants.JWT_HMACS_SECRET_ENV_VAR, "rotated-secret")
	t.Setenv(constants.JWT_DURATION_ENV_VAR, "1h")
	require.NoError(t, svc.ReloadFromEnvironment())
	require.Equal(t, "rotated-secret", svc.Options.Secret)
	require.Equal(t, "1h", svc.Options.TokenDuration)
}

func TestReloadFromEnvironment_RollsBackOnInvalidValue(t *testing.T) {
	clearJwtEnv(t)

	svc := New(basecontext.NewBaseContext())
	originalAlgorithm := svc.Options.Algorithm
	originalDuration := svc.Options.TokenDuration
	originalSecret := svc.Options.Secret

	t.Setenv(constants.JWT_SIGN_ALGORITHM_ENV_VAR, "ES256-not-supported")
	t.Setenv(constants.JWT_DURATION_ENV_VAR, "15m")

	err := svc.ReloadFromEnvironment()
	require.Error(t, err)
	require.Equal(t, originalAlgorithm, svc.Options.Algorithm)
	require.Equal(t, originalDuration, svc.Options.TokenDuration)
	require.Equal(t, originalSecret, svc.Options.Secret, "rollback must restore the previous options wholesale")
}
