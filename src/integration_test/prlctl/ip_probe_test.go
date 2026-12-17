//go:build prlctl_integration

package prlctl_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
)

// The IP worker exists because prlctl lies about macOS guests: `prlctl list`
// reports no address, or a stale one, so the service has to ask the guest itself
// with `prlctl exec … ipconfig getifaddr`. The tests below drive that through
// the real trigger — a state-change event — and assert on the commands issued,
// the cache and the wire, rather than on the worker's internals.

// TestIpProbe_MacOsGuestIsAskedInsideTheGuest is the reason the worker exists:
// a running macOS VM whose address prlctl cannot report must be probed in the
// guest, and the answer must land in the cache and reach subscribed clients.
func TestIpProbe_MacOsGuestIsAskedInsideTheGuest(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")

	// The guest has an address; prlctl's own list still does not know it, which
	// is the whole point of the probe.
	env.SetIP(t, fakeprlctl.MacID, "10.211.55.99")
	// The call log is cleared before the state changes, so what is asserted is
	// the probe that the change caused and not one the start-up sweep had
	// already issued.
	env.ClearCalls(t)
	env.SetState(t, fakeprlctl.MacID, "running")

	env.WaitForCall(t, 30*time.Second,
		pdenv.Argv("prlctl", "exec", fakeprlctl.MacID, "ipconfig", "getifaddr", "en0")...)
	pdenv.WaitFor(t, 10*time.Second, "the probe result to reach the cache", func() bool {
		return cachedVm(t, env, fakeprlctl.MacID).InternalIpAddress == "10.211.55.99"
	})

	cached := cachedVm(t, env, fakeprlctl.MacID)
	if cached.InternalIpAddress != "10.211.55.99" {
		t.Fatalf("the cached address is %q after the probe, want the guest's answer", cached.InternalIpAddress)
	}
	if cached.IpStatus != "resolved" {
		t.Errorf("ip_status = %q, want resolved", cached.IpStatus)
	}
	// The structured address list is only rewritten where an entry already
	// exists; a guest prlctl never reported has none, and the flat field is what
	// the consumers read in that case. TestIpProbe_OverwritesTheStaleAddress…
	// covers the branch that does have an entry.

	// The desktop UI renders this address, so it has to be pushed, not polled.
	message := stream.Await(t, awaitEvent, "VM_UPDATED carrying the address", func(m models.EventMessage) bool {
		return vmUpdatedTo(m, fakeprlctl.MacID, "10.211.55.99")
	})
	var body models.VmUpdated
	pdenv.Body(t, message, &body)
	if body.NewVm.IpStatus != "resolved" {
		t.Errorf("the broadcast VM reports ip_status %q, want resolved", body.NewVm.IpStatus)
	}
}

// TestIpProbe_OverwritesTheStaleAddressPrlctlReports covers the other half of the
// reason the worker exists: prlctl does not merely omit the address of a macOS
// guest, it sometimes reports one the guest no longer has. The answer from
// inside the guest is authoritative and has to displace it in both places the
// address is carried — a UI reading the structured list would otherwise keep
// showing the dead address.
func TestIpProbe_OverwritesTheStaleAddressPrlctlReports(t *testing.T) {
	// The stale address has to be there from the start: the cache is primed from
	// the inventory at boot, and a later edit of the fake would leave the two
	// halves describing different machines.
	state := fakeprlctl.DefaultState()
	for i := range state.VMs {
		// Unowned records belong to the account the service boots as, which is
		// how a VM ends up visible to prlctl at all.
		state.VMs[i].VM.User = ""
		if state.VMs[i].VM.ID == fakeprlctl.MacID {
			state.VMs[i].VM.InternalIpAddress = "10.211.55.10"
			state.VMs[i].VM.NetworkInformation.IPAddresses = []models.NetworkInformationIPAddress{
				{Type: "ipv4", IP: "10.211.55.10"},
			}
		}
	}
	env := pdenv.Boot(t, pdenv.WithState(state))

	env.SetIP(t, fakeprlctl.MacID, "10.211.55.99")
	env.ClearCalls(t)
	env.SetState(t, fakeprlctl.MacID, "running")

	env.WaitForCall(t, 30*time.Second,
		pdenv.Argv("prlctl", "exec", fakeprlctl.MacID, "ipconfig", "getifaddr", "en0")...)
	pdenv.WaitFor(t, 10*time.Second, "the stale address to be replaced", func() bool {
		return cachedVm(t, env, fakeprlctl.MacID).InternalIpAddress == "10.211.55.99"
	})

	cached := cachedVm(t, env, fakeprlctl.MacID)
	reported := ""
	for _, address := range cached.NetworkInformation.IPAddresses {
		if strings.EqualFold(address.Type, "ipv4") {
			reported = address.IP
		}
	}
	if reported != "10.211.55.99" {
		t.Errorf("the address list still reports %q, want the guest's own answer", reported)
	}
}

// vmUpdatedTo matches a VM_UPDATED broadcast for a given VM carrying an address.
func vmUpdatedTo(message models.EventMessage, vmID, ip string) bool {
	if message.Message != "VM_UPDATED" {
		return false
	}
	var body models.VmUpdated
	if err := json.Unmarshal(mustJSON(message.Body), &body); err != nil {
		return false
	}
	return body.VmID == vmID && body.NewVm.InternalIpAddress == ip
}

func mustJSON(value interface{}) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return encoded
}

