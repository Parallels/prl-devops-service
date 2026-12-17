//go:build prlctl_integration

package prlctl_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
)

// Capacity admission decides whether a user gets another VM or an error, and it
// is decided against the inventory prlctl reports — not against a mock. These
// tests boot the service with the limit configured and let the gates read the
// fake's host, so what is asserted is the combination that matters: the number
// counted from a real CLI listing, the reservation bookkeeping, and the command
// that is or is not issued.

// TestCapacity_CreateIsRefusedOnceTheHostIsFull is the headline gate. The limit is
// a hard cap the operator sets; a create that walks past it leaves the host
// overcommitted and every VM on it unusable.
func TestCapacity_CreateIsRefusedOnceTheHostIsFull(t *testing.T) {
	// The seeded host holds three VMs, which is also the configured cap.
	env := pdenv.Boot(t,
		pdenv.WithEnv(constants.MAX_VMS_PER_HOST_ENV_VAR, "3"),
	)

	release, err := env.Service.ReserveVmSlot(env.Ctx, "op-full")
	if err == nil {
		release()
		t.Fatal("a create was admitted onto a host that already holds its full complement of VMs")
	}
	if release != nil {
		release()
	}
	want := "host VM limit reached: current 3, pending 0, maximum 3 (mode any)"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("refusal = %q, want it to explain %q", err.Error(), want)
	}

	// One slot free is one slot free: the same host admits the next create.
	spare := pdenv.Boot(t,
		pdenv.WithEnv(constants.MAX_VMS_PER_HOST_ENV_VAR, "4"),
	)
	release, err = spare.Service.ReserveVmSlot(spare.Ctx, "op-roomy")
	if err != nil {
		t.Fatalf("a create was refused although a slot is free: %v", err)
	}
	if release == nil {
		t.Fatal("the admission came without a release func; the reservation would leak")
	}
	release()
}

// TestCapacity_StartIsRefusedOnceTheRunningLimitIsReached covers the "running"
// mode, which counts hypervisor slots rather than registrations. The distinction
// only shows up against a real inventory: a host with three VMs where one is
// running has room for two more starts in this mode and none in "any".
func TestCapacity_StartIsRefusedOnceTheRunningLimitIsReached(t *testing.T) {
	state := fakeprlctl.DefaultState()
	for i := range state.VMs {
		// The Windows guest is stopped, so it is a start candidate that does not
		// occupy a slot yet; the Ubuntu guest is the one that does.
		state.VMs[i].VM.User = ""
		if state.VMs[i].VM.ID == fakeprlctl.WindowsID {
			state.VMs[i].VM.State = "stopped"
		}
	}
	env := pdenv.Boot(t,
		pdenv.WithState(state),
		pdenv.WithEnv(constants.MAX_VMS_PER_HOST_ENV_VAR, "1"),
		pdenv.WithEnv(constants.MAX_VMS_PER_HOST_MODE_ENV_VAR, constants.MAX_VMS_PER_HOST_MODE_RUNNING),
	)

	err := env.Service.StartVm(env.Ctx, fakeprlctl.WindowsID)
	if err == nil {
		t.Fatal("a second VM was started although the running limit is one")
	}
	if !strings.Contains(err.Error(), "host VM limit reached") {
		t.Errorf("refusal = %q, want the capacity message rather than an opaque failure", err.Error())
	}
	// The point of the gate is that prlctl is never asked.
	env.ForbidCall(t, 2*time.Second, pdenv.Argv("prlctl", "start", fakeprlctl.WindowsID)...)
}

// TestCapacity_FailsClosedWhenTheInventoryCannotBeEnumerated pins the direction
// the gate fails in. If the host inventory cannot be read the limit cannot be
// measured, and an unmeasurable limit is an unlimited host: the create has to be
// refused, not waved through.
func TestCapacity_FailsClosedWhenTheInventoryCannotBeEnumerated(t *testing.T) {
	env := pdenv.Boot(t,
		pdenv.WithEnv(constants.MAX_VMS_PER_HOST_ENV_VAR, "10"),
	)

	env.FailNext(t, pdenv.Argv("prlctl", "list"), 1, "LIST-E00001: Unable to connect to the host\n")
	release, err := env.Service.ReserveVmSlot(env.Ctx, "op-blind")
	if err == nil {
		if release != nil {
			release()
		}
		t.Fatal("a create was admitted although the host inventory could not be read")
	}
	if !strings.Contains(err.Error(), "cannot verify host VM capacity") {
		t.Errorf("refusal = %q, want it to say the capacity could not be verified", err.Error())
	}
}

// TestCapacity_ReservationsAreHeldUntilTheOperationFinishes is the bookkeeping
// that makes the cap hold under a burst. Two creates racing for one free slot
// must produce one winner, and the loser's slot must become available again once
// the winner's operation is over — a reservation never released is a permanently
// lost slot.
func TestCapacity_ReservationsAreHeldUntilTheOperationFinishes(t *testing.T) {
	env := pdenv.Boot(t,
		pdenv.WithEnv(constants.MAX_VMS_PER_HOST_ENV_VAR, "4"),
	)

	first, err := env.Service.ReserveVmSlot(env.Ctx, "op-first")
	if err != nil {
		t.Fatalf("the first create was refused although one slot is free: %v", err)
	}
	// Three VMs on the host plus one reservation is at the cap: the second
	// concurrent create loses even though the inventory still says three.
	second, err := env.Service.ReserveVmSlot(env.Ctx, "op-second")
	if err == nil {
		if second != nil {
			second()
		}
		t.Fatal("two creates were admitted for one free slot")
	}

	first()
	third, err := env.Service.ReserveVmSlot(env.Ctx, "op-third")
	if err != nil {
		t.Fatalf("the slot released by the finished create was not given to the next one: %v", err)
	}
	third()
}

