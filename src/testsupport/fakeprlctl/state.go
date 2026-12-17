// Package fakeprlctl is a deterministic stand-in for the Parallels Desktop
// command line tools (prlctl / prlsrvctl) used by the integration suites in
// src/integration_test/prlctl and, more generally, by any test that needs a
// believable host service without Parallels Desktop installed.
//
// The fake is the test binary itself re-executed: Install writes a prlctl and
// a prlsrvctl shim into a temp dir, that dir is prepended to PATH, and the
// service's own FindPath() discovers the fake exactly the way it discovers the
// real CLI. When a shim runs it re-executes PRLCTL_FAKE_BIN (the test binary)
// with PRLCTL_FAKE_ROLE set; the consumer's TestMain calls Dispatch() first,
// which runs the fake and exits instead of running tests.
//
// Nothing about the service is stubbed: real exec, real argv, real PTY, real
// stdout/stderr/exit-code plumbing through helpers.ExecuteWithOutput.
package fakeprlctl

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/models"
)

// Environment variables that wire the shims, the fake and the test together.
const (
	// EnvRole is set by the shim to "prlctl", "prlsrvctl", "sudo" or "tail".
	EnvRole = "PRLCTL_FAKE_ROLE"
	// EnvBin points at the executable that implements the fake (the test binary).
	EnvBin = "PRLCTL_FAKE_BIN"
	// EnvState is the JSON hypervisor state file.
	EnvState = "PRLCTL_FAKE_STATE"
	// EnvCalls is the JSON-lines log every invocation appends itself to.
	EnvCalls = "PRLCTL_FAKE_CALLS"
	// EnvEvents is the NDJSON queue monitor-events tails.
	EnvEvents = "PRLCTL_FAKE_EVENTS"
	// EnvUser is set by the sudo shim so the fake knows whose VMs are being asked about.
	EnvUser = "FAKE_PRLCTL_USER"
)

// ExecResult is a scripted answer for one guest command.
type ExecResult struct {
	Stdout string `json:"stdout,omitempty"`
	Stderr string `json:"stderr,omitempty"`
	Exit   int    `json:"exit"`
}

// Script overrides the outcome of a command. Match is an argv prefix; the first
// element qualifies the role ("prlctl" / "prlsrvctl") and the rest are leading
// arguments, e.g. ["prlctl", "list", "-a"]. Empty Stdout/Stderr keep whatever
// the default behaviour would have produced.
type Script struct {
	Match    []string `json:"match"`
	Stdout   string   `json:"stdout,omitempty"`
	Stderr   string   `json:"stderr,omitempty"`
	Exit     int      `json:"exit"`
	Once     bool     `json:"once,omitempty"`
	Consumed bool     `json:"consumed,omitempty"`
}

// VMRecord is one virtual machine as the fake's little hypervisor knows it.
type VMRecord struct {
	// VM is the exact prlctl-shaped record the service decodes.
	VM models.ParallelsVM `json:"vm"`
	// Snapshots is the ordered snapshot list, oldest first.
	Snapshots []models.VMSnapshot `json:"snapshots,omitempty"`
	// Exec scripts guest commands: the key is the command string as the
	// service passes it to `prlctl exec <id> <command>`.
	Exec map[string]ExecResult `json:"exec,omitempty"`
	// Packed marks a packed (template) VM; surfaced as VM.Template.
	Packed bool `json:"packed,omitempty"`
}

// Options tunes fake behaviour that mirrors a real prlctl quirk.
type Options struct {
	// BulkOmitsHome reproduces Parallels Desktop leaving "Home" out of the
	// bulk `prlctl list -a -i --json` while including it for a single VM.
	// The service's patch engine works around exactly that, so the fake must
	// keep the bug alive for it to be testable.
	BulkOmitsHome bool `json:"bulk_omits_home"`
	// EchoEvents makes mutating verbs queue the vm_* events a real
	// hypervisor emits, so the service sees echoes of its own commands.
	EchoEvents bool `json:"echo_events"`
	// RejectBadTransitions makes start/stop/pause/... fail the way prlctl
	// does when the current state does not allow the transition.
	RejectBadTransitions bool `json:"reject_bad_transitions"`
}

