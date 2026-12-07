package config

import (
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/stretchr/testify/require"
)

func TestDrainTimeout(t *testing.T) {
	table := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{name: "default when unset", want: time.Duration(constants.DEFAULT_DRAIN_TIMEOUT_SECONDS) * time.Second},
		{name: "default when empty", value: "", want: 5 * time.Minute},
		{name: "explicit seconds", value: "30", want: 30 * time.Second},
		{name: "whitespace tolerated", value: " 45 ", want: 45 * time.Second},
		{name: "invalid falls back", value: "soon", want: 5 * time.Minute},
		{name: "zero disables wait", value: "0", want: 0},
		{name: "negative disables wait", value: "-5", want: 0},
	}

	for _, row := range table {
		t.Run(row.name, func(t *testing.T) {
			if row.value != "" || row.name == "default when empty" {
				t.Setenv(constants.DRAIN_TIMEOUT_ENV_VAR, row.value)
			}
			cfg := New(basecontext.NewRootBaseContext())
			require.Equal(t, row.want, cfg.DrainTimeout())
		})
	}
}