// TestCapacity_MacOsStartsNeedRoot pins the macOS gate. Unlike the per-host cap,
// this one counts VMs of every account on the machine, which a host service
// running as an ordinary user simply cannot enumerate; admitting a macOS start it
// could not count would put the whole machine's limit at the mercy of whoever
// happened to ask first.
func TestCapacity_MacOsStartsNeedRoot(t *testing.T) {
	env := pdenv.Boot(t)

	err := env.Service.StartVm(env.Ctx, fakeprlctl.MacID)
	if err == nil {
		t.Fatal("a macOS VM was started by a service that cannot enumerate the other users' VMs")
	}
	if !strings.Contains(err.Error(), "root") {
		t.Errorf("refusal = %q, want it to name the missing privilege", err.Error())
	}
	env.ForbidCall(t, 2*time.Second, pdenv.Argv("prlctl", "start", fakeprlctl.MacID)...)
}

// TestLicense_ComesFromTheServerCliAndIsCached pins both halves of the licence
// path: the command that asks Parallels, and the cache that stops every request
// from shelling out again. The licence is asked for on nearly every page of the
// console, so a cache that never fills turns browsing into a fork bomb.
func TestLicense_ComesFromTheServerCliAndIsCached(t *testing.T) {
	env := pdenv.Boot(t)
	env.ClearCalls(t)

	// The cached path on a cold cache has to go and ask, and fill the cache on
	// the way.
	licence, err := env.Service.GetCachedLicense()
	if err != nil {
		t.Fatalf("GetCachedLicense: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlsrvctl", "info", "--license", "--json")...)
	if !licence.IsActive() {
		t.Errorf("status = %q, want the active licence the host reports", licence.Status)
	}
	if licence.Edition != "business" || licence.Serial == "" || licence.UUID == "" {
		t.Errorf("the licence was not mapped through: %+v", licence)
	}
	if licence.IsTrialLicense() {
		t.Error("a paid licence was reported as a trial")
	}

	// Warm cache: no fork, however many times the console asks.
	env.ClearCalls(t)
	for i := 0; i < 3; i++ {
		if _, err := env.Service.GetCachedLicense(); err != nil {
			t.Fatalf("GetCachedLicense: %v", err)
		}
	}
	env.ForbidCall(t, 500*time.Millisecond, pdenv.Argv("prlsrvctl", "info", "--license")...)

	// The uncached path is the opposite by contract: it asks every time, which is
	// why the console uses the cached one.
	env.ClearCalls(t)
	if _, err := env.Service.GetLicense(); err != nil {
		t.Fatalf("GetLicense: %v", err)
	}
	if got := env.CountCalls(t, pdenv.Argv("prlsrvctl", "info", "--license", "--json")...); got != 1 {
		t.Errorf("GetLicense issued %d calls, want exactly one", got)
	}

	// And an explicit refresh goes back to the tool even with a warm cache.
	env.ClearCalls(t)
	if _, err := env.Service.RefreshLicense(); err != nil {
		t.Fatalf("RefreshLicense: %v", err)
	}
	if got := env.CountCalls(t, pdenv.Argv("prlsrvctl", "info", "--license", "--json")...); got != 1 {
		t.Errorf("a refresh issued %d calls, want exactly one", got)
	}
}

// TestLicense_TheEditionNoticeIsNotAnError covers a quirk of prlsrvctl: some
// editions print a sentence before the JSON. Stripping it is what keeps a
// perfectly licensed host from being reported as unlicensed.
func TestLicense_TheEditionNoticeIsNotAnError(t *testing.T) {
	env := pdenv.Boot(t)
	env.Reply(t, pdenv.Argv("prlsrvctl", "info", "--license"),
		"This feature is not available in this edition of Parallels Desktop. \n"+
			string(fakeprlctl.CanonicalLicense()))

	licence, err := env.Service.GetLicense()
	if err != nil {
		t.Fatalf("the edition notice was treated as a failure: %v", err)
	}
	if licence.Status != "ACTIVE" {
		t.Errorf("status = %q, want ACTIVE", licence.Status)
	}
}

// TestLicense_InstallAndDeactivationGoThroughTheServerCli pins the commands that
// change the licence. They are the ones a mistyped flag breaks silently: prlsrvctl
// accepts a key it does not understand and the console then reports a licence
// that is not there.
func TestLicense_InstallAndDeactivationGoThroughTheServerCli(t *testing.T) {
	env := pdenv.Boot(t)
	env.ClearCalls(t)

	if err := env.Service.InstallLicense("58-XXXXX-XXXXX-XXXXX-XXXXX", "", ""); err != nil {
		t.Fatalf("InstallLicense: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlsrvctl", "install-license", "-k", "58-XXXXX-XXXXX-XXXXX-XXXXX",
		"--activate-online-immediately")...)

	if err := env.Service.DeactivateLicense(); err != nil {
		t.Fatalf("DeactivateLicense: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlsrvctl", "deactivate-license", "--skip-network-errors")...)

	// A key with no licence key is refused before anything is run.
	env.ClearCalls(t)
	if err := env.Service.InstallLicense("", "", ""); err == nil {
		t.Error("an empty licence key was accepted")
	}
	env.ForbidCall(t, 500*time.Millisecond, pdenv.Argv("prlsrvctl", "install-license")...)
}
