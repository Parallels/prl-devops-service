package settings

import (
	"testing"

	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/data/models"
	str "github.com/stretchr/testify/require"
)

// The catalog is the only thing standing between the settings API and an operator
// writing an arbitrary key: a key that is not here cannot be stored, and a key
// that is here with the wrong type or the wrong restart flag is a lie told to the
// console. These three keys decide whether a node serves machine images over the
// network, so their definitions are pinned against the constants they claim to
// mirror.

func findDefinition(t *testing.T, key string) models.SettingDefinition {
	t.Helper()

	for _, definition := range Catalog() {
		if definition.Key == key {
			return definition
		}
	}

	t.Fatalf("setting %s is not catalogued, so it can never be configured", key)

	return models.SettingDefinition{}
}

func TestCatalogLocalHTTPKeysAreCatalogued(t *testing.T) {
	tests := []struct {
		key          string
		valueType    models.SettingValueType
		defaultValue string
	}{
		{key: constants.CatalogLocalHTTPEnabledEnvVar, valueType: models.SettingValueTypeBool,
			defaultValue: "false"},
		{key: constants.CatalogLocalPathEnvVar, valueType: models.SettingValueTypeString, defaultValue: ""},
		{key: constants.CatalogLocalMaxUploadMBEnvVar, valueType: models.SettingValueTypeInt,
			defaultValue: "51200"},
	}

	for _, entry := range tests {
		t.Run(entry.key, func(t *testing.T) {
			definition := findDefinition(t, entry.key)

			str.Equal(t, entry.valueType, definition.Type)
			str.Equal(t, entry.defaultValue, definition.DefaultValue,
				"the catalogued default has to be the compiled default, or the console shows an answer the code will not give")
			str.Equal(t, models.SettingAppliesToOrchestrator, definition.AppliesTo)
			str.True(t, definition.RequiresRestart,
				"these keys are read while the listener builds its routes; without a restart the console would promise a change that cannot happen")
			str.NotEmpty(t, definition.Description,
				"an operator setting this from the console has no source to read but this sentence")
		})
	}
}

// The defaults above are written as strings by hand. This is the cheap check that
// keeps them tied to the constants, which is the whole reason the placement keys
// take theirs from code.
func TestCatalogLocalHTTPDefaultsMatchConstants(t *testing.T) {
	str.Equal(t, "false", boolStr(constants.DefaultCatalogLocalHTTPEnabled))
	str.Equal(t, itoa(constants.DefaultCatalogLocalMaxUploadMB), findDefinition(t,
		constants.CatalogLocalMaxUploadMBEnvVar).DefaultValue)
}

// Two definitions of the same key would make the effective answer depend on
// iteration order.
func TestCatalogHasNoDuplicateKeys(t *testing.T) {
	seen := map[string]bool{}

	for _, definition := range Catalog() {
		str.Falsef(t, seen[definition.Key], "%s is catalogued twice", definition.Key)
		seen[definition.Key] = true
		str.NotEmptyf(t, definition.Key, "a definition without a key can never be read back")
	}
}
