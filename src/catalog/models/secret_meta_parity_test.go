package models

import (
	"testing"

	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/stretchr/testify/assert"
)

// What a log line masks must be exactly what is encrypted at rest: two copies of the rule would drift.
func TestSecretMetaKeyRuleMatchesTheOneEncryptedAtRest(t *testing.T) {
	for _, k := range []string{
		"secret_key", "access_key", "api_key", "SAS_TOKEN", "password", "credential_file", "signature", "sas",
		"bucket", "region", "endpoint", "container", "host", "port", "use_environment_authentication", "",
	} {
		assert.Equalf(t, isSecretMetaKey(k), data_models.IsSecretMetaKey(k), "key %q", k)
	}
}
