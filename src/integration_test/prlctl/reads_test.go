//go:build prlctl_integration

package prlctl_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/serviceprovider/parallelsdesktop"
	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
)

// The read side of the service: the three ways a caller can ask what a VM is,
// which differ only in how much they trust the cache, plus the two that answer
// about the host. They are easy to write off as trivial, and they are where the
// cache and the hypervisor are allowed to disagree — so each one is asserted
// against both answers.

// TestGetVm_AnswersFromTheCacheWhileItHasTheMachine pins the cheap path: a VM the
// service already knows about is answered without forking the tool. A controller
// polling a VM would otherwise put a prlctl listing on the host every call.
func TestGetVm_AnswersFromTheCacheWhileItHasTheMachine(t *testing.T) {
	env := pdenv.Boot(t)
	env.ClearCalls(t)

	vm, err := env.Service.GetVm(env.Ctx, fakeprlctl.UbuntuID)
	if err != nil {
		t.Fatalf("GetVm: %v", err)
	}
	if vm.ID != fakeprlctl.UbuntuID || vm.Name != fakeprlctl.UbuntuName {
		t.Errorf("GetVm returned %+v, want %s (%s)", vm, fakeprlctl.UbuntuName, fakeprlctl.UbuntuID)
	}
	if vm.State != "running" {
		t.Errorf("state = %q, want running", vm.State)
	}
	env.ForbidCall(t, time.Second, "prlctl", "list", fakeprlctl.UbuntuID)
}

// TestGetVm_GoesToTheToolForAMachineTheCacheNeverSaw is the other half: a miss
// must fall through to the hypervisor rather than report that the machine does
// not exist. A VM registered from the desktop UI, or imported, arrives exactly
// this way.
func TestGetVm_GoesToTheToolForAMachineTheCacheNeverSaw(t *testing.T) {
	env := pdenv.Boot(t)
	record := fakeprlctl.VMRecord{VM: models.ParallelsVM{
		ID:    "1E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C56",
		Name:  "devops-it-late-arrival",
		State: "stopped",
		Type:  "virtual machine",
		OS:    "ubuntu",
	}}
	env.AddVM(t, record)

	vm, err := env.Service.GetVm(env.Ctx, record.VM.ID)
	if err != nil {
		t.Fatalf("GetVm for a machine that appeared after boot: %v", err)
	}
	if vm.Name != record.VM.Name {
		t.Errorf("GetVm returned %q, want the machine the tool reports", vm.Name)
	}
	env.WaitForCall(t, 5*time.Second, "prlctl", "list", record.VM.ID)
}

// TestGetVm_UnknownMachineIsAnError checks the shape of the negative answer. A
// miss must be an error a caller can branch on, not a nil VM and a nil error
// that the controller turns into a panic or a 200 with no body.
func TestGetVm_UnknownMachineIsAnError(t *testing.T) {
	env := pdenv.Boot(t)

	vm, err := env.Service.GetVm(env.Ctx, "1E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C99")
	if err == nil {
		t.Fatalf("GetVm on a machine that does not exist returned %+v and no error", vm)
	}
}

// TestGetVmLive_ReadsPastAStaleCache is the one that justifies having both
// methods. The cache says one thing because that is what the last event reported;
// the hypervisor has moved on. A live read has to report the hypervisor.
func TestGetVmLive_ReadsPastAStaleCache(t *testing.T) {
	env := pdenv.Boot(t)
	env.SetState(t, fakeprlctl.UbuntuID, "running")

	// The fake moves without telling anybody: no event is queued, so the cache
	// keeps saying running. That is precisely the disagreement a live read is
	// for.
	env.SetVMState(t, fakeprlctl.UbuntuID, "stopped")

	live, err := env.Service.GetVmLive(env.Ctx, fakeprlctl.UbuntuID)
	if err != nil {
		t.Fatalf("GetVmLive: %v", err)
	}
	if live.State != "stopped" {
		t.Errorf("the live read reported %q, but the hypervisor says stopped; the cache leaked into it",
			live.State)
	}
	if cached := cachedVm(t, env, fakeprlctl.UbuntuID); cached.State != "running" {
		t.Errorf("the cache should still say running in this scenario, it says %q", cached.State)
	}
}

