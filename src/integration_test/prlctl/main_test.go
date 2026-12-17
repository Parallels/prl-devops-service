//go:build prlctl_integration

// Package prlctl_test runs the Parallels Desktop host service against a fake
// prlctl/prlsrvctl, end to end: argv built by the real helpers.Command,
// processes launched by the real process launcher, JSON decoded by the real
// models.
//
// These tests are gated behind the prlctl_integration tag because they spawn
// processes. `make test-prlctl` runs them; `make test` does not.
//
// They must not be parallelised: PATH, USER and the ParallelsService singleton
// are process-wide, and pdenv.Boot hands them to one test at a time.
package prlctl_test

import (
	"os"
	"testing"

	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
)

// TestMain is the entry point for both roles this binary plays: as a test
// binary it runs the suite, and as the fake CLI (re-executed by the shims with
// PRLCTL_FAKE_ROLE set) it answers prlctl and exits before any test runs.
func TestMain(m *testing.M) {
	fakeprlctl.Dispatch()
	os.Exit(m.Run())
}
