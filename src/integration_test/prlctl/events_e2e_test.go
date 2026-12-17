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

// The events suite drives the whole pipeline: the fake's monitor-events stream,
// the service's reader goroutine, its cache, and the event emitter's WebSocket.
// Nothing here pokes at internals — events go in through the CLI, assertions
// come out through the cache and the wire, which is the only way to catch the
// class of bug where the reader decodes fine but nobody is told.
//
// These tests share one process-global fake, PATH and event emitter, so they
// must not run in parallel.

// awaitEvent is how long a test waits for an event to travel from the fake
// through the reader and the emitter into the WebSocket. The pipeline itself is
// sub-millisecond; the budget covers the PTY handoff and the emitter queue.
const awaitEvent = 15 * time.Second

// TestEventStateChange_ReachesTheCacheAndTheWire is the headline case: a state
// change reported by monitor-events must update the cached VM immediately and
// tell every subscribed client, without anybody asking for a refresh.
func TestEventStateChange_ReachesTheCacheAndTheWire(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")

	// The hypervisor changed the state and is reporting it; both halves have to
	// move together or the test would describe a machine that does not exist.
	env.SetVMState(t, fakeprlctl.UbuntuID, "stopped")
	env.QueueStateEvent(t, fakeprlctl.UbuntuID, "stopped")

	message := stream.Await(t, awaitEvent, "VM_STATE_CHANGED", func(m models.EventMessage) bool {
		return m.Message == "VM_STATE_CHANGED"
	})
	if m := stateChangeBody(t, message); m.VmID != fakeprlctl.UbuntuID ||
		m.PreviousState != "running" || m.CurrentState != "stopped" {
		t.Errorf("VM_STATE_CHANGED body = %+v, want running -> stopped for %s", m, fakeprlctl.UbuntuID)
	}
	if message.Type != "pdfm" {
		t.Errorf("event_type = %q, want pdfm", message.Type)
	}

	cached := cachedVm(t, env, fakeprlctl.UbuntuID)
	if cached.State != "stopped" {
		t.Errorf("the cache still says %q after the event", cached.State)
	}
}

// TestEventStateChange_IsIgnoredWhenNothingChanged pins the early return. A
// redundant event must not fan out to clients: the desktop UI reacts to these
// by re-rendering the VM list, and a chatty monitor would make it flicker.
func TestEventStateChange_IsIgnoredWhenNothingChanged(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")

	// The ubuntu fixture is already running, and running is what the fake will
	// be told about.
	env.QueueStateEvent(t, fakeprlctl.UbuntuID, "running")

	stream.AwaitNone(t, 3*time.Second, "a state change to the state it already had", func(m models.EventMessage) bool {
		if m.Message != "VM_STATE_CHANGED" {
			return false
		}
		body := stateChangeBody(t, m)
		return body.VmID == fakeprlctl.UbuntuID
	})
}

// TestEventStateChange_UnknownVmFallsBackToFullSync covers the missed-event
// recovery. If the monitor told us about a VM the cache has never seen, the
// service cannot patch what it does not have, so it must queue a real sync.
func TestEventStateChange_UnknownVmFallsBackToFullSync(t *testing.T) {
	env := pdenv.Boot(t)

	const stranger = "5E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C05"
	env.QueueStateEvent(t, stranger, "running")

	// The debounce worker wakes on a one-second ticker and the sync is a
	// per-VM list, so poll rather than assert immediately.
	pdenv.WaitFor(t, 20*time.Second, "the unknown VM to be looked up", func() bool {
		return env.CountCalls(t, pdenv.Argv("prlctl", "list", stranger)...) > 0
	})
}