// State is the whole fake hypervisor.
type State struct {
	Version        string          `json:"version"`
	SrvctlInfo     json.RawMessage `json:"prlsrvctl_info,omitempty"`
	SrvctlLicense  json.RawMessage `json:"prlsrvctl_license,omitempty"`
	SrvctlUsers    json.RawMessage `json:"prlsrvctl_users,omitempty"`
	VMs            []VMRecord      `json:"vms"`
	Scripts        []Script        `json:"scripts,omitempty"`
	Options        Options         `json:"options"`
	SnapshotParent string          `json:"snapshot_parent,omitempty"`
}

// DefaultVersion is what the fake reports for `prlctl --version`.
const DefaultVersion = "26.2.2 (57373)"

// NewState returns a state with production-realistic defaults.
func NewState() *State {
	return &State{
		Version: DefaultVersion,
		Options: Options{
			BulkOmitsHome:        true,
			EchoEvents:           false,
			RejectBadTransitions: true,
		},
	}
}

// Call is one recorded CLI invocation. The fake appends itself at the moment
// it starts, before doing any work, so a long-lived command such as
// monitor-events is visible in the log for as long as it runs.
type Call struct {
	Role    string   `json:"role"`
	User    string   `json:"user,omitempty"`
	Argv    []string `json:"argv"`
	Cwd     string   `json:"cwd,omitempty"`
	At      string   `json:"at"`
	Ordinal int      `json:"-"`
}

// Args returns the argv without the role qualifier.
func (c Call) Args() []string { return c.Argv[1:] }

// String renders the call the way a developer types it.
func (c Call) String() string {
	prefix := ""
	if c.User != "" {
		prefix = "sudo -u " + c.User + " "
	}
	return prefix + c.Role + " " + joinArgs(c.Argv[1:])
}

func joinArgs(args []string) string {
	out := ""
	for i, a := range args {
		if i > 0 {
			out += " "
		}
		out += a
	}
	return out
}

// lockPath derives the lock directory for a state file.
func lockPath(statePath string) string { return statePath + ".lock" }

// WithState runs fn against the state file under an inter-process lock.
// When mutate is false the state is not written back.
//
// The lock is a mkdir lockfile: the service calls prlctl from several
// goroutines at once (debounce worker, IP poke workers, the caller), so the
// fake genuinely has concurrent readers and writers.
func WithState(statePath string, mutate bool, fn func(*State) error) error {
	if statePath == "" {
		return fmt.Errorf("fakeprlctl: no state path")
	}
	if err := acquireLock(statePath); err != nil {
		return err
	}
	defer releaseLock(statePath)

	state, err := readState(statePath)
	if err != nil {
		return err
	}
	if err := fn(state); err != nil {
		return err
	}
	if !mutate {
		return nil
	}
	return writeState(statePath, state)
}

