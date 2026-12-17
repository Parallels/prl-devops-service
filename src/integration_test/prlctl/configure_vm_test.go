//go:build prlctl_integration

package prlctl_test

import (
	"testing"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
)

// ConfigureVm is the API surface behind every "change the VM's settings" call:
// the request is a list of operations, each belonging to a group, and each group
// turns into a specific prlctl command line. Those flag names are the contract
// with Parallels Desktop, so they are asserted literally — a typo here is a
// setting that silently never applies, or a VM that boots with the wrong disk.

func TestConfigureVm_TranslatesOperationGroupsToPrlctlFlags(t *testing.T) {
	env := pdenv.Boot(t)

	// CPU, memory and Rosetta are only configurable while the VM is off, and
	// the service enforces that before it reaches prlctl.
	env.SetState(t, fakeprlctl.UbuntuID, "stopped")
	env.ClearCalls(t)

	request := &models.VirtualMachineConfigRequest{
		Operations: []*models.VirtualMachineConfigRequestOperation{
			{Group: "cpu", Operation: "set", Value: "8"},
			{Group: "memory", Operation: "set", Value: "8192"},
			{Group: "boot-order", Operation: "boot-order", Value: "hdd0 cdrom0"},
			{Group: "efi-secure-boot", Operation: "efi-secure-boot", Value: "on"},
			{Group: "time", Operation: "time-sync", Value: "on"},
			{Group: "rosetta", Operation: "set", Value: "on"},
			{Group: "machine", Operation: "reset-uptime"},
			{Group: "cmd", Operation: "install-tools"},
			{Group: "device", Operation: "add", Value: "cdrom", Options: []*models.VirtualMachineConfigRequestOperationOption{
				{Flag: "image", Value: "/tmp/devops-it-disc.iso"},
			}},
			{Group: "shared-folder", Operation: "add", Value: "Shared", Options: []*models.VirtualMachineConfigRequestOperationOption{
				{Flag: "path", Value: "/Users/carlos/Shared"},
			}},
		},
	}

	if err := env.Service.ConfigureVm(env.Ctx, fakeprlctl.UbuntuID, request); err != nil {
		t.Fatalf("ConfigureVm: %v", err)
	}
	for _, op := range request.Operations {
		if op.Error != nil {
			t.Errorf("operation %s/%s failed: %v", op.Group, op.Operation, op.Error)
		}
	}

	// One call per operation, each with the flag prlctl actually documents.
	wantArgs := [][]string{
		{"set", fakeprlctl.UbuntuID, "--cpus", "8"},
		{"set", fakeprlctl.UbuntuID, "--memsize", "8192"},
		{"set", fakeprlctl.UbuntuID, "--device-bootorder", "hdd0 cdrom0"},
		{"set", fakeprlctl.UbuntuID, "--efi-secure-boot", "on"},
		{"set", fakeprlctl.UbuntuID, "--time-sync", "on"},
		{"set", fakeprlctl.UbuntuID, "--rosetta-linux", "on"},
		{"reset-uptime", fakeprlctl.UbuntuID},
		{"install-tools", fakeprlctl.UbuntuID},
		{"set", fakeprlctl.UbuntuID, "--device-add", "cdrom", "--image", "/tmp/devops-it-disc.iso"},
		{"set", fakeprlctl.UbuntuID, "--shf-host-add", "Shared", "--path", "/Users/carlos/Shared"},
	}
	for _, args := range wantArgs {
		env.RequireArgv(t, pdenv.Argv("prlctl", args...)...)
	}

	// The hypervisor applied what was asked, not just received it. The two
	// fields that matter most — sizing — are read back from the inventory.
	vm := env.VM(t, fakeprlctl.UbuntuID).VM
	if got := vm.Hardware.CPU.Cpus; got != 8 {
		t.Errorf("cpus = %d, want 8", got)
	}
	if got := vm.Hardware.Memory.Size; got != "8192" {
		t.Errorf("memory = %q, want 8192", got)
	}
	if got := vm.EFISecureBoot; got != "on" {
		t.Errorf("EFI Secure boot = %q, want on", got)
	}
	if got := vm.Advanced.RosettaLinux; got != "on" {
		t.Errorf("Rosetta Linux = %q, want on", got)
	}
	if _, ok := vm.Hardware.CdRoms["cdrom1"]; !ok {
		t.Errorf("the new cdrom is not in the hardware: %v", vm.Hardware.CdRoms)
	}
}

