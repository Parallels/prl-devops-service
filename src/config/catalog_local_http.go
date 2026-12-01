package config

// Getters for the local catalog served over HTTP (see constants/
// catalog_local_http.go for the keys). Posture copied from placement.go: a
// mis-typed value falls back to the default rather than silently removing a
// safeguard, and nothing here guesses a directory.

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/helpers"
)

// CatalogLocalHTTPEnabled reports whether this node serves catalog artifacts over
// HTTP. Off unless explicitly turned on, so an upgrade registers nothing new.
func (c *Config) CatalogLocalHTTPEnabled() bool {
	raw := strings.TrimSpace(strings.ToLower(c.GetKey(constants.CatalogLocalHTTPEnabledEnvVar)))
	if raw == "" {
		return constants.DefaultCatalogLocalHTTPEnabled
	}

	return helpers.StringToBool(raw)
}

// CatalogLocalPath returns the operator's catalog directory, cleaned and without
// a trailing separator — or "" when it is not usable.
//
// A relative value is refused rather than resolved against the working directory:
// which directory a node serves images from has to be a decision an operator made
// in one place, not an accident of where the process happened to start. Same
// reason the root must not be the filesystem root — a catalog pointed at / is a
// file-read primitive over the whole machine.
func (c *Config) CatalogLocalPath() string {
	raw := strings.TrimSpace(c.GetKey(constants.CatalogLocalPathEnvVar))
	if raw == "" {
		return ""
	}

	root := filepath.Clean(raw)
	if !filepath.IsAbs(root) {
		if c.ctx != nil {
			c.ctx.LogWarnf("%s must be an absolute path; ignoring %q", constants.CatalogLocalPathEnvVar, raw)
		}

		return ""
	}

	if filepath.Dir(root) == root {
		if c.ctx != nil {
			c.ctx.LogWarnf("%s must not be the filesystem root; ignoring %q", constants.CatalogLocalPathEnvVar, raw)
		}

		return ""
	}

	return root
}

// CatalogLocalMaxUploadMB returns the cap on one upload, in megabytes. Zero is a
// deliberate "uploads are off" and is preserved; anything else out of range is a
// typo and falls back to the default.
func (c *Config) CatalogLocalMaxUploadMB() int {
	raw := strings.TrimSpace(c.GetKey(constants.CatalogLocalMaxUploadMBEnvVar))
	if raw == "" {
		return constants.DefaultCatalogLocalMaxUploadMB
	}

	limit, err := strconv.Atoi(raw)
	if err != nil {
		if c.ctx != nil {
			c.ctx.LogWarnf("Invalid %s value %q; using %d MB instead",
				constants.CatalogLocalMaxUploadMBEnvVar, raw, constants.DefaultCatalogLocalMaxUploadMB)
		}

		return constants.DefaultCatalogLocalMaxUploadMB
	}

	if limit == 0 {
		return 0
	}

	if limit < 0 || limit > constants.MaxCatalogLocalMaxUploadMB {
		if c.ctx != nil {
			c.ctx.LogWarnf("Invalid %s value %d; using %d MB instead",
				constants.CatalogLocalMaxUploadMBEnvVar, limit, constants.DefaultCatalogLocalMaxUploadMB)
		}

		return constants.DefaultCatalogLocalMaxUploadMB
	}

	return limit
}

// CatalogLocalMaxUploadBytes is the same bound in bytes, which is what a request
// body is compared against. Overflow is impossible within the accepted range, but
// the multiplication is guarded rather than trusted: a cap that silently wraps to
// a small number would refuse every upload, and one that wraps to a large number
// would refuse none.
func (c *Config) CatalogLocalMaxUploadBytes() int64 {
	megabytes := c.CatalogLocalMaxUploadMB()
	if megabytes <= 0 {
		return int64(megabytes)
	}

	if int64(megabytes) > int64(1<<62)/1024/1024 {
		return int64(constants.MaxCatalogLocalMaxUploadMB) * 1024 * 1024
	}

	return int64(megabytes) * 1024 * 1024
}

// CatalogLocalHTTPRoot is the boot gate: the directory the endpoints will serve,
// or "" when this node should not have the endpoints at all.
//
// Both halves matter. Enabled with an unusable path registers nothing and says so
// once at startup, rather than mounting routes that 404 everything and leave an
// operator guessing whether the feature is on.
func (c *Config) CatalogLocalHTTPRoot() string {
	if !c.CatalogLocalHTTPEnabled() {
		return ""
	}

	return c.CatalogLocalPath()
}
