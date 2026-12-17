package fakeprlctl

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/models"
)

// ── prlctl set ──────────────────────────────────────────────────────────────

const ubuntuID = "1E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C01"

func TestSetAppliesFlags(t *testing.T) {
	tests := []struct {
		name  string
		flags []string
		check func(t *testing.T, vm models.ParallelsVM)
	}{
		{
			name:  "name",
			flags: []string{"--name", "\"renamed\""},
			check: func(t *testing.T, vm models.ParallelsVM) {
				if vm.Name != "renamed" {
					t.Fatalf("Name is %q, want renamed", vm.Name)
				}
			},
		},
		{
			name:  "cpus",
			flags: []string{"--cpus", "8"},
			check: func(t *testing.T, vm models.ParallelsVM) {
				if vm.Hardware.CPU.Cpus != 8 || vm.Hardware.CPU.Auto != "false" {
					t.Fatalf("cpu is %+v", vm.Hardware.CPU)
				}
			},
		},
		{
			name:  "cpus auto",
			flags: []string{"--cpus", "auto"},
			check: func(t *testing.T, vm models.ParallelsVM) {
				if vm.Hardware.CPU.Auto != "true" {
					t.Fatalf("cpu is %+v", vm.Hardware.CPU)
				}
			},
		},
		{
			name:  "memsize",
			flags: []string{"--memsize", "8192Mb"},
			check: func(t *testing.T, vm models.ParallelsVM) {
				if vm.Hardware.Memory.Size != "8192Mb" {
					t.Fatalf("memory is %+v", vm.Hardware.Memory)
				}
			},
		},
		{
			name:  "boot order",
			flags: []string{"--device-bootorder", "cdrom0 hdd0"},
			check: func(t *testing.T, vm models.ParallelsVM) {
				if vm.BootOrder != "cdrom0 hdd0" {
					t.Fatalf("boot order is %q", vm.BootOrder)
				}
			},
		},
		{
			name:  "efi secure boot",
			flags: []string{"--efi-secure-boot", "off"},
			check: func(t *testing.T, vm models.ParallelsVM) {
				if vm.EFISecureBoot != "off" {
					t.Fatalf("EFI Secure boot is %q", vm.EFISecureBoot)
				}
			},
		},
		{
			name:  "rosetta",
			flags: []string{"--rosetta-linux", "on"},
			check: func(t *testing.T, vm models.ParallelsVM) {
				if vm.Advanced.RosettaLinux != "on" {
					t.Fatalf("Rosetta Linux is %q", vm.Advanced.RosettaLinux)
				}
			},
		},
		{
			name:  "time sync",
			flags: []string{"--time-sync", "off", "--time-sync-interval", "60"},
			check: func(t *testing.T, vm models.ParallelsVM) {
				if vm.TimeSynchronization.Enabled || vm.TimeSynchronization.IntervalInSeconds != 60 {
					t.Fatalf("time sync is %+v", vm.TimeSynchronization)
				}
			},
		},
		{
			name:  "shared folder",
			flags: []string{"--shf-host-add", "Shares"},
			check: func(t *testing.T, vm models.ParallelsVM) {
				if _, ok := vm.HostSharedFolders["Shares"]; !ok {
					t.Fatalf("shared folders are %v", vm.HostSharedFolders)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := boot(t, nil)
			args := append([]string{"set", ubuntuID}, test.flags...)
			if _, stderr, code := f.run(args...); code != 0 {
				t.Fatalf("prlctl %v exited %d: %s", args, code, stderr)
			}
			records, err := VMs(f.state)
			if err != nil {
				t.Fatal(err)
			}
			test.check(t, records[0].VM)
		})
	}
}

// TestSetRejectsUnknownFlag is the guard against the service quietly building
// a malformed prlctl command line: prlctl itself fails on an unknown option,
// so the fake must too.
func TestSetRejectsUnknownFlag(t *testing.T) {
	f := boot(t, nil)

	_, stderr, code := f.run("set", ubuntuID, "--devcie-bootorder", "hdd0")
	if code == 0 {
		t.Fatal("an unknown option was accepted")
	}
	if !strings.Contains(stderr, "Unknown option") {
		t.Fatalf("stderr was %q", stderr)
	}
}

func TestDeviceAddAndDelete(t *testing.T) {
	f := boot(t, nil)

	if _, stderr, code := f.run("set", ubuntuID, "--device-add", "hdd", "--image", "/tmp/new.hdd"); code != 0 {
		t.Fatalf("device-add hdd exited %d: %s", code, stderr)
	}
	if _, stderr, code := f.run("set", ubuntuID, "--device-add", "net", "--type", "shared"); code != 0 {
		t.Fatalf("device-add net exited %d: %s", code, stderr)
	}

	records, err := VMs(f.state)
	if err != nil {
		t.Fatal(err)
	}
	hdds := records[0].VM.Hardware.Hdds
	if _, ok := hdds["hdd1"]; !ok {
		t.Fatalf("hdd1 was not added; keys are %v", keysOfMap(hdds))
	}
	if hdds["hdd1"].State != "disconnected" {
		t.Fatalf("a disk added to a running VM must report disconnected, got %+v", hdds["hdd1"])
	}
	nets := records[0].VM.Hardware.Nets
	if _, ok := nets["net1"]; !ok {
		t.Fatalf("net1 was not added; keys are %v", keysOfMap(nets))
	}
	if !strings.HasPrefix(nets["net1"].MAC, "001C42") {
		t.Fatalf("a new NIC got a non-Parallels MAC %q", nets["net1"].MAC)
	}

	if _, _, code := f.run("set", ubuntuID, "--device-del", "hdd1"); code != 0 {
		t.Fatalf("device-del exited %d", code)
	}
	records, err = VMs(f.state)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := records[0].VM.Hardware.Hdds["hdd1"]; ok {
		t.Fatal("hdd1 is still present after --device-del")
	}
}

func keysOfMap[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	return out
}

// TestRegenerateMacAddressShape pins what RegenerateMacAddress depends on:
// `--device-set net0 --mac auto` must produce a fresh, Parallels-prefixed MAC.
func TestRegenerateMacAddressShape(t *testing.T) {
	f := boot(t, nil)

	before := CanonicalVM().Hardware.Nets["net0"].MAC
	if _, stderr, code := f.run("set", ubuntuID, "--device-set", "net0", "--mac", "auto"); code != 0 {
		t.Fatalf("device-set --mac exited %d: %s", code, stderr)
	}
	records, err := VMs(f.state)
	if err != nil {
		t.Fatal(err)
	}
	after := records[0].VM.Hardware.Nets["net0"].MAC
	if after == before {
		t.Fatalf("the MAC was not regenerated: still %q", after)
	}
	if !strings.HasPrefix(after, "001C42") || len(after) != 12 {
		t.Fatalf("MAC %q is not a Parallels-style address", after)
	}
}

// ── exec ────────────────────────────────────────────────────────────────────

func TestExecUsesScriptedAnswers(t *testing.T) {
	f := boot(t, nil)

	if err := SetExec(f.state, ubuntuID, "echo hello", ExecResult{Stdout: "hello\n"}); err != nil {
		t.Fatal(err)
	}
	if err := SetExec(f.state, ubuntuID, "false", ExecResult{Stderr: "nope\n", Exit: 1}); err != nil {
		t.Fatal(err)
	}

	stdout, _, code := f.run("exec", ubuntuID, "--user", "carlos", "--password", "secret", "echo hello")
	if code != 0 || strings.TrimSpace(stdout) != "hello" {
		t.Fatalf("exec echo gave %q/%d, want hello/0", stdout, code)
	}

	_, stderr, code := f.run("exec", ubuntuID, "false")
	if code != 1 || !strings.Contains(stderr, "nope") {
		t.Fatalf("exec false gave %q/%d, want nope/1", stderr, code)
	}

	// An unsolicited command must fail rather than print an empty success, so
	// the service cannot mistake a missing guest tool for a working one.
	if _, _, code := f.run("exec", ubuntuID, "uptime"); code == 0 {
		t.Fatal("an unscripted guest command succeeded")
	}
}

func TestExecIpProbeFallsBackToTheVmAddress(t *testing.T) {
	f := boot(t, nil)

	// The IP worker shells `prlctl exec <id> ipconfig getifaddr <iface>` for
	// macOS guests; with no scripted answer the fake reports the address the
	// hypervisor has for the VM, and nothing when it has none.
	stdout, _, code := f.run("exec", ubuntuID, "ipconfig", "getifaddr", "en0")
	if code != 0 || strings.TrimSpace(stdout) != "10.211.55.12" {
		t.Fatalf("getifaddr gave %q/%d, want 10.211.55.12/0", stdout, code)
	}

	const macID = "2E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C02"
	if _, _, code := f.run("exec", macID, "ipconfig", "getifaddr", "en0"); code == 0 {
		t.Fatal("getifaddr answered for a VM without an address")
	}
	if err := SetIP(f.state, macID, "10.211.55.99"); err != nil {
		t.Fatal(err)
	}
	stdout, _, code = f.run("exec", macID, "ipconfig", "getifaddr", "en0")
	if code != 0 || strings.TrimSpace(stdout) != "10.211.55.99" {
		t.Fatalf("getifaddr gave %q/%d after SetIP", stdout, code)
	}
}

// ── snapshots ───────────────────────────────────────────────────────────────

var snapshotIDPattern = regexp.MustCompile(`\{([^}]+)\}`)

func TestSnapshotLifecycle(t *testing.T) {
	f := boot(t, nil)
	const macID = "2E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C02"

	stdout, stderr, code := f.run("snapshot", macID, "-n", "checkpoint", "-d", "before upgrade")
	if code != 0 {
		t.Fatalf("snapshot exited %d: %s", code, stderr)
	}
	// This is the exact extraction the service performs.
	match := snapshotIDPattern.FindStringSubmatch(stdout)
	if match == nil {
		t.Fatalf("snapshot output %q carries no braced id", stdout)
	}
	createdID := match[1]

	var tree map[string]map[string]interface{}
	snapshotTree := func() map[string]map[string]interface{} {
		// A fresh map every time: unmarshalling into a reused map merges
		// instead of replacing, which would hide deletions.
		fresh := map[string]map[string]interface{}{}
		if err := json.Unmarshal([]byte(f.mustJSON("snapshot-list", macID, "--json")), &fresh); err != nil {
			t.Fatalf("snapshot-list is not JSON: %v", err)
		}
		return fresh
	}
	tree = snapshotTree()
	if len(tree) != 1 {
		t.Fatalf("snapshot-list has %d entries, want 1", len(tree))
	}
	if _, ok := tree["{"+createdID+"}"]; !ok {
		t.Fatalf("the new snapshot is missing; keys are %v", keysOfMap(tree))
	}

	if _, _, code := f.run("snapshot", macID, "-n", "second"); code != 0 {
		t.Fatalf("second snapshot failed")
	}
	if err := UpdateVM(f.state, macID, func(record *VMRecord) {
		for i := range record.Snapshots {
			record.Snapshots[i].Current = record.Snapshots[i].Name == "checkpoint"
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, code := f.run("snapshot-switch", macID, "--id", createdID, "--skip-resume"); code != 0 {
		t.Fatal("snapshot-switch failed")
	}
	tree = snapshotTree()
	if tree["{"+createdID+"}"]["current"] != true {
		t.Fatalf("the snapshot is not current after switch: %v", tree["{"+createdID+"}"])
	}

	if _, _, code := f.run("snapshot-delete", macID, "--id", createdID, "-c"); code != 0 {
		t.Fatal("snapshot-delete failed")
	}
	if left := snapshotTree(); len(left) != 0 {
		t.Fatalf("snapshot-delete -c left %d entries, want the whole branch gone: %v", len(left), keysOfMap(left))
	}
}

// TestSnapshotListFeedsTheTreeBuilder checks the map shape the service
// unflattens into a hierarchy: braces on the key, a bare uuid parent.
func TestSnapshotListFeedsTheTreeBuilder(t *testing.T) {
	f := boot(t, nil)
	const windowsID = "3E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C03"

	var tree map[string]map[string]interface{}
	if err := json.Unmarshal([]byte(f.mustJSON("snapshot-list", windowsID, "--json")), &tree); err != nil {
		t.Fatal(err)
	}
	if len(tree) != 2 {
		t.Fatalf("seed tree has %d entries, want 2", len(tree))
	}
	child := tree["{5A000000-0000-4000-8000-000000000002}"]
	if child == nil {
		t.Fatalf("the child snapshot is missing; keys %v", keysOfMap(tree))
	}
	if child["parent"] != "5A000000-0000-4000-8000-000000000001" {
		t.Fatalf("parent is %#v; the tree builder needs the bare uuid", child["parent"])
	}
	if _, ok := child["current"].(bool); !ok {
		t.Fatalf("current must be a JSON bool, got %#v", child["current"])
	}
}

// ── machine operations ──────────────────────────────────────────────────────

func TestCloneCreatesASecondVm(t *testing.T) {
	f := boot(t, nil)

	if _, stderr, code := f.run("clone", ubuntuID, "--name", "\"devops-it-cloned\""); code != 0 {
		t.Fatalf("clone exited %d: %s", code, stderr)
	}
	records, err := VMs(f.state)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 4 {
		t.Fatalf("inventory has %d VMs, want 4", len(records))
	}
	clone := records[3].VM
	if clone.Name != "devops-it-cloned" {
		t.Fatalf("clone name is %q", clone.Name)
	}
	if clone.ID == ubuntuID {
		t.Fatal("the clone kept the source uuid; prlctl always mints a new one")
	}
	if clone.State != "stopped" {
		t.Fatalf("a fresh clone should be stopped, got %q", clone.State)
	}
}

func TestRegisterUnregisterAndDelete(t *testing.T) {
	f := boot(t, nil)

	stdout, stderr, code := f.run("register", "/Users/carlos/Parallels/Imported 1.pvm", "--uuid", "7A000000-0000-4000-8000-000000000001")
	if code != 0 {
		t.Fatalf("register exited %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "Register succeed") {
		t.Fatalf("register printed %q", stdout)
	}
	records, err := VMs(f.state)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 4 {
		t.Fatalf("inventory has %d VMs, want 4", len(records))
	}
	imported := records[3].VM
	if imported.ID != "7A000000-0000-4000-8000-000000000001" {
		t.Fatalf("--uuid was ignored, id is %q", imported.ID)
	}
	if imported.Name != "Imported 1" {
		t.Fatalf("name derived from the path is %q", imported.Name)
	}
	if imported.HomePath != imported.Home+"/config.pvs" {
		t.Fatalf("home path is %q", imported.HomePath)
	}

	if _, _, code := f.run("unregister", imported.ID); code != 0 {
		t.Fatal("unregister failed")
	}
	if _, _, code := f.run("delete", ubuntuID); code != 0 {
		t.Fatal("delete failed")
	}
	records, err = VMs(f.state)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("inventory has %d VMs after unregister+delete, want 2", len(records))
	}
}

func TestPackAndUnpack(t *testing.T) {
	f := boot(t, nil)

	if _, _, code := f.run("pack", ubuntuID); code != 0 {
		t.Fatal("pack failed")
	}
	records, _ := VMs(f.state)
	if records[0].VM.Template != "yes" {
		t.Fatalf("Template is %q after pack", records[0].VM.Template)
	}
	if _, _, code := f.run("unpack", ubuntuID); code != 0 {
		t.Fatal("unpack failed")
	}
	records, _ = VMs(f.state)
	if records[0].VM.Template != "" {
		t.Fatalf("Template is %q after unpack", records[0].VM.Template)
	}
}

// ── monitor-events ──────────────────────────────────────────────────────────

// TestMonitorEventsTailsTheQueue is the fake's side of the event pipeline: it
// must emit queued events as they arrive, per line, and stop on the sentinel.
func TestMonitorEventsTailsTheQueue(t *testing.T) {
	f := boot(t, nil)

	cmd := exec.Command(filepath.Join(f.dir, "prlctl"), "monitor-events", "--json")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	if err := QueueStateEvent(f.events, "", ubuntuID, "running"); err != nil {
		t.Fatal(err)
	}
	if err := QueueEventNamed(f.events, "", ubuntuID, "vm_config_changed"); err != nil {
		t.Fatal(err)
	}

	scanner := bufio.NewScanner(stdout)
	readOne := func() string {
		deadline := time.After(5 * time.Second)
		line := make(chan string, 1)
		go func() {
			if scanner.Scan() {
				line <- scanner.Text()
				return
			}
			line <- ""
		}()
		select {
		case text := <-line:
			return text
		case <-deadline:
			t.Fatal("monitor-events did not emit an event within 5s")
			return ""
		}
	}

	first := readOne()
	if !strings.Contains(first, `"Event name":"vm_state_changed"`) {
		t.Fatalf("first line was %q", first)
	}
	var decoded models.ParallelsServiceEvent
	if err := json.Unmarshal([]byte(first), &decoded); err != nil {
		t.Fatalf("the emitted line is not the NDJSON the service decodes: %v", err)
	}
	if decoded.VMID != ubuntuID || decoded.AdditionalInfo == nil || decoded.AdditionalInfo.VmStateName != "running" {
		t.Fatalf("decoded event is %+v", decoded)
	}
	if second := readOne(); !strings.Contains(second, "vm_config_changed") {
		t.Fatalf("second line was %q", second)
	}

	if err := QueueSentinel(f.events, ""); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("monitor-events exited with %v after the sentinel", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("monitor-events did not exit on the sentinel")
	}
}

// TestMonitorEventsOnlyReportsItsOwnUser is why one host service can run a
// monitor per account without duplicating every event.
func TestMonitorEventsOnlyReportsItsOwnUser(t *testing.T) {
	f := boot(t, nil)
	if err := os.Setenv(EnvUser, "shared"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Unsetenv(EnvUser) })

	cmd := exec.Command(filepath.Join(f.dir, "prlctl"), "monitor-events", "--json")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	if err := QueueStateEvent(f.events, "carlos", ubuntuID, "running"); err != nil {
		t.Fatal(err)
	}
	if err := QueueStateEvent(f.events, "shared", ubuntuID, "paused"); err != nil {
		t.Fatal(err)
	}
	if err := QueueSentinel(f.events, "shared"); err != nil {
		t.Fatal(err)
	}

	scanner := bufio.NewScanner(stdout)
	seen := []string{}
	for scanner.Scan() {
		seen = append(seen, scanner.Text())
	}
	if len(seen) != 1 {
		t.Fatalf("shared's monitor emitted %d lines, want 1: %v", len(seen), seen)
	}
	if !strings.Contains(seen[0], `"Vm state name":"paused"`) {
		t.Fatalf("shared saw %q", seen[0])
	}
}

// ── prlsrvctl ───────────────────────────────────────────────────────────────

func TestSrvctlAnswers(t *testing.T) {
	f := boot(t, nil)

	var info models.ParallelsDesktopInfo
	if err := json.Unmarshal([]byte(f.mustSrv(t, "info", "--json")), &info); err != nil {
		t.Fatalf("prlsrvctl info --json: %v", err)
	}
	if info.Hostname == "" || info.Version == "" || info.License.State != "valid" {
		t.Fatalf("info is incomplete: %+v", info)
	}
	if info.HardwareID == "" || len(info.HardwareInfo) == 0 {
		t.Fatalf("hardware info is incomplete: %+v", info)
	}

	var license models.ParallelsDesktopLicense
	if err := json.Unmarshal([]byte(f.mustSrv(t, "info", "--license", "--json")), &license); err != nil {
		t.Fatalf("prlsrvctl info --license --json: %v", err)
	}
	if !license.IsActive() || license.IsTrialLicense() || license.IsVolumeLicense() {
		t.Fatalf("license is %+v", license)
	}
	if license.CPUTotal == 0 || license.MaxMemory == 0 {
		t.Fatalf("license capacity is %+v", license)
	}

	var users []models.ParallelsDesktopUser
	if err := json.Unmarshal([]byte(f.mustSrv(t, "user", "list", "--json")), &users); err != nil {
		t.Fatalf("prlsrvctl user list --json: %v", err)
	}
	if len(users) != 2 || users[0].Name != "carlos" || users[0].DefVMHome == "" {
		t.Fatalf("users are %+v", users)
	}
}

func (f *fake) mustSrv(t *testing.T, args ...string) string {
	t.Helper()
	stdout, stderr, code := f.runSrv(args...)
	if code != 0 {
		t.Fatalf("prlsrvctl %v exited %d: %s", args, code, stderr)
	}
	return stdout
}

func TestInstallLicenseFlipsTheLicense(t *testing.T) {
	f := boot(t, nil)

	if _, _, code := f.runSrv("install-license", "-k", "AA-BB-CC-DD-EE", "--activate-online-immediately"); code != 0 {
		t.Fatalf("install-license exited %d", code)
	}
	var license models.ParallelsDesktopLicense
	if err := json.Unmarshal([]byte(f.mustSrv(t, "info", "--license", "--json")), &license); err != nil {
		t.Fatal(err)
	}
	if license.Serial != "AA-BB-CC-DD-EE" {
		t.Fatalf("serial is %q after install", license.Serial)
	}

	if _, _, code := f.runSrv("deactivate-license", "--skip-network-errors"); code != 0 {
		t.Fatalf("deactivate-license exited %d", code)
	}
}

// ── scripting and visibility ────────────────────────────────────────────────

func TestScriptedFailures(t *testing.T) {
	f := boot(t, nil)

	if err := FailNext(f.state, []string{"prlctl", "start"}, 1, "ERR Can't start the VM\n"); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := f.run("start", "2E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C02")
	if code != 1 || !strings.Contains(stderr, "Can't start") {
		t.Fatalf("first start gave %q/%d", stderr, code)
	}
	// Once: the next attempt goes through the normal path again.
	_, stderr, code = f.run("start", "2E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C02")
	if code != 0 {
		t.Fatalf("second start gave %q/%d; the failure should have been consumed", stderr, code)
	}
}

func TestPerUserVisibility(t *testing.T) {
	f := boot(t, nil)

	if err := os.Setenv(EnvUser, "shared"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Unsetenv(EnvUser) })

	bulk := f.list(t, "list", "-a", "-i", "--json")
	if len(bulk) != 1 || bulk[0].Name != "devops-it-windows" {
		t.Fatalf("shared sees %v; only its own VM is expected", namesOf(bulk))
	}
	if _, _, code := f.run("list", ubuntuID, "-a", "-i", "--json"); code == 0 {
		t.Fatal("shared can see carlos's VM; prlctl would not allow it")
	}
}

func namesOf(vms []models.ParallelsVM) []string {
	out := make([]string, 0, len(vms))
	for _, vm := range vms {
		out = append(out, vm.Name)
	}
	return out
}

func TestSudoShimRunsAsTheTargetUser(t *testing.T) {
	f := boot(t, nil)

	stdout, stderr, code := runCommand(t, filepath.Join(f.dir, "sudo"), "-u", "shared", f.bin, "list", "-a", "-i", "--json")
	if code != 0 {
		t.Fatalf("sudo -u shared prlctl list exited %d: %s", code, stderr)
	}
	var vms []models.ParallelsVM
	if err := json.Unmarshal([]byte(stdout), &vms); err != nil {
		t.Fatalf("stdout was %q: %v", stdout, err)
	}
	if len(vms) != 1 || vms[0].Name != "devops-it-windows" {
		t.Fatalf("shared's list is %v", namesOf(vms))
	}
	calls := f.callsRead(t)
	if len(calls) != 1 || calls[0].User != "shared" {
		t.Fatalf("the call log did not record the user: %v", calls)
	}
}
