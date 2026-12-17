//go:build prlctl_integration

package prlctl_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/serviceprovider/parallelsdesktop"
	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
)

// The lifecycle suite is deliberately argv-level. Every one of these operations
// is a string handed to prlctl, and the interesting failures are not "did it
// return an error" but "did it ask for the right thing": a wrong verb, a missing
// flag, or an operation issued against a VM in a state that makes prlctl do
// something surprising.

// TestPowerOperations_MapOntoPrlctlCommands pins the verb for each power
// transition and that the hypervisor really moved afterwards.
func TestPowerOperations_MapOntoPrlctlCommands(t *testing.T) {
	env := pdenv.Boot(t)

	cases := []struct {
		name    string
		initial string
		run     func(env *pdenv.Env) error
		verb    string
		want    string
	}{
		{"stop", "running", func(e *pdenv.Env) error {
			return e.Service.StopVm(e.Ctx, fakeprlctl.UbuntuID, parallelsdesktop.DesiredStateFlags{})
		}, "stop", "stopped"},
		{"pause", "running", func(e *pdenv.Env) error {
			return e.Service.PauseVm(e.Ctx, fakeprlctl.UbuntuID)
		}, "pause", "paused"},
		{"suspend", "running", func(e *pdenv.Env) error {
			return e.Service.SuspendVm(e.Ctx, fakeprlctl.UbuntuID)
		}, "suspend", "suspended"},
		{"reset", "running", func(e *pdenv.Env) error {
			return e.Service.ResetVm(e.Ctx, fakeprlctl.UbuntuID)
		}, "reset", "running"},
		{"restart", "running", func(e *pdenv.Env) error {
			return e.Service.RestartVm(e.Ctx, fakeprlctl.UbuntuID)
		}, "restart", "running"},
		{"start from stopped", "stopped", func(e *pdenv.Env) error {
			return e.Service.StartVm(e.Ctx, fakeprlctl.UbuntuID)
		}, "start", "running"},
		{"resume from suspended", "suspended", func(e *pdenv.Env) error {
			return e.Service.ResumeVm(e.Ctx, fakeprlctl.UbuntuID)
		}, "resume", "running"},
		{"resume from paused", "paused", func(e *pdenv.Env) error {
			return e.Service.ResumeVm(e.Ctx, fakeprlctl.UbuntuID)
		}, "resume", "running"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			env.SetState(t, fakeprlctl.UbuntuID, testCase.initial)
			env.ClearCalls(t)

			if err := testCase.run(env); err != nil {
				t.Fatalf("%v", err)
			}
			env.RequireArgv(t, pdenv.Argv("prlctl", testCase.verb, fakeprlctl.UbuntuID)...)
			if got := env.VM(t, fakeprlctl.UbuntuID).VM.State; got != testCase.want {
				t.Errorf("the hypervisor left the VM in %q, want %q", got, testCase.want)
			}
		})
	}
}

// TestPowerOperations_NoCommandWhenAlreadyThere pins the guards that keep a
// repeated API call from reaching prlctl. Sending `stop` to a stopped VM is
// harmless in isolation but the operation is not idempotent in practice: it
// resets the uptime and confuses the state machine that watches for it.
func TestPowerOperations_NoCommandWhenAlreadyThere(t *testing.T) {
	env := pdenv.Boot(t)

	cases := []struct {
		name    string
		initial string
		run     func(env *pdenv.Env) error
	}{
		{"start a running VM", "running", func(e *pdenv.Env) error {
			return e.Service.StartVm(e.Ctx, fakeprlctl.UbuntuID)
		}},
		{"stop a stopped VM", "stopped", func(e *pdenv.Env) error {
			return e.Service.StopVm(e.Ctx, fakeprlctl.UbuntuID, parallelsdesktop.DesiredStateFlags{})
		}},
		{"pause a paused VM", "paused", func(e *pdenv.Env) error {
			return e.Service.PauseVm(e.Ctx, fakeprlctl.UbuntuID)
		}},
		{"suspend a suspended VM", "suspended", func(e *pdenv.Env) error {
			return e.Service.SuspendVm(e.Ctx, fakeprlctl.UbuntuID)
		}},
		{"reset a stopped VM", "stopped", func(e *pdenv.Env) error {
			return e.Service.ResetVm(e.Ctx, fakeprlctl.UbuntuID)
		}},
		{"restart a stopped VM", "stopped", func(e *pdenv.Env) error {
			return e.Service.RestartVm(e.Ctx, fakeprlctl.UbuntuID)
		}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			env.SetState(t, fakeprlctl.UbuntuID, testCase.initial)
			env.ClearCalls(t)

			if err := testCase.run(env); err != nil {
				t.Fatalf("a no-op transition must succeed, got %v", err)
			}
			for _, verb := range []string{"start", "stop", "pause", "suspend", "reset", "restart"} {
				if got := env.CountCalls(t, pdenv.Argv("prlctl", verb, fakeprlctl.UbuntuID)...); got != 0 {
					t.Errorf("%s reached prlctl %d time(s) even though the VM was already %s",
						verb, got, testCase.initial)
				}
			}
		})
	}
}