// TestConfigureVm_RoutesStateOperationsThroughThePowerGuards checks that the
// "state" group is not a back door: it goes through SetVmState, so the same
// transition rules apply as to the dedicated endpoints.
func TestConfigureVm_RoutesStateOperationsThroughThePowerGuards(t *testing.T) {
	env := pdenv.Boot(t)

	env.SetState(t, fakeprlctl.UbuntuID, "running")
	env.ClearCalls(t)

	if err := env.Service.ConfigureVm(env.Ctx, fakeprlctl.UbuntuID, &models.VirtualMachineConfigRequest{
		Operations: []*models.VirtualMachineConfigRequestOperation{
			{Group: "state", Operation: "stop"},
		},
	}); err != nil {
		t.Fatalf("ConfigureVm: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "stop", fakeprlctl.UbuntuID)...)

	// And a transition the guards reject never reaches prlctl.
	env.ClearCalls(t)
	err := env.Service.ConfigureVm(env.Ctx, fakeprlctl.UbuntuID, &models.VirtualMachineConfigRequest{
		Operations: []*models.VirtualMachineConfigRequestOperation{
			{Group: "state", Operation: "resume"},
		},
	})
	if err == nil {
		t.Fatal("resuming a running VM was accepted")
	}
	if got := env.CountCalls(t, pdenv.Argv("prlctl", "resume")...); got != 0 {
		t.Errorf("resume reached prlctl %d time(s)", got)
	}
}

// TestConfigureVm_KeepsGoingAfterAFailingOperation pins the batch behaviour. A
// request is a list of independent edits; abandoning the rest at the first
// failure would leave the VM half-configured with no indication of how far it
// got, so every operation is attempted and the first error is what surfaces.
func TestConfigureVm_KeepsGoingAfterAFailingOperation(t *testing.T) {
	env := pdenv.Boot(t)
	env.SetState(t, fakeprlctl.UbuntuID, "stopped")
	env.ClearCalls(t)

	request := &models.VirtualMachineConfigRequest{
		Operations: []*models.VirtualMachineConfigRequestOperation{
			// An operation the service itself rejects, before prlctl is called.
			{Group: "cpu", Operation: "not-a-real-operation", Value: "4"},
			{Group: "memory", Operation: "set", Value: "2048"},
		},
	}

	err := env.Service.ConfigureVm(env.Ctx, fakeprlctl.UbuntuID, request)
	if err == nil {
		t.Fatal("the batch reported success despite the failed operation")
	}
	if request.Operations[0].Error == nil {
		t.Error("the failing operation did not record its own error")
	}
	if request.Operations[1].Error != nil {
		t.Errorf("the healthy operation was blamed: %v", request.Operations[1].Error)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "set", fakeprlctl.UbuntuID, "--memsize", "2048")...)
}

// TestConfigureVm_RejectsAnUnknownGroup is the boundary case: a group the
// service does not know stops the batch outright, because guessing at what the
// caller meant is worse than refusing.
func TestConfigureVm_RejectsAnUnknownGroup(t *testing.T) {
	env := pdenv.Boot(t)
	env.ClearCalls(t)

	err := env.Service.ConfigureVm(env.Ctx, fakeprlctl.UbuntuID, &models.VirtualMachineConfigRequest{
		Operations: []*models.VirtualMachineConfigRequestOperation{
			{Group: "gravity", Operation: "set", Value: "9.8"},
			{Group: "memory", Operation: "set", Value: "1024"},
		},
	})
	if err == nil {
		t.Fatal("an unknown group was accepted")
	}
	if got := env.CountCalls(t, pdenv.Argv("prlctl", "set")...); got != 0 {
		t.Errorf("operations after the unknown group still reached prlctl %d time(s)", got)
	}
}

// TestConfigureVm_ReportsWhatPrlctlRefused covers the CLI's own refusals. prlctl
// says "Unknown option" with a code; the caller needs to see that, not a
// generic success, because these are the requests that look applied in the UI
// and never were.
func TestConfigureVm_ReportsWhatPrlctlRefused(t *testing.T) {
	env := pdenv.Boot(t)
	env.SetState(t, fakeprlctl.UbuntuID, "stopped")

	env.FailNext(t, pdenv.Argv("prlctl", "set", fakeprlctl.UbuntuID, "--memsize"), 1,
		"LIST-E00093: Unknown option --memsize\n")

	err := env.Service.ConfigureVm(env.Ctx, fakeprlctl.UbuntuID, &models.VirtualMachineConfigRequest{
		Operations: []*models.VirtualMachineConfigRequestOperation{
			{Group: "memory", Operation: "set", Value: "4096"},
		},
	})
	if err == nil {
		t.Fatal("prlctl's refusal was swallowed")
	}
	if got := env.VM(t, fakeprlctl.UbuntuID).VM.Hardware.Memory.Size; got == "4096" {
		t.Error("the memory was applied even though prlctl refused")
	}
}

// TestConfigureVm_RequiresAStoppedVmForHardwareEdits pins the guards themselves.
// Parallels rejects these while the guest is up, and a request that got through
// would be a silent no-op.
func TestConfigureVm_RequiresAStoppedVmForHardwareEdits(t *testing.T) {
	env := pdenv.Boot(t)
	env.SetState(t, fakeprlctl.UbuntuID, "running")
	env.ClearCalls(t)

	groups := []struct {
		group     string
		operation string
		value     string
	}{
		{"cpu", "set", "8"},
		{"memory", "set", "8192"},
		{"rosetta", "set", "on"},
	}

	for _, group := range groups {
		t.Run(group.group, func(t *testing.T) {
			err := env.Service.ConfigureVm(env.Ctx, fakeprlctl.UbuntuID, &models.VirtualMachineConfigRequest{
				Operations: []*models.VirtualMachineConfigRequestOperation{
					{Group: group.group, Operation: group.operation, Value: group.value},
				},
			})
			if err == nil {
				t.Fatalf("a %s edit was accepted on a running VM", group.group)
			}
			if got := env.CountCalls(t, pdenv.Argv("prlctl", "set")...); got != 0 {
				t.Errorf("the %s edit reached prlctl %d time(s) on a running VM", group.group, got)
			}
		})
	}
}