// TestEventVmAdded_FetchesTheVmAndBroadcastsIt proves that a VM created outside
// DevOps — a user pressing the "+ New VM" button in Parallels Desktop — shows
// up without a restart or a manual refresh.
func TestEventVmAdded_FetchesTheVmAndBroadcastsIt(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")

	const newID = "6E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C06"
	env.AddVM(t, fakeprlctl.VMRecord{
		VM: models.ParallelsVM{
			ID:          newID,
			Name:        "devops-it-added",
			Type:        "virtual machine",
			State:       "stopped",
			OS:          "ubuntu",
			Home:        "/Users/carlos/Parallels/Added",
			GuestTools:  models.GuestTools{State: "ok"},
			Hardware:    fakeprlctl.CanonicalVM().Hardware,
			Description: "created by the user",
		},
	})
	env.QueueEvent(t, newID, "vm_added", nil)

	message := stream.Await(t, awaitEvent, "VM_ADDED", func(m models.EventMessage) bool {
		return m.Message == "VM_ADDED"
	})
	var added models.VmAdded
	pdenv.Body(t, message, &added)
	if added.VmID != newID {
		t.Errorf("VM_ADDED vm_id = %q, want %q", added.VmID, newID)
	}
	if added.NewVm.Name != "devops-it-added" {
		t.Errorf("VM_ADDED carried the whole record but the wrong one: %q", added.NewVm.Name)
	}
	if added.NewVm.Description != "created by the user" {
		t.Errorf("VM_ADDED body lost the description: %+v", added.NewVm)
	}

	// The client was told, and the cache now agrees: a follow-up list finds it
	// without another bulk fetch.
	if cached := cachedVm(t, env, newID); cached.Name != "devops-it-added" {
		t.Errorf("the new VM is not in the cache: %+v", cached)
	}
}

// TestEventVmRemoved_EvictsTheCache is the mirror case. A stale entry is worse
// than a missing one: the UI offers actions against a VM that is gone, and the
// first click is an error.
func TestEventVmRemoved_EvictsTheCache(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")

	if _, err := env.Service.GetCachedVms(env.Ctx, ""); err != nil {
		t.Fatalf("GetCachedVms: %v", err)
	}
	if len(cachedVms(t, env)) != 3 {
		t.Fatalf("the cache did not start with the three fixtures: %+v", cachedVms(t, env))
	}

	env.RemoveVM(t, fakeprlctl.WindowsID)
	env.QueueEvent(t, fakeprlctl.WindowsID, "vm_deleted", nil)

	message := stream.Await(t, awaitEvent, "VM_REMOVED", func(m models.EventMessage) bool {
		return m.Message == "VM_REMOVED"
	})
	var removed models.VmRemoved
	pdenv.Body(t, message, &removed)
	if removed.VmID != fakeprlctl.WindowsID {
		t.Errorf("VM_REMOVED vm_id = %q, want %q", removed.VmID, fakeprlctl.WindowsID)
	}

	pdenv.WaitFor(t, 10*time.Second, "the removed VM to leave the cache", func() bool {
		for _, vm := range cachedVms(t, env) {
			if vm.ID == fakeprlctl.WindowsID {
				return false
			}
		}
		return true
	})
}

// TestEventConfigChanged_TriggersTheDebouncedSync covers the path every config
// edit takes when it is made in Parallels Desktop instead of through the API:
// the event only names the VM, so the service has to go and fetch the truth.
func TestEventConfigChanged_TriggersTheDebouncedSync(t *testing.T) {
	env := pdenv.Boot(t)

	// The boot priming counts as a sync, and a VM synced in the last couple of
	// seconds is deliberately not synced again. Waiting past that window keeps
	// the test about the event rather than about racing the cooldown.
	time.Sleep(3 * time.Second)
	env.ClearCalls(t)

	env.QueueEvent(t, fakeprlctl.UbuntuID, "vm_config_changed", nil)

	pdenv.WaitFor(t, 20*time.Second, "the debounced sync of the configured VM", func() bool {
		return env.CountCalls(t, pdenv.Argv("prlctl", "list", fakeprlctl.UbuntuID, "-a", "-i", "--json")...) > 0
	})

	// And the fetched record is the one that lands in the cache.
	if cached := cachedVm(t, env, fakeprlctl.UbuntuID); cached.Hardware.CPU.Cpus <= 0 {
		t.Errorf("the synced VM lost its hardware: %+v", cached)
	}
}

