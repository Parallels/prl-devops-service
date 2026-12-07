package credentialkey_test

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/database"
	"github.com/Parallels/prl-devops-service/security/credentialkey"
	"github.com/stretchr/testify/assert"
)

// The key lives in the node's data folder, which database.DefaultDataFolder defines and this package cannot
// import. If the two ever drift, a node would look for its key somewhere its data is not.
func TestKeyLivesInTheDatabaseDataFolder(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the host module, and so a host-only node, exists only on macOS")
	}
	for _, folder := range []string{t.TempDir(), ""} { // set, then unset (home / service default)
		t.Setenv(constants.ENABLED_MODULES_ENV_VAR, "api,host")
		t.Setenv(constants.DATABASE_FOLDER_ENV_VAR, folder)
		t.Setenv(constants.ENCRYPTION_SECURITY_KEY_ENV_VAR, "")
		t.Setenv(constants.ENCRYPTION_AUTO_KEY_ENV_VAR, "")
		t.Setenv(constants.DB_TYPE_ENV_VAR, "")
		if folder == "" {
			// Do not create a key in the real home directory: only compare the resolved location.
			t.Setenv(constants.ENCRYPTION_AUTO_KEY_ENV_VAR, "false")
			assert.False(t, credentialkey.LocalKeyAllowed())
			continue
		}
		_, _, path := credentialkey.Resolve()
		assert.Equal(t, filepath.Join(database.DefaultDataFolder(), credentialkey.FileName), path)
	}
}
