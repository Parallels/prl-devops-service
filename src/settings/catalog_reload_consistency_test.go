package settings

import (
	"testing"

	"github.com/Parallels/prl-devops-service/config"

	"github.com/stretchr/testify/require"
)

// The settings UI offers a restart only where one is genuinely needed. With
// live reload in place (task 05) the catalog's RequiresRestart flag must
// agree with the config reload tier: only Tier 3 keys (process restart) may
// flag the entry; hot and soft-restart keys must not.

func TestCatalog_RequiresRestartAgreesWithReloadTier(t *testing.T) {
	for _, definition := range Catalog() {
		entry, classified := config.LookupReloadEntry(definition.Key)
		if !classified {
			// Unclassified keys behave as hot no-ops; they must not claim a
			// restart is needed.
			require.Falsef(t, definition.RequiresRestart,
				"%s is unclassified (hot) but flagged RequiresRestart", definition.Key)
			continue
		}

		if definition.RequiresRestart {
			require.Equalf(t, config.TierProcessRestart, entry.Tier,
				"%s flagged RequiresRestart but tier is %s", definition.Key, entry.Tier)
		}
	}
}