// TestEventToolsStateChanged_ArmsTheIpProbe is why a tools event matters at all:
// a macOS guest only reports its address through prlctl exec, and that is worth
// doing as soon as the tools say they are up.
func TestEventToolsStateChanged_ArmsTheIpProbe(t *testing.T) {
	env := pdenv.Boot(t)

	// A running macOS guest with working tools and no address is exactly the
	// eligible shape; the fixture starts stopped, so the hypervisor has to
	// boot it first.
	env.UpdateVM(t, fakeprlctl.MacID, func(record *fakeprlctl.VMRecord) {
		record.VM.State = "running"
		record.VM.GuestTools.State = "ok"
		record.VM.InternalIpAddress = ""
	})

	// The probe asks the guest for its address; answer it before arming, so
	// the first attempt succeeds instead of falling into the ten-second retry
	// ladder.
	env.Reply(t, pdenv.Argv("prlctl", "exec", fakeprlctl.MacID), "10.211.55.99\n")

	// A macOS guest coming up really does produce both events, and the state
	// change has to come first: the probe only arms for a VM the cache
	// believes is running, and the state change is what puts it there.
	env.QueueStateEvent(t, fakeprlctl.MacID, "running")
	env.QueueEvent(t, fakeprlctl.MacID, "vm_tools_state_changed", nil)

	env.WaitForCall(t, 15*time.Second, pdenv.Argv("prlctl", "exec", fakeprlctl.MacID)...)

	pdenv.WaitFor(t, 15*time.Second, "the resolved address to reach the cache", func() bool {
		return cachedVm(t, env, fakeprlctl.MacID).InternalIpAddress == "10.211.55.99"
	})
}

// TestEventUnknown_LeavesTheStreamUsable proves the reader survives garbage. It
// must neither broadcast nor die: a dropped reader means the host goes blind
// until the process restarts.
func TestEventUnknown_LeavesTheStreamUsable(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")

	env.QueueEvent(t, fakeprlctl.UbuntuID, "vm_did_something_silly", map[string]interface{}{
		"brand new field": "the service has never seen this",
	})
	// Follow it with something real: if the reader died on the unknown event,
	// this second one never arrives.
	env.SetVMState(t, fakeprlctl.UbuntuID, "suspended")
	env.QueueStateEvent(t, fakeprlctl.UbuntuID, "suspended")

	stream.Await(t, awaitEvent, "the event after the unknown one", func(m models.EventMessage) bool {
		return m.Message == "VM_STATE_CHANGED"
	})
	stream.AwaitNone(t, 2*time.Second, "a broadcast for the unknown event", func(m models.EventMessage) bool {
		return strings.Contains(m.Message, "silly")
	})
}

// TestEventFilter_OnlySeesItsOwnUsersVMs is the multi-user guarantee. The
// service starts one monitor-events per Parallels user and each account's
// monitor only reports that account's VMs; leaking another user's events would
// put their VM names on this user's dashboard.
func TestEventFilter_OnlySeesItsOwnUsersVMs(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")

	// An event belonging to somebody else. The fake drops it the way the real
	// monitor would, so nothing reaches the service at all.
	if err := fakeprlctl.QueueStateEvent(env.EventsPath, "someone-else", fakeprlctl.UbuntuID, "stopped"); err != nil {
		t.Fatal(err)
	}
	stream.AwaitNone(t, 3*time.Second, "another user's event", func(m models.EventMessage) bool {
		return m.Message == "VM_STATE_CHANGED"
	})

	env.QueueStateEvent(t, fakeprlctl.UbuntuID, "stopped")
	stream.Await(t, awaitEvent, "our own event", func(m models.EventMessage) bool {
		return m.Message == "VM_STATE_CHANGED"
	})
}

// TestEventWireFormat_EnvelopeAndBody pins what a client actually receives. The
// JSON keys here are a published contract: a rename breaks the web UI and any
// third-party subscriber, and neither compiler nor type checker will notice.
func TestEventWireFormat_EnvelopeAndBody(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")

	env.SetVMState(t, fakeprlctl.UbuntuID, "stopped")
	env.QueueStateEvent(t, fakeprlctl.UbuntuID, "stopped")

	raw := stream.AwaitRaw(t, awaitEvent)

	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("the frame is not a JSON object: %s", raw)
	}
	for _, key := range []string{"id", "event_type", "timestamp", "message", "body"} {
		if _, ok := envelope[key]; !ok {
			t.Errorf("the envelope lost %q: %s", key, raw)
		}
	}
	if string(envelope["event_type"]) != `"pdfm"` {
		t.Errorf("event_type = %s, want \"pdfm\"", envelope["event_type"])
	}
	if !strings.HasPrefix(string(envelope["timestamp"]), `"20`) {
		t.Errorf("timestamp = %s, want an RFC3339 string", envelope["timestamp"])
	}
	if len(envelope["id"]) < 4 || string(envelope["id"]) == `""` {
		t.Errorf("id = %s, want a non-empty identifier", envelope["id"])
	}

	var body map[string]json.RawMessage
	if err := json.Unmarshal(envelope["body"], &body); err != nil {
		t.Fatalf("body is not an object: %s", envelope["body"])
	}
	for _, key := range []string{"previous_state", "current_state", "vm_id"} {
		if _, ok := body[key]; !ok {
			t.Errorf("the VM_STATE_CHANGED body lost %q: %s", key, envelope["body"])
		}
	}
}

