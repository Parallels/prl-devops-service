package config

// Registry completeness (task 05 acceptance): every environment-variable
// name declared in ../constants must carry a tier here. A new setting that
// skips classification fails this test — the table cannot silently drift
// (plan OQ6).

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReloadRegistry_CoversEveryConstantsKey(t *testing.T) {
	declared := declaredEnvVarConstants(t)
	require.NotEmpty(t, declared, "AST scan found no env var constants — the scan itself broke")

	missing := []string{}
	for name, value := range declared {
		if _, found := LookupReloadEntry(value); !found {
			if _, lowerFound := LookupReloadEntry(strings.ToLower(value)); !lowerFound {
				missing = append(missing, name+" ("+value+")")
			}
		}
	}
	require.Empty(t, missing, "constants without a reload tier — classify them in reload_registry.go")
}

// declaredEnvVarConstants collects the string values of every constant in
// the constants package whose name ends in _ENV_VAR / EnvVar or is the bare
// ORCHESTRATOR_PUBLIC_URL (the S2 universe: 88 + 11 + 1).
func declaredEnvVarConstants(t *testing.T) map[string]string {
	t.Helper()

	found := map[string]string{}
	fileSet := token.NewFileSet()

	packages, err := parser.ParseDir(fileSet, "../constants", nil, 0)
	require.NoError(t, err, "parsing ../constants")

	for _, pkg := range packages {
		for _, file := range pkg.Files {
			for _, decl := range file.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || gen.Tok != token.CONST {
					continue
				}
				for _, spec := range gen.Specs {
					valueSpec, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for index, name := range valueSpec.Names {
						if !isEnvVarName(name.Name) || index >= len(valueSpec.Values) {
							continue
						}
						literal, ok := valueSpec.Values[index].(*ast.BasicLit)
						if !ok || literal.Kind != token.STRING {
							continue
						}
						value, err := strconv.Unquote(literal.Value)
						require.NoError(t, err)
						found[name.Name] = value
					}
				}
			}
		}
	}

	return found
}

func isEnvVarName(name string) bool {
	return strings.HasSuffix(name, "_ENV_VAR") ||
		strings.HasSuffix(name, "EnvVar") ||
		name == "ORCHESTRATOR_PUBLIC_URL"
}

func TestLookupReload_UnknownKeyIsHotUnclassified(t *testing.T) {
	tier, classified := LookupReload("SOME_FREE_FORM_KEY")
	require.Equal(t, TierHot, tier)
	require.False(t, classified)
}

func TestLookupReload_CaseInsensitiveTableKeys(t *testing.T) {
	tier, classified := LookupReload("api_port")
	require.True(t, classified)
	require.Equal(t, TierSoftRestart, tier)
}

func TestReloadTier_String(t *testing.T) {
	require.Equal(t, "hot", TierHot.String())
	require.Equal(t, "soft_restart", TierSoftRestart.String())
	require.Equal(t, "process_restart", TierProcessRestart.String())
}