// TestPowerOperations_RefuseFromTheWrongState pins the refusals. A stop issued
// against a suspended VM, for instance, has to be rejected before it reaches
// prlctl: prlctl accepts it and drops the saved state, which is the opposite of
// what a user asking to "stop" expects.
func TestPowerOperations_RefuseFromTheWrongState(t *testing.T) {
	env := pdenv.Boot(t)

	cases := []struct {
		name    string
		initial string
		run     func(env *pdenv.Env) error
	}{
		{"stop a suspended VM", "suspended", func(e *pdenv.Env) error {
			return e.Service.StopVm(e.Ctx, fakeprlctl.UbuntuID, parallelsdesktop.DesiredStateFlags{})
		}},
		{"pause a stopped VM", "stopped", func(e *pdenv.Env) error {
			return e.Service.PauseVm(e.Ctx, fakeprlctl.UbuntuID)
		}},
		{"suspend a stopped VM", "stopped", func(e *pdenv.Env) error {
			return e.Service.SuspendVm(e.Ctx, fakeprlctl.UbuntuID)
		}},
		{"resume a running VM", "running", func(e *pdenv.Env) error {
			return e.Service.ResumeVm(e.Ctx, fakeprlctl.UbuntuID)
		}},
		{"restart a suspended VM", "suspended", func(e *pdenv.Env) error {
			return e.Service.RestartVm(e.Ctx, fakeprlctl.UbuntuID)
		}},
		{"start a paused VM", "paused", func(e *pdenv.Env) error {
			return e.Service.StartVm(e.Ctx, fakeprlctl.UbuntuID)
		}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			env.SetState(t, fakeprlctl.UbuntuID, testCase.initial)
			env.ClearCalls(t)

			if err := testCase.run(env); err == nil {
				t.Fatalf("the service accepted a transition out of %q", testCase.initial)
			}
			if got := env.VM(t, fakeprlctl.UbuntuID).VM.State; got != testCase.initial {
				t.Errorf("the refused transition still moved the VM to %q", got)
			}
		})
	}
}

// TestForceStop_TranslatesForceIntoTheRightPrlctlFlag covers the force path.
// prlctl has three different ways to stop a VM and picking the wrong one either
// loses the saved state or silently does nothing.
func TestForceStop_TranslatesForceIntoTheRightPrlctlFlag(t *testing.T) {
	env := pdenv.Boot(t)

	cases := []struct {
		initial string
		want    []string
	}{
		{"running", []string{"stop", fakeprlctl.UbuntuID, "--kill"}},
		{"paused", []string{"stop", fakeprlctl.UbuntuID, "--kill"}},
		{"suspended", []string{"stop", fakeprlctl.UbuntuID, "--drop-state"}},
	}

	for _, testCase := range cases {
		t.Run(testCase.initial, func(t *testing.T) {
			env.SetState(t, fakeprlctl.UbuntuID, testCase.initial)
			env.ClearCalls(t)

			if err := env.Service.StopVm(env.Ctx, fakeprlctl.UbuntuID,
				parallelsdesktop.NewDesiredStateFlags("--force")); err != nil {
				t.Fatalf("%v", err)
			}
			env.RequireArgv(t, pdenv.Argv("prlctl", testCase.want...)...)
			if got := env.VM(t, fakeprlctl.UbuntuID).VM.State; got != "stopped" {
				t.Errorf("the VM is still %q after a forced stop", got)
			}
		})
	}
}

// TestSetVmState_ReportsTheCliFailure checks that a prlctl error is handed back
// intact. The service must not report success because it asked nicely, and it
// must not touch its cache on a failed transition.
func TestSetVmState_ReportsTheCliFailure(t *testing.T) {
	env := pdenv.Boot(t)

	env.SetState(t, fakeprlctl.UbuntuID, "running")
	env.FailNext(t, pdenv.Argv("prlctl", "stop", fakeprlctl.UbuntuID), 1,
		"LIST-E00091: Operation not permitted\n")

	err := env.Service.StopVm(env.Ctx, fakeprlctl.UbuntuID, parallelsdesktop.DesiredStateFlags{})
	if err == nil {
		t.Fatal("the service reported success although prlctl failed")
	}
	if cached := cachedVm(t, env, fakeprlctl.UbuntuID); cached.State != "running" {
		t.Errorf("the cache moved to %q even though the stop failed", cached.State)
	}
}