// TestEventTailer_StopsWithTheListeners proves StopListeners really tears the
// pipeline down. A listener that outlives shutdown keeps a PTY child alive and
// keeps mutating the cache behind the next instance's back.
func TestEventTailer_StopsWithTheListeners(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")

	// Prove the pipe is live first, otherwise "nothing arrived" proves nothing.
	env.SetVMState(t, fakeprlctl.UbuntuID, "stopped")
	env.QueueStateEvent(t, fakeprlctl.UbuntuID, "stopped")
	stream.Await(t, awaitEvent, "an event before shutdown", func(m models.EventMessage) bool {
		return m.Message == "VM_STATE_CHANGED"
	})

	env.Service.StopListeners()

	env.SetVMState(t, fakeprlctl.UbuntuID, "running")
	env.QueueStateEvent(t, fakeprlctl.UbuntuID, "running")
	stream.AwaitNone(t, 3*time.Second, "an event after the listeners stopped", func(m models.EventMessage) bool {
		return m.Message == "VM_STATE_CHANGED"
	})

	if cached := cachedVm(t, env, fakeprlctl.UbuntuID); cached.State == "running" {
		t.Error("the cache moved after the listeners were stopped")
	}
}

// TestEventMonitor_RunsTheTailerAsTheVmOwner pins the privilege model of the
// monitor. prlctl only reports the VMs of the account it runs as, so a monitor
// started as the wrong user is a host that appears to have no VMs at all.
func TestEventMonitor_RunsTheTailerAsTheVmOwner(t *testing.T) {
	env := pdenv.Boot(t)

	call := env.WaitForCall(t, 15*time.Second, pdenv.Argv("prlctl", "monitor-events", "--json")...)
	if call.User != env.Login {
		t.Errorf("monitor-events ran as %q, want the VM owner %q", call.User, env.Login)
	}
	if !argvEndsWith(call.Argv, "monitor-events", "--json") {
		t.Errorf("monitor-events argv = %v", call.Argv)
	}
}

// TestEventMonitor_NoUsersMeansNoMonitor documents the silent start. When no
// account on the machine owns VMs, the service comes up without a listener;
// that is correct, but it is also the configuration where a host looks healthy
// and never sees anything, so the behaviour is asserted rather than discovered
// from a log at 3am.
func TestEventMonitor_NoUsersMeansNoMonitor(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithoutParallelsUsers())

	if _, err := env.Service.GetCachedVms(env.Ctx, ""); err != nil {
		t.Fatalf("the service must still answer queries without a listener: %v", err)
	}
	env.ForbidCall(t, 3*time.Second, pdenv.Argv("prlctl", "monitor-events")...)
}

// ── helpers ─────────────────────────────────────────────────────────────────

func stateChangeBody(t *testing.T, message models.EventMessage) models.VmStateChange {
	t.Helper()
	var change models.VmStateChange
	pdenv.Body(t, message, &change)
	return change
}

func cachedVm(t *testing.T, env *pdenv.Env, vmID string) models.ParallelsVM {
	t.Helper()
	for _, vm := range cachedVms(t, env) {
		if vm.ID == vmID {
			return vm
		}
	}
	t.Fatalf("VM %s is not in the cache (%d entries)", vmID, len(cachedVms(t, env)))
	return models.ParallelsVM{}
}

func cachedVms(t *testing.T, env *pdenv.Env) []models.ParallelsVM {
	t.Helper()
	vms, err := env.Service.GetCachedVms(env.Ctx, "")
	if err != nil {
		t.Fatalf("GetCachedVms: %v", err)
	}
	return vms
}

func argvEndsWith(argv []string, tail ...string) bool {
	if len(argv) < len(tail) {
		return false
	}
	for i, want := range tail {
		if argv[len(argv)-len(tail)+i] != want {
			return false
		}
	}
	return true
}
