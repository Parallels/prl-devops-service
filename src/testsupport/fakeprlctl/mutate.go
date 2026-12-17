package fakeprlctl

import (
	"fmt"
	"os"

	"github.com/Parallels/prl-devops-service/models"
)

// The helpers below are the test-side API: they take the same inter-process
// lock as the fake, so a test can reshape the hypervisor while the service's
// background workers are calling it.

// AddVM registers a VM with the fake hypervisor.
func AddVM(statePath string, record VMRecord) error {
	return WithState(statePath, true, func(state *State) error {
		if existing := state.FindVM(record.VM.ID); existing != nil {
			*existing = record
			return nil
		}
		state.VMs = append(state.VMs, record)
		return nil
	})
}

// UpdateVM mutates one VM (and only that VM). It fails loudly when the VM is
// unknown: a test that targets a VM the fake does not have is a broken test,
// not something to paper over.
func UpdateVM(statePath, idOrName string, mutate func(*VMRecord)) error {
	return WithState(statePath, true, func(state *State) error {
		record := state.FindVM(idOrName)
		if record == nil {
			return fmt.Errorf("fakeprlctl: UpdateVM: no VM %q", idOrName)
		}
		mutate(record)
		return nil
	})
}

// SetVMState is the common case of UpdateVM.
func SetVMState(statePath, idOrName, stateName, uptime string) error {
	return UpdateVM(statePath, idOrName, func(record *VMRecord) {
		record.VM.State = stateName
		record.VM.Uptime = uptime
	})
}

// RemoveVM drops a VM from the hypervisor.
func RemoveVM(statePath, idOrName string) error {
	return WithState(statePath, true, func(state *State) error {
		if !state.RemoveVM(idOrName) {
			return fmt.Errorf("fakeprlctl: RemoveVM: no VM %q", idOrName)
		}
		return nil
	})
}

// SetVMs replaces the whole inventory.
func SetVMs(statePath string, records []VMRecord) error {
	return WithState(statePath, true, func(state *State) error {
		state.VMs = records
		return nil
	})
}

// ResetState restores a state (nil restores DefaultState).
func ResetState(statePath string, state *State) error {
	if state == nil {
		state = DefaultState()
	}
	return WriteState(statePath, state)
}

// FailNext makes the next call whose argv starts with match fail once.
func FailNext(statePath string, match []string, exit int, stderr string) error {
	return script(statePath, Script{Match: match, Exit: exit, Stderr: stderr, Once: true})
}

// Fail makes every call whose argv starts with match fail.
func Fail(statePath string, match []string, exit int, stderr string) error {
	return script(statePath, Script{Match: match, Exit: exit, Stderr: stderr})
}

// Reply makes every call whose argv starts with match print stdout and succeed.
func Reply(statePath string, match []string, stdout string) error {
	return script(statePath, Script{Match: match, Exit: 0, Stdout: stdout})
}

func script(statePath string, entry Script) error {
	if len(entry.Match) == 0 {
		return fmt.Errorf("fakeprlctl: a script needs at least one matching token")
	}
	return WithState(statePath, true, func(state *State) error {
		state.SetScript(entry)
		return nil
	})
}

// ClearScripts drops every scripted override.
func ClearScripts(statePath string) error {
	return WithState(statePath, true, func(state *State) error {
		state.Scripts = nil
		return nil
	})
}

// SetExec programs the answer `prlctl exec <vm> <command>` should give.
func SetExec(statePath, idOrName, command string, result ExecResult) error {
	return UpdateVM(statePath, idOrName, func(record *VMRecord) {
		if record.Exec == nil {
			record.Exec = map[string]ExecResult{}
		}
		record.Exec[command] = result
	})
}

// SetIP programs the IP that `ipconfig getifaddr <iface>` answers with, which
// is how the IP poke worker resolves an address prlctl's own list does not
// report. An empty ip makes the probe fail like a guest without an address.
func SetIP(statePath, idOrName, ip string) error {
	return UpdateVM(statePath, idOrName, func(record *VMRecord) {
		record.VM.InternalIpAddress = ip
		if ip == "" {
			delete(record.Exec, "ipconfig getifaddr en0")
			return
		}
		if record.Exec == nil {
			record.Exec = map[string]ExecResult{}
		}
		record.Exec["ipconfig getifaddr en0"] = ExecResult{Stdout: ip + "\n"}
	})
}

// SetSnapshots replaces a VM's snapshot list.
func SetSnapshots(statePath, idOrName string, snapshots []models.VMSnapshot) error {
	return UpdateVM(statePath, idOrName, func(record *VMRecord) {
		record.Snapshots = snapshots
	})
}

// SetOptions tunes fake behaviour (bulk Home omission, event echoes, strict
// transitions).
func SetOptions(statePath string, options Options) error {
	return WithState(statePath, true, func(state *State) error {
		state.Options = options
		return nil
	})
}

// SetVersion changes what `prlctl --version` reports.
func SetVersion(statePath, version string) error {
	return WithState(statePath, true, func(state *State) error {
		state.Version = version
		return nil
	})
}

// VMs returns the current inventory (test side).
func VMs(statePath string) ([]VMRecord, error) {
	state, err := LoadState(statePath)
	if err != nil {
		return nil, err
	}
	return state.VMs, nil
}

// QueueStateEvent queues a vm_state_changed event as `username` would have
// emitted it. The fake's monitor-events tailer is the only thing that delivers
// it, so the service's whole NDJSON path stays in play.
func QueueStateEvent(eventsPath, username, vmID, stateName string) error {
	return QueueEvent(eventsPath, username, models.ParallelsServiceEvent{
		Timestamp:      nowStamp(),
		VMID:           vmID,
		EventName:      "vm_state_changed",
		AdditionalInfo: &models.AdditionalInfo{VmStateName: stateName},
	})
}

// QueueEventNamed queues an arbitrary event by name.
func QueueEventNamed(eventsPath, username, vmID, eventName string) error {
	return QueueEvent(eventsPath, username, models.ParallelsServiceEvent{
		Timestamp: nowStamp(),
		VMID:      vmID,
		EventName: eventName,
	})
}

// QueueSentinel closes a monitor-events stream, which is how a test makes the
// service's reader goroutine see EOF.
func QueueSentinel(eventsPath, username string) error {
	return QueueEvent(eventsPath, username, models.ParallelsServiceEvent{
		Timestamp: nowStamp(),
		EventName: SentinelEventName,
	})
}

func nowStamp() string {
	return currentTime().Format("2006-01-02 15:04:05")
}

// EnsureFiles creates the state/calls/events files, so a test can read them
// before the service ever runs.
func EnsureFiles(statePath, callsPath, eventsPath string) error {
	for _, path := range []string{statePath, callsPath, eventsPath} {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_ = f.Close()
	}
	return nil
}
