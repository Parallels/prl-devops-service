package s3compatible

import (
	"fmt"
	"net/url"
	"strings"
)

// Profile names accepted in the `profile=` part of the connection string.
const (
	ProfileAuto    = "auto"
	ProfileGeneric = "generic"
	ProfileMinio   = "minio"
	ProfileR2      = "r2"
)

// profile holds the defaults for one family of S3 compatible services. Every
// value can still be overridden from the connection string; the profile only
// decides what happens when the operator says nothing.
//
// The services differ in the details the AWS SDK assumes it can take for
// granted: which region name they accept, whether buckets are addressed by path
// or by host, and whether they accept the request body being hashed into the
// signature. Cloudflare R2 rejects uploads signed that way with
// XAmzContentSHA256Mismatch, so its profile sends the payload unsigned over TLS.
type profile struct {
	name          string
	region        string
	pathStyle     bool
	unsignedBody  bool
	endpointHints []string
}

var profiles = map[string]profile{
	ProfileGeneric: {
		name:      ProfileGeneric,
		region:    "us-east-1",
		pathStyle: true,
	},
	ProfileMinio: {
		name:      ProfileMinio,
		region:    "us-east-1",
		pathStyle: true,
	},
	ProfileR2: {
		name:          ProfileR2,
		region:        "auto",
		pathStyle:     true,
		unsignedBody:  true,
		endpointHints: []string{".r2.cloudflarestorage.com"},
	},
}

// resolveProfile returns the profile to use. An explicit name wins; "auto" (or
// empty) picks a profile from the endpoint host and falls back to generic.
func resolveProfile(name string, endpoint string) (profile, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name != "" && name != ProfileAuto {
		p, ok := profiles[name]
		if !ok {
			return profile{}, fmt.Errorf("unknown s3-compatible profile %q, expected one of: auto, generic, minio, r2", name)
		}
		return p, nil
	}

	host := strings.ToLower(endpointHost(endpoint))
	for _, p := range profiles {
		for _, hint := range p.endpointHints {
			if strings.HasSuffix(host, hint) {
				return p, nil
			}
		}
	}
	return profiles[ProfileGeneric], nil
}

func endpointHost(endpoint string) string {
	if !strings.Contains(endpoint, "://") {
		endpoint = "//" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	return u.Hostname()
}
