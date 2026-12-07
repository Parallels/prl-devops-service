package config

import (
	"strconv"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/constants"
)

// DrainTimeout bounds how long a drained node waits for its running jobs to
// finish before a restart stops waiting (task 07). Read per call, so the
// tier-1 reload changes it live. DRAIN_TIMEOUT is seconds; unset, empty or
// invalid values fall back to the 5-minute default, and 0/negative disables
// the wait entirely (drain marks the node, the grace period is skipped).
func (c *Config) DrainTimeout() time.Duration {
	raw := strings.TrimSpace(c.GetKey(constants.DRAIN_TIMEOUT_ENV_VAR))
	if raw == "" {
		return time.Duration(constants.DEFAULT_DRAIN_TIMEOUT_SECONDS) * time.Second
	}

	seconds, err := strconv.Atoi(raw)
	if err != nil {
		return time.Duration(constants.DEFAULT_DRAIN_TIMEOUT_SECONDS) * time.Second
	}
	if seconds <= 0 {
		// Explicitly disabled: callers treat a non-positive timeout as "no
		// extra grace", distinct from "unset" which keeps the default.
		return 0
	}

	return time.Duration(seconds) * time.Second
}