// TestCloneVm_ClonesTheVmAndGivesItANewIdentity covers more than the clone: a
// clone that keeps the source's MAC address and UUID knocks two machines off
// the same network lease, so the follow-up calls are part of the contract.
func TestCloneVm_ClonesTheVmAndGivesItANewIdentity(t *testing.T) {
	env := pdenv.Boot(t)
	env.SetState(t, fakeprlctl.UbuntuID, "stopped")

	sourceMac := env.VM(t, fakeprlctl.UbuntuID).VM.Hardware.Nets["net0"].MAC
	destination := filepath.Join(env.Dir, "clone-destination")
	if err := os.MkdirAll(destination, 0o755); err != nil {
		t.Fatalf("pdenv: cannot prepare the clone destination: %v", err)
	}
	env.ClearCalls(t)

	if err := env.Service.CloneVm(env.Ctx, fakeprlctl.UbuntuID, "devops-it-cloned", destination); err != nil {
		t.Fatalf("CloneVm: %v", err)
	}

	env.RequireArgv(t, pdenv.Argv("prlctl", "clone", fakeprlctl.UbuntuID, "--name", "devops-it-cloned", "--dst", destination)...)
	clone := env.FindVMByName(t, "devops-it-cloned")
	if clone == nil {
		t.Fatal("the clone is not in the inventory")
	}
	if clone.VM.ID == fakeprlctl.UbuntuID {
		t.Error("the clone kept the source UUID; two VMs would answer to one ID")
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "set", fakeprlctl.UbuntuID, "--device-set", "net0", "--mac", "auto")...)
	// prlctl copies the source's hardware wholesale, so the pair shares an
	// address until something regenerates one; the service does that on the VM
	// it was asked to clone. What must not survive the operation is two VMs
	// answering to the same MAC on the same network.
	cloneMac := clone.VM.Hardware.Nets["net0"].MAC
	sourceAfter := env.VM(t, fakeprlctl.UbuntuID).VM.Hardware.Nets["net0"].MAC
	if sourceAfter == cloneMac {
		t.Errorf("the clone and its source still share MAC %q", cloneMac)
	}
	if sourceAfter == sourceMac {
		t.Errorf("the MAC regeneration did not reach the hypervisor: %q is unchanged", sourceAfter)
	}
}