// TestVmStatus_UsesTheShortFormListing pins the call the status endpoint makes:
// the short `-f` form, which is much cheaper than a full list and is what a UI
// polling every second can afford.
func TestVmStatus_UsesTheShortFormListing(t *testing.T) {
	env := pdenv.Boot(t)
	env.SetState(t, fakeprlctl.MacID, "running")
	env.SetIP(t, fakeprlctl.MacID, "10.211.55.98")
	env.ClearCalls(t)

	status, err := env.Service.VmStatus(env.Ctx, fakeprlctl.MacID)
	if err != nil {
		t.Fatalf("VmStatus: %v", err)
	}
	env.RequireArgv(t, "prlctl", "list", fakeprlctl.MacID, "-a", "-f", "--json")

	if status.UUID != fakeprlctl.MacID {
		t.Errorf("uuid = %q, want %s", status.UUID, fakeprlctl.MacID)
	}
	if !strings.EqualFold(status.Status, "running") {
		t.Errorf("status = %q, want running", status.Status)
	}
	if status.Name != fakeprlctl.MacName {
		t.Errorf("name = %q, want %q", status.Name, fakeprlctl.MacName)
	}
	if status.IPConfigured != "10.211.55.98" {
		t.Errorf("ip_configured = %q, want the address the guest reports", status.IPConfigured)
	}
}

// TestRenameVm_OnlyARestartedMachineCanBeRenamed pins the guard and the verb. A
// rename while the machine is live would rewrite the bundle under the
// hypervisor's feet, so it is refused before anything is executed; stopped, it is
// a plain `prlctl set --name`.
func TestRenameVm_OnlyARestartedMachineCanBeRenamed(t *testing.T) {
	env := pdenv.Boot(t)

	env.SetState(t, fakeprlctl.WindowsID, "running")
	err := env.Service.RenameVm(env.Ctx, models.RenameVirtualMachineRequest{
		ID:      fakeprlctl.WindowsID,
		NewName: "devops-it-renamed",
	})
	if err == nil {
		t.Fatal("a running machine was renamed; the hypervisor can be holding the bundle open")
	}
	if !strings.Contains(err.Error(), "stopped") {
		t.Errorf("RenameVm on a running VM failed with %q, want the refusal to say why", err)
	}
	env.ForbidCall(t, time.Second, "prlctl", "set", fakeprlctl.WindowsID, "--name")

	env.SetState(t, fakeprlctl.WindowsID, "stopped")
	if err := env.Service.RenameVm(env.Ctx, models.RenameVirtualMachineRequest{
		ID:          fakeprlctl.WindowsID,
		NewName:     "devops-it-renamed",
		Description: "renamed by the integration suite",
	}); err != nil {
		t.Fatalf("RenameVm on a stopped machine: %v", err)
	}
	env.RequireArgv(t, "prlctl", "set", fakeprlctl.WindowsID, "--name", "devops-it-renamed",
		"--description", "renamed by the integration suite")

	renamed := env.FindVMByName(t, "devops-it-renamed")
	if renamed == nil {
		t.Fatal("the tool did not rename the machine")
	}
	if renamed.VM.ID != fakeprlctl.WindowsID {
		t.Errorf("the renamed machine has id %s, the identifier must survive a rename", renamed.VM.ID)
	}
}

