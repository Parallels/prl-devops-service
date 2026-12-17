package fakeprlctl

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/models"
)

// TestMain doubles as the fake CLI entry point: when a shim re-executes this
// test binary with PRLCTL_FAKE_ROLE set, Dispatch runs the command and exits.
func TestMain(m *testing.M) {
	Dispatch()
	os.Exit(m.Run())
}

// fake is a booted fake CLI plus its state, calls and events files.
type fake struct {
	t      *testing.T
	dir    string
	bin    string
	state  string
	calls  string
	events string
}

// boot installs the shims into a sandbox, exports the fake's environment for
// the duration of the test, and seeds state (nil = the default inventory).
func boot(t *testing.T, state *State) *fake {
	t.Helper()
	dir, err := MkSandbox(t.Name())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := Install(dir, state); err != nil {
		t.Fatal(err)
	}
	env, err := Env(dir, testBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	restore := Apply(dir, env)
	t.Cleanup(restore)
	return &fake{
		t:      t,
		dir:    dir,
		bin:    filepath.Join(dir, "prlctl"),
		state:  StatePath(dir),
		calls:  CallsPath(dir),
		events: EventsPath(dir),
	}
}

// testBinary resolves the running test binary, which is what the shims
// re-execute. A shim must never be pointed at a stale path: that turns a CLI
// failure into a confusing "permission denied".
func testBinary(t *testing.T) string {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("cannot resolve the test binary: %v", err)
	}
	if info, err := os.Stat(bin); err != nil || info.Mode()&0o111 == 0 {
		t.Fatalf("test binary %s is not executable", bin)
	}
	return bin
}

// run invokes a shim exactly the way the service does: as a child process,
// capturing stdout, stderr and the exit code.
func (f *fake) run(args ...string) (string, string, int) {
	f.t.Helper()
	return runCommand(f.t, f.bin, args...)
}

// runSrv invokes the prlsrvctl shim.
func (f *fake) runSrv(args ...string) (string, string, int) {
	f.t.Helper()
	return runCommand(f.t, filepath.Join(f.dir, "prlsrvctl"), args...)
}

func runCommand(t *testing.T, command string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(command, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if exitErr, ok := err.(*exec.ExitError); ok {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("running %s %v: %v", command, args, err)
	}
	return stdout.String(), stderr.String(), code
}

func (f *fake) mustJSON(args ...string) string {
	f.t.Helper()
	stdout, stderr, code := f.run(args...)
	if code != 0 {
		f.t.Fatalf("prlctl %v exited %d: %s", args, code, stderr)
	}
	return stdout
}

func (f *fake) list(t *testing.T, args ...string) []models.ParallelsVM {
	t.Helper()
	var vms []models.ParallelsVM
	if err := json.Unmarshal([]byte(f.mustJSON(args...)), &vms); err != nil {
		t.Fatalf("prlctl %v did not print VM JSON: %v", args, err)
	}
	return vms
}

// callsRead returns the recorded invocations.
func (f *fake) callsRead(t *testing.T) []Call {
	t.Helper()
	calls, err := ReadCalls(f.calls)
	if err != nil {
		t.Fatal(err)
	}
	return calls
}

// ── the round trip that everything else builds on ───────────────────────────

// TestShimReExecutesTestBinary is the smoke test for the whole approach: a
// shell shim on PATH re-executes this very test binary and answers like prlctl.
func TestShimReExecutesTestBinary(t *testing.T) {
	f := boot(t, nil)

	stdout, stderr, code := f.run("--version")
	if code != 0 {
		t.Fatalf("prlctl --version exited %d: %s", code, stderr)
	}
	if strings.TrimSpace(stdout) != DefaultVersion {
		t.Fatalf("prlctl --version printed %q, want %q", stdout, DefaultVersion)
	}

	calls := f.callsRead(t)
	if len(calls) != 1 {
		t.Fatalf("expected one recorded call, got %d: %v", len(calls), calls)
	}
	if calls[0].Role != "prlctl" || len(calls[0].Argv) != 2 || calls[0].Argv[1] != "--version" {
		t.Fatalf("recorded call is %v, want [prlctl --version]", calls[0].Argv)
	}
	if calls[0].At == "" {
		t.Fatal("recorded call has no timestamp")
	}
}

// TestBulkListOmitsHome pins the prlctl quirk the service's patch engine
// works around: the bulk list has no Home, the single-VM list does.
func TestBulkListOmitsHome(t *testing.T) {
	f := boot(t, nil)

	bulk := f.list(t, "list", "-a", "-i", "--json")
	if len(bulk) != 3 {
		t.Fatalf("bulk list returned %d VMs, want 3", len(bulk))
	}
	for _, vm := range bulk {
		if vm.Home != "" || vm.HomePath != "" {
			t.Fatalf("bulk list leaked Home for %s: %q / %q", vm.Name, vm.Home, vm.HomePath)
		}
	}

	single := f.list(t, "list", bulk[0].ID, "-a", "-i", "--json")
	if len(single) != 1 {
		t.Fatalf("single list returned %d VMs, want 1", len(single))
	}
	if single[0].Home == "" {
		t.Fatalf("single list is missing Home for %s", bulk[0].Name)
	}
	if single[0].HomePath != single[0].Home+"/config.pvs" {
		t.Fatalf("Home path is %q, want %q", single[0].HomePath, single[0].Home+"/config.pvs")
	}
}

func TestListKeepsTheWireFormat(t *testing.T) {
	f := boot(t, nil)

	// Field names are the prlctl contract; the model tags are what make the
	// service decode them, so assert a few by raw key rather than by struct.
	var raw []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(f.mustJSON("list", "1E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C01", "-a", "-i", "--json")), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) != 1 {
		t.Fatalf("expected one record, got %d", len(raw))
	}
	for _, key := range []string{"ID", "Name", "State", "OS", "Home", "Home path", "Hardware", "Network", "GuestTools", "Uptime"} {
		if _, ok := raw[0][key]; !ok {
			t.Fatalf("prlctl JSON is missing the %q key; keys: %s", key, keysOf(raw[0]))
		}
	}
}