func acquireLock(statePath string) error {
	lock := lockPath(statePath)
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := os.Mkdir(lock, 0o755)
		if err == nil {
			return nil
		}
		if !os.IsExist(err) {
			return err
		}
		// Steal a lock left behind by a crashed process.
		if info, statErr := os.Stat(lock); statErr == nil && time.Since(info.ModTime()) > 10*time.Second {
			_ = os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("fakeprlctl: timed out waiting for the state lock at %s", lock)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func releaseLock(statePath string) {
	_ = os.Remove(lockPath(statePath))
}

func readState(statePath string) (*State, error) {
	raw, err := os.ReadFile(statePath)
	if os.IsNotExist(err) {
		return NewState(), nil
	}
	if err != nil {
		return nil, err
	}
	state := NewState()
	if err := json.Unmarshal(raw, state); err != nil {
		return nil, fmt.Errorf("fakeprlctl: corrupt state file %s: %w", statePath, err)
	}
	return state, nil
}

func writeState(statePath string, state *State) error {
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	tmp := statePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, statePath)
}

// WriteState persists state (test side). It takes the same lock as the fake.
func WriteState(statePath string, state *State) error {
	return WithState(statePath, true, func(current *State) error {
		*current = *state
		return nil
	})
}

// LoadState reads the state file (test side).
func LoadState(statePath string) (*State, error) {
	var out *State
	err := WithState(statePath, false, func(current *State) error {
		out = current
		return nil
	})
	return out, err
}

// AppendEvents appends NDJSON lines to the monitor-events queue.
func AppendEvents(eventsPath string, events ...models.ParallelsServiceEvent) error {
	if eventsPath == "" {
		return fmt.Errorf("fakeprlctl: no events path")
	}
	if err := os.MkdirAll(filepath.Dir(eventsPath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(eventsPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, event := range events {
		raw, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if _, err := f.Write(append(raw, '\n')); err != nil {
			return err
		}
	}
	return nil
}

// ClearEvents empties the monitor-events queue.
func ClearEvents(eventsPath string) error {
	if eventsPath == "" {
		return nil
	}
	return os.Truncate(eventsPath, 0)
}

// SentinelEventName ends a monitor-events stream when it reaches the tail.
const SentinelEventName = "__fake_exit__"

// FindVM returns the record whose ID or name matches idOrName (case
// insensitive, the way prlctl accepts either).
func (s *State) FindVM(idOrName string) *VMRecord {
	for i := range s.VMs {
		if equalFold(s.VMs[i].VM.ID, idOrName) || equalFold(s.VMs[i].VM.Name, idOrName) {
			return &s.VMs[i]
		}
	}
	return nil
}

// FindVisible is FindVM restricted to the VMs the account the fake is running
// as can see. A root-run host service reaches every account through
// `sudo -u <user> prlctl`, and prlctl only ever reports that account's
// machines; an empty FAKE_PRLCTL_USER means the process was not run under a
// user, so everything is visible.
func (s *State) FindVisible(idOrName string) *VMRecord {
	record := s.FindVM(idOrName)
	if record == nil || visible(record) {
		return record
	}
	return nil
}

// VisibleVMs returns the VMs the current fake user may see.
func (s *State) VisibleVMs() []VMRecord {
	out := make([]VMRecord, 0, len(s.VMs))
	for i := range s.VMs {
		if visible(&s.VMs[i]) {
			out = append(out, s.VMs[i])
		}
	}
	return out
}

func visible(record *VMRecord) bool {
	user := os.Getenv(EnvUser)
	if user == "" {
		return true
	}
	return strings.EqualFold(record.VM.User, user)
}

// RemoveVM drops a VM by id or name, reporting whether it was there.
func (s *State) RemoveVM(idOrName string) bool {
	for i := range s.VMs {
		if equalFold(s.VMs[i].VM.ID, idOrName) || equalFold(s.VMs[i].VM.Name, idOrName) {
			s.VMs = append(s.VMs[:i], s.VMs[i+1:]...)
			return true
		}
	}
	return false
}

// SetScript installs an override for the next matching call.
func (s *State) SetScript(script Script) {
	s.Scripts = append(s.Scripts, script)
}

// takeScript consumes the first matching override, if any. match is the full
// argv including the role qualifier.
func (s *State) takeScript(match []string) (*Script, bool) {
	for i := range s.Scripts {
		script := &s.Scripts[i]
		if script.Consumed || !argvHasPrefix(match, script.Match) {
			continue
		}
		if script.Once {
			script.Consumed = true
		}
		return script, true
	}
	return nil, false
}

func argvHasPrefix(argv, prefix []string) bool {
	if len(argv) < len(prefix) {
		return false
	}
	for i := range prefix {
		if argv[i] != prefix[i] {
			return false
		}
	}
	return true
}

func equalFold(a, b string) bool { return strings.EqualFold(a, b) }