// TestHardwareUsage_CountsTheHostNotTheCache answers the question the orchestrator
// actually asks — how much of this host is spoken for — and pins that the answer
// comes from a fresh inventory, including the machines of other accounts when the
// service runs as root.
func TestHardwareUsage_CountsTheHostNotTheCache(t *testing.T) {
	env := pdenv.Boot(t)

	usage, err := env.Service.GetHardwareUsage(env.Ctx)
	if err != nil {
		t.Fatalf("GetHardwareUsage: %v", err)
	}
	// The seeded host has one running guest and two at rest. What is *in use* is
	// what the running one occupies; the rest is reserved but free.
	if usage.TotalInUse == nil || usage.TotalReserved == nil {
		t.Fatalf("the snapshot is missing its buckets: %+v", usage)
	}
	if usage.TotalInUse.LogicalCpuCount != 4 {
		t.Errorf("cpus in use = %d, want the 4 of the one running machine", usage.TotalInUse.LogicalCpuCount)
	}
	if usage.TotalReserved.LogicalCpuCount != 8 {
		t.Errorf("cpus reserved = %d, want the 4 + 4 of the two machines at rest", usage.TotalReserved.LogicalCpuCount)
	}
	// Megabytes as the service reports them: 4096Mb per guest, with whatever the
	// binary/decimal conversion lands on. Anything near it is a sane answer; zero
	// means the hardware section never reached the accumulator.
	if usage.TotalInUse.MemorySize < 4000 || usage.TotalInUse.MemorySize > 4300 {
		t.Errorf("memory in use = %v, want about the 4096 Mb of the running machine", usage.TotalInUse.MemorySize)
	}
	if usage.TotalInUse.DiskSize <= 0 {
		t.Errorf("disk in use = %v, want the running machine's disk accounted for", usage.TotalInUse.DiskSize)
	}
	// Running as an ordinary account, the service cannot enumerate every user, and
	// the answer has to say so rather than quietly under-counting.
	if usage.MacVMInventoryComplete == nil {
		t.Fatal("the inventory says nothing about being complete")
	}
	if *usage.MacVMInventoryComplete {
		t.Error("the inventory claims to cover every account while running as an ordinary user")
	}
}

// TestHardwareUsage_RefusesWhenTheInventoryFails pins the fail-closed rule: a host
// that cannot be counted must not publish a capacity snapshot, because the
// orchestrator would read an empty one as "all of it is free".
func TestHardwareUsage_RefusesWhenTheInventoryFails(t *testing.T) {
	env := pdenv.Boot(t)
	env.FailNext(t, []string{"prlctl", "list", "-a", "-i", "--json"}, 1,
		"LIST-E00001: prlctl is unhappy")

	usage, err := env.Service.GetHardwareUsage(env.Ctx)
	if err == nil {
		t.Fatalf("GetHardwareUsage returned %+v after the inventory failed; an empty snapshot overcommits the host", usage)
	}
	if usage != nil {
		t.Errorf("a failed inventory still returned a snapshot: %+v", usage)
	}
}

// TestCacheRefresh_ReconcilesWithTheHypervisorOnItsOwn covers the safety net: the
// periodic comparison that notices the cache and the hypervisor have drifted and
// re-reads. Without it, a lost event would be permanent.
func TestCacheRefresh_ReconcilesWithTheHypervisorOnItsOwn(t *testing.T) {
	// One second rather than the five-minute default, and the refresh worker left
	// running, which is what WithCacheRefresh is for.
	env := pdenv.Boot(t,
		pdenv.WithCacheRefresh(),
		pdenv.WithEnv("VM_CACHE_REFRESH_INTERVAL_SECONDS", "1"))

	// A machine appears on the host with no event: an import, a registration from
	// the desktop UI, anything that does not come through the service.
	record := fakeprlctl.VMRecord{VM: models.ParallelsVM{
		ID:    "1E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C55",
		Name:  "devops-it-imported",
		State: "stopped",
		Type:  "virtual machine",
		OS:    "ubuntu",
	}}
	env.AddVM(t, record)

	pdenv.WaitFor(t, 30*time.Second, "the periodic reconciliation to notice the imported machine",
		func() bool {
			for _, vm := range cachedVms(t, env) {
				if vm.ID == record.VM.ID {
					return true
				}
			}
			return false
		})
}

// TestDesiredStateFlags_ArePassedThroughToTheTool covers the flag carrier for the
// state verbs: a caller asking for a hard stop has to get --kill to prlctl, and
// nothing else, because the flags decide whether the guest is asked politely.
func TestDesiredStateFlags_ArePassedThroughToTheTool(t *testing.T) {
	env := pdenv.Boot(t)
	env.SetState(t, fakeprlctl.UbuntuID, "running")
	env.ClearCalls(t)

	flags := parallelsdesktop.NewDesiredStateFlags("--kill")
	if err := env.Service.StopVm(env.Ctx, fakeprlctl.UbuntuID, flags); err != nil {
		t.Fatalf("StopVm with --kill: %v", err)
	}
	env.WaitForCall(t, 10*time.Second,
		"prlctl", "stop", fakeprlctl.UbuntuID, "--kill")
}
