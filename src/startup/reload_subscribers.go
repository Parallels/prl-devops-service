package startup

// Live-reload subscriber wiring (task 05). config owns the tier table but
// must not import the security packages (layering), so the S2 subscriber
// list — the startup-cached values that expose processEnvironmentVariables
// — is attached here, at the point in boot where those services exist.

import (
	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/restapi"
	bruteforceguard "github.com/Parallels/prl-devops-service/security/brute_force_guard"
	"github.com/Parallels/prl-devops-service/security/jwt"
	"github.com/Parallels/prl-devops-service/security/password"
)

func wireConfigReloadSubscribers(ctx basecontext.ApiContext) {
	attach := func(keys []string, refresh func() error) {
		for _, key := range keys {
			refreshFn := refresh
			if err := config.AttachSubscriber(key, func(_, _ string) error { return refreshFn() }); err != nil {
				ctx.LogErrorf("config reload subscriber for %s: %s", key, err.Error())
			}
		}
	}

	// S2 offenders table: these re-call processEnvironmentVariables on the
	// existing singletons (jwt keeps auto-generated signing material stable).
	attach([]string{
		constants.JWT_SIGN_ALGORITHM_ENV_VAR,
		constants.JWT_HMACS_SECRET_ENV_VAR,
		constants.JWT_PRIVATE_KEY_ENV_VAR,
		constants.JWT_DURATION_ENV_VAR,
	}, func() error { return jwt.Get().ReloadFromEnvironment() })

	attach([]string{
		constants.SECURITY_PASSWORD_MIN_PASSWORD_LENGTH_ENV_VAR,
		constants.SECURITY_PASSWORD_MAX_PASSWORD_LENGTH_ENV_VAR,
		constants.SECURITY_PASSWORD_REQUIRE_LOWERCASE_ENV_VAR,
		constants.SECURITY_PASSWORD_REQUIRE_UPPERCASE_ENV_VAR,
		constants.SECURITY_PASSWORD_REQUIRE_NUMBER_ENV_VAR,
		constants.SECURITY_PASSWORD_REQUIRE_SPECIAL_CHAR_ENV_VAR,
		constants.SECURITY_PASSWORD_SALT_PASSWORD_ENV_VAR,
	}, func() error { return password.Get().ReloadFromEnvironment() })

	attach([]string{
		constants.BRUTE_FORCE_MAX_LOGIN_ATTEMPTS_ENV_VAR,
		constants.BRUTE_FORCE_LOCKOUT_DURATION_ENV_VAR,
		constants.BRUTE_FORCE_INCREMENTAL_WAIT_ENV_VAR,
	}, func() error { bruteforceguard.Get().ReloadFromEnvironment(); return nil })

	// The certificate reloader cadence is Tier 1 too: the listener may not
	// exist yet at wiring time, so the closure resolves it lazily.
	attach([]string{constants.TLS_CERT_RELOAD_INTERVAL_ENV_VAR}, func() error {
		listener := restapi.Get()
		if listener == nil {
			return nil
		}
		if reloader := listener.CertReloader(); reloader != nil {
			reloader.SetInterval(config.Get().TlsCertReloadInterval())
		}

		return nil
	})
}