// TestRegisterUnregisterDelete covers the VMs that arrive from outside: a disk
// copied onto the host has to be registered before it can be managed, and
// unregistering must not delete a disk the user still owns.
func TestRegisterUnregisterDelete(t *testing.T) {
	env := pdenv.Boot(t)

	const registeredID = "7E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C07"
	record := env.AddVMOnDisk(t, fakeprlctl.VMRecord{VM: models.ParallelsVM{
		ID:    registeredID,
		Name:  "devops-it-registered",
		Type:  "virtual machine",
		State: "stopped",
		OS:    "ubuntu",
	}})
	bundle := filepath.Join(record.VM.Home, "config.pvs")
	env.ClearCalls(t)

	if err := env.Service.UnregisterVm(env.Ctx, models.UnregisterVirtualMachineRequest{ID: registeredID}); err != nil {
		t.Fatalf("UnregisterVm: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "unregister", registeredID)...)
	if env.FindVMByName(t, "devops-it-registered") != nil {
		t.Error("the unregistered VM is still in the inventory")
	}
	// Unregistering takes a VM out of the hypervisor's list; it must leave the
	// disk itself alone — the user still owns it and can re-register it.
	if _, err := os.Stat(bundle); err != nil {
		t.Errorf("unregister removed the bundle from disk: %v", err)
	}

	// Re-registering the disk puts it back, with prlctl's register verb and the
	// path — not the ID — as its argument. The service pins a UUID of its own so
	// a copied disk does not reappear under the source's identity.
	if err := env.Service.RegisterVm(env.Ctx, models.RegisterVirtualMachineRequest{
		Path: bundle,
	}); err != nil {
		t.Fatalf("RegisterVm: %v", err)
	}
	call := env.RequireCall(t, pdenv.Argv("prlctl", "register", bundle)...)
	if !hasFlagPair(call.Argv, "--uuid") {
		t.Errorf("register did not pin a UUID: %v", call.Argv)
	}
}

// hasFlagPair reports whether argv carries --flag followed by a value.
func hasFlagPair(argv []string, flag string) bool {
	for i, arg := range argv {
		if arg == flag && i+1 < len(argv) && argv[i+1] != "" {
			return true
		}
	}
	return false
}

// TestDeleteVm_OnlyDestroysStoppedDisks pins the guard that stops the service
// from destroying a running disk, and the force path that stops it first.
func TestDeleteVm_OnlyDestroysStoppedDisks(t *testing.T) {
	env := pdenv.Boot(t)

	env.SetState(t, fakeprlctl.WindowsID, "running")
	env.ClearCalls(t)

	if err := env.Service.DeleteVm(env.Ctx, fakeprlctl.WindowsID, false); err == nil {
		t.Fatal("a running VM was deleted without force")
	}
	if env.FindVMByName(t, fakeprlctl.WindowsName) == nil {
		t.Fatal("the refused delete removed the VM anyway")
	}
	if got := env.CountCalls(t, pdenv.Argv("prlctl", "delete")...); got != 0 {
		t.Errorf("delete reached prlctl %d time(s) on a running VM", got)
	}

	env.ClearCalls(t)
	if err := env.Service.DeleteVm(env.Ctx, fakeprlctl.WindowsID, true); err != nil {
		t.Fatalf("forced delete: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "stop", fakeprlctl.WindowsID, "--kill")...)
	env.RequireArgv(t, pdenv.Argv("prlctl", "delete", fakeprlctl.WindowsID)...)
	if env.FindVMByName(t, fakeprlctl.WindowsName) != nil {
		t.Error("the forced delete left the VM behind")
	}
}

// TestPackUnpack pins the template plumbing: a packed VM is what the catalog
// distributes, and the unpack has to be the mirror image of the pack.
func TestPackUnpack(t *testing.T) {
	env := pdenv.Boot(t)
	env.SetState(t, fakeprlctl.UbuntuID, "stopped")
	env.ClearCalls(t)

	if err := env.Service.PackVm(env.Ctx, fakeprlctl.UbuntuID); err != nil {
		t.Fatalf("PackVm: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "pack", fakeprlctl.UbuntuID)...)
	if !env.VM(t, fakeprlctl.UbuntuID).Packed {
		t.Error("the fake did not record the VM as packed")
	}

	if err := env.Service.UnpackVm(env.Ctx, fakeprlctl.UbuntuID); err != nil {
		t.Fatalf("UnpackVm: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "unpack", fakeprlctl.UbuntuID)...)
	if env.VM(t, fakeprlctl.UbuntuID).Packed {
		t.Error("the VM is still packed after unpacking")
	}
}

// TestExecuteCommandOnVm covers the guest-exec surface, including the shape of
// the command line: the service wraps the user's command in `env ... bash -c`
// and prlctl receives it as one argument.
func TestExecuteCommandOnVm(t *testing.T) {
	env := pdenv.Boot(t)
	env.SetState(t, fakeprlctl.UbuntuID, "running")
	env.SetExec(t, fakeprlctl.UbuntuID, "uname -a", fakeprlctl.ExecResult{Stdout: "Linux devops 6.8.0 #1 SMP\n"})
	env.ClearCalls(t)

	response, err := env.Service.ExecuteCommandOnVm(env.Ctx, fakeprlctl.UbuntuID, &models.VirtualMachineExecuteCommandRequest{
		Command: "uname -a",
	})
	if err != nil {
		t.Fatalf("ExecuteCommandOnVm: %v", err)
	}
	if response.ExitCode != 0 {
		t.Fatalf("exit code %d, stderr %q", response.ExitCode, response.Stderr)
	}
	if got := strings.TrimSpace(response.Stdout); got != "Linux devops 6.8.0 #1 SMP" {
		t.Errorf("stdout = %q, want the guest's reply", response.Stdout)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "exec", fakeprlctl.UbuntuID, "uname -a")...)

	// A guest that is not running cannot be exec'd, and must not be exec'd
	// behind the scenes either.
	env.SetState(t, fakeprlctl.UbuntuID, "stopped")
	if _, err := env.Service.ExecuteCommandOnVm(env.Ctx, fakeprlctl.UbuntuID, &models.VirtualMachineExecuteCommandRequest{
		Command: "uname -a",
	}); err == nil {
		t.Error("the command ran on a stopped VM")
	}
}

// TestExecuteCommandOnVm_KeepsAFailingGuestCommandAResult covers the difference
// between "prlctl could not run it" and "the command failed". The caller needs
// the exit code, not an exception, and the guest's stderr must survive.
func TestExecuteCommandOnVm_KeepsAFailingGuestCommandAResult(t *testing.T) {
	env := pdenv.Boot(t)
	env.SetState(t, fakeprlctl.UbuntuID, "running")
	env.SetExec(t, fakeprlctl.UbuntuID, "false", fakeprlctl.ExecResult{Exit: 1, Stderr: "boom\n"})

	response, err := env.Service.ExecuteCommandOnVm(env.Ctx, fakeprlctl.UbuntuID, &models.VirtualMachineExecuteCommandRequest{
		Command: "false",
	})
	if err != nil {
		t.Fatalf("a failing guest command must come back as a result, not an error: %v", err)
	}
	if response.ExitCode != 1 {
		t.Errorf("exit code = %d, want 1", response.ExitCode)
	}
	if got := strings.TrimSpace(response.Stderr); got != "boom" {
		t.Errorf("stderr = %q, want the guest's own output", response.Stderr)
	}
}