func keysOf(record map[string]json.RawMessage) string {
	names := make([]string, 0, len(record))
	for key := range record {
		names = append(names, key)
	}
	return strings.Join(names, ", ")
}

func TestStatusList(t *testing.T) {
	f := boot(t, nil)

	var statuses []models.VirtualMachineStatus
	if err := json.Unmarshal([]byte(f.mustJSON("list", "-a", "-f", "--json")), &statuses); err != nil {
		t.Fatalf("`list -a -f --json` is not a status list: %v", err)
	}
	if len(statuses) != 3 {
		t.Fatalf("status list has %d entries, want 3", len(statuses))
	}
	for _, status := range statuses {
		if status.UUID == "" || status.Status == "" || status.Name == "" {
			t.Fatalf("status entry is incomplete: %+v", status)
		}
	}
}

func TestUnknownVmFails(t *testing.T) {
	f := boot(t, nil)

	_, stderr, code := f.run("list", "11111111-2222-3333-4444-555555555555", "-a", "-i", "--json")
	if code == 0 {
		t.Fatal("listing an unknown VM succeeded; the service relies on a non-zero exit to mean not found")
	}
	if !strings.Contains(stderr, "Unable to find the virtual machine") {
		t.Fatalf("stderr was %q", stderr)
	}
}

// ── state transitions ───────────────────────────────────────────────────────

func TestStateTransitions(t *testing.T) {
	tests := []struct {
		name       string
		from       string
		verb       string
		wantState  string
		wantCode   int
		wantStderr string
	}{
		{name: "start stopped", from: "stopped", verb: "start", wantState: "running", wantCode: 0},
		{name: "start running is refused", from: "running", verb: "start", wantCode: 1, wantStderr: "already started"},
		{name: "stop running", from: "running", verb: "stop", wantState: "stopped", wantCode: 0},
		{name: "stop stopped is refused", from: "stopped", verb: "stop", wantCode: 1, wantStderr: "not running"},
		{name: "pause running", from: "running", verb: "pause", wantState: "paused", wantCode: 0},
		{name: "pause stopped is refused", from: "stopped", verb: "pause", wantCode: 1, wantStderr: "not running"},
		{name: "suspend running", from: "running", verb: "suspend", wantState: "suspended", wantCode: 0},
		{name: "resume suspended", from: "suspended", verb: "resume", wantState: "running", wantCode: 0},
		{name: "resume running is refused", from: "running", verb: "resume", wantCode: 1, wantStderr: "not paused or suspended"},
		{name: "restart running", from: "running", verb: "restart", wantState: "running", wantCode: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := boot(t, nil)
			const id = "1E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C01"
			if err := SetVMState(f.state, id, test.from, ""); err != nil {
				t.Fatal(err)
			}

			stdout, stderr, code := f.run(test.verb, id)
			if code != test.wantCode {
				t.Fatalf("%s exited %d (want %d), stdout %q stderr %q", test.verb, code, test.wantCode, stdout, stderr)
			}
			if test.wantStderr != "" && !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr was %q, want it to contain %q", stderr, test.wantStderr)
			}
			if test.wantCode != 0 {
				return
			}
			vms, err := VMs(f.state)
			if err != nil {
				t.Fatal(err)
			}
			if vms[0].VM.State != test.wantState {
				t.Fatalf("state is %q, want %q", vms[0].VM.State, test.wantState)
			}
		})
	}
}

func TestEchoedStateEventReachesTheTail(t *testing.T) {
	f := boot(t, nil)
	if err := SetOptions(f.state, Options{BulkOmitsHome: true, EchoEvents: true, RejectBadTransitions: true}); err != nil {
		t.Fatal(err)
	}
	const id = "1E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C01"
	if err := SetVMState(f.state, id, "stopped", ""); err != nil {
		t.Fatal(err)
	}

	if _, _, code := f.run("start", id); code != 0 {
		t.Fatalf("start failed")
	}
	lines := readLines(t, f.events)
	if len(lines) != 1 {
		t.Fatalf("start queued %d events, want 1: %v", len(lines), lines)
	}
	if !strings.Contains(lines[0], `"Event name":"vm_state_changed"`) || !strings.Contains(lines[0], `"VM ID":"`+id+`"`) {
		t.Fatalf("queued event is not a state change: %s", lines[0])
	}
}

// readLines returns the non-empty lines of a file.
func readLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// waitFor polls until condition holds or the deadline passes.
func waitFor(t *testing.T, timeout time.Duration, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, what)
}