// TestIpProbe_DoesNotAskGuestsThatAlreadyHaveAnAddress pins the other half of the
// eligibility rule. Every probe is an exec into a running guest: probing a VM
// that already has an address is user-visible load on a machine the user is
// working in, for information nobody asked for.
func TestIpProbe_DoesNotAskGuestsThatAlreadyHaveAnAddress(t *testing.T) {
	env := pdenv.Boot(t)

	// Ubuntu is running and already has an address; Windows is paused, so there
	// is nobody to ask.
	env.ForbidCall(t, 3*time.Second, pdenv.Argv("prlctl", "exec")...)
	for _, vm := range cachedVms(t, env) {
		if vm.IpStatus == "resolving" {
			t.Errorf("%s (%s) was put into resolving although it is %s", vm.Name, vm.ID, vm.State)
		}
	}
}

// TestIpProbe_KeepsTryingUntilTheGuestAnswers covers the ladder. A freshly booted
// guest has no address for the first seconds of its life; giving up after one
// attempt would leave the UI showing "unknown" for a VM that is perfectly
// reachable a minute later.
func TestIpProbe_KeepsTryingUntilTheGuestAnswers(t *testing.T) {
	env := pdenv.Boot(t)

	env.SetIP(t, fakeprlctl.MacID, "")
	env.SetState(t, fakeprlctl.MacID, "running")

	// The first attempt is immediate and fails: the guest has no address yet.
	env.WaitForCall(t, 30*time.Second, pdenv.Argv("prlctl", "exec", fakeprlctl.MacID, "ipconfig", "getifaddr")...)
	if cached := cachedVm(t, env, fakeprlctl.MacID); cached.IpStatus == "resolved" {
		t.Fatal("the VM was marked resolved without an answer from the guest")
	}

	// The guest comes up. The worker is on a backoff ladder, so the next
	// attempt is not immediate — waiting it out is the point of the test.
	env.SetIP(t, fakeprlctl.MacID, "10.211.55.77")
	env.ClearCalls(t)
	env.WaitForCall(t, 40*time.Second, pdenv.Argv("prlctl", "exec", fakeprlctl.MacID, "ipconfig", "getifaddr")...)

	pdenv.WaitFor(t, 10*time.Second, "the second attempt to resolve the address", func() bool {
		return cachedVm(t, env, fakeprlctl.MacID).InternalIpAddress == "10.211.55.77"
	})
	if cached := cachedVm(t, env, fakeprlctl.MacID); cached.IpStatus != "resolved" {
		t.Errorf("ip_status = %q after resolving, want resolved", cached.IpStatus)
	}
}

// TestIpProbe_StopClearsTheResolutionAndKeepsTheAddress pins resetIpStatusForStop.
// A stopped VM's last known address is still worth displaying — it is where the
// user's SSH session was pointed — but presenting it as resolved invites them to
// connect to a machine that is off.
func TestIpProbe_StopClearsTheResolutionAndKeepsTheAddress(t *testing.T) {
	env := pdenv.Boot(t)

	env.SetIP(t, fakeprlctl.MacID, "10.211.55.44")
	env.SetState(t, fakeprlctl.MacID, "running")
	env.WaitForCall(t, 30*time.Second, pdenv.Argv("prlctl", "exec", fakeprlctl.MacID, "ipconfig", "getifaddr")...)
	pdenv.WaitFor(t, 10*time.Second, "the address to be resolved", func() bool {
		return cachedVm(t, env, fakeprlctl.MacID).IpStatus == "resolved"
	})

	env.SetState(t, fakeprlctl.MacID, "stopped")
	pdenv.WaitFor(t, 10*time.Second, "the resolution to be cleared on stop", func() bool {
		return cachedVm(t, env, fakeprlctl.MacID).IpStatus == ""
	})

	cached := cachedVm(t, env, fakeprlctl.MacID)
	if cached.InternalIpAddress != "10.211.55.44" {
		t.Errorf("the last known address was thrown away on stop: %q", cached.InternalIpAddress)
	}
}

// TestIpProbe_NotifyMissingIpsOnlyArmsGuestsThatNeedIt covers the start-up entry
// point. After an inventory scan the service hands the list it just saw to the
// worker so that guests which should have an address get one without waiting for
// an event. On a healthy host that list contains nothing worth probing, and the
// sweep must be silent — an exec storm into every running guest at start-up is
// user-visible. It also has to survive being handed a VM the service does not
// know.
func TestIpProbe_NotifyMissingIpsOnlyArmsGuestsThatNeedIt(t *testing.T) {
	env := pdenv.Boot(t)
	env.ClearCalls(t)

	// Ubuntu is running and has an address, Windows is paused, the macOS guest is
	// off: none of them is a candidate.
	env.Service.NotifyMissingIps(cachedVms(t, env))
	env.ForbidCall(t, 2*time.Second, pdenv.Argv("prlctl", "exec")...)

	// An unknown VM in the list is the caller's problem, not a crash.
	env.Service.NotifyMissingIps([]models.ParallelsVM{
		{ID: "00000000-0000-4000-8000-000000000000", Name: "ghost", State: "running"},
	})

	// And a candidate is probed: the macOS guest, running and without an address.
	env.SetIP(t, fakeprlctl.MacID, "10.211.55.66")
	env.ClearCalls(t)
	env.SetState(t, fakeprlctl.MacID, "running")
	env.Service.NotifyMissingIps([]models.ParallelsVM{cachedVm(t, env, fakeprlctl.MacID)})
	env.WaitForCall(t, 30*time.Second,
		pdenv.Argv("prlctl", "exec", fakeprlctl.MacID, "ipconfig", "getifaddr", "en0")...)
}
