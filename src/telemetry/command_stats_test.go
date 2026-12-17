package telemetry

import (
	"errors"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/stretchr/testify/assert"
)

func TestParseTool(t *testing.T) {
	tests := []struct {
		name      string
		cmd       helpers.Command
		tool, sub string
		ok        bool
	}{
		{"plain", helpers.Command{Command: "prlctl", Args: []string{"list", "-a", "--json"}}, "prlctl", "list", true},
		{"full path", helpers.Command{Command: "/usr/local/bin/prlctl", Args: []string{"start", "my-secret-vm"}}, "prlctl", "start", true},
		{"sudo as user", helpers.Command{Command: "sudo", Args: []string{"-u", "alice", "prlctl", "stop", "vm"}}, "prlctl", "stop", true},
		{"unknown subcommand", helpers.Command{Command: "prlctl", Args: []string{"weird-thing", "x"}}, "prlctl", "other", true},
		{"flags first", helpers.Command{Command: "prlsrvctl", Args: []string{"--json", "info"}}, "prlsrvctl", "info", true},
		{"unlisted tool ignored", helpers.Command{Command: "rm", Args: []string{"-rf", "/x"}}, "", "", false},
		{"bare sudo ignored", helpers.Command{Command: "sudo", Args: []string{"-u", "alice"}}, "", "", false},
		{"sudo unlisted ignored", helpers.Command{Command: "sudo", Args: []string{"chflags", "nohidden", "/a"}}, "", "", false},
	}
	for _, tc := range tests {
		tool, sub, ok := parseTool(tc.cmd)
		assert.Equal(t, tc.ok, ok, tc.name)
		assert.Equal(t, tc.tool, tool, tc.name)
		assert.Equal(t, tc.sub, sub, tc.name)
	}
}

func TestObserveCommand_Outcomes(t *testing.T) {
	commandStats.drain()

	ObserveCommand(helpers.CommandObservation{Command: helpers.Command{Command: "prlctl", Args: []string{"list"}}, Duration: 20 * time.Millisecond})
	ObserveCommand(helpers.CommandObservation{
		Command:  helpers.Command{Command: "prlctl", Args: []string{"start", "vm-acme"}},
		Duration: time.Second, ExitCode: 255,
		Err: errors.New("Failed to start VM acme at /Users/bob: timed out waiting"),
	})
	ObserveCommand(helpers.CommandObservation{Command: helpers.Command{Command: "prlctl", Args: []string{"exec", "vm"}}, TimedOut: true, ExitCode: -1, Err: errors.New("signal: killed")})
	ObserveCommand(helpers.CommandObservation{Command: helpers.Command{Command: "prlctl", Args: []string{"list"}}, ExitCode: -1, Err: errors.New(`exec: "prlctl": executable file not found in $PATH`)})
	ObserveCommand(helpers.CommandObservation{Command: helpers.Command{Command: "ls"}})

	got := map[commandStatKey]int{}
	for _, s := range commandStats.drain() {
		got[s.key] = s.count
	}
	assert.Equal(t, 1, got[commandStatKey{Tool: "prlctl", Subcommand: "list", Outcome: "ok", Kind: "none"}])
	assert.Equal(t, 1, got[commandStatKey{Tool: "prlctl", Subcommand: "start", Outcome: "error", Kind: "timeout", ExitCode: 255}])
	assert.Equal(t, 1, got[commandStatKey{Tool: "prlctl", Subcommand: "exec", Outcome: "timeout", Kind: "timeout", ExitCode: -1}])
	assert.Equal(t, 1, got[commandStatKey{Tool: "prlctl", Subcommand: "list", Outcome: "error", Kind: ErrorKindNotInstalled, ExitCode: -1}])
	assert.Len(t, got, 4, "unlisted tools are not recorded")
}
