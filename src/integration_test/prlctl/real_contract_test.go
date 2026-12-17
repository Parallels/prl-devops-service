//go:build prlctl_real

package prlctl_test

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
)

// The real tier. It runs the same service against the real Parallels Desktop
// command line, on a Mac that has it installed, and asks the question the fake
// cannot answer: is what the fake believes about prlctl actually true?
//
// Everything here is read-only unless PRLCTL_INTEGRATION_WRITE=1 says otherwise,
// and even then it only touches a VM the caller names and that is prefixed
// devops-it-. Skip conditions are loud, so a tier that silently does nothing on
// a machine looks like one and not like a pass.

// uuidShape matches the bare UUIDs the service hands out and stores.
var uuidShape = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// requireRealCli returns the path of the real prlctl, skipping the test when this
// machine has no business running it.
func requireRealCli(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the real-prlctl tier runs on macOS, where Parallels Desktop exists")
	}
	path, err := exec.LookPath("prlctl")
	if err != nil {
		t.Skip("no prlctl on PATH: install Parallels Desktop to run this tier")
	}
	if strings.Contains(path, "pdenv-fake") {
		t.Skip("the fake is still first on PATH; run this tier without the fake installed")
	}
	t.Logf("using the real CLI at %s", path)
	return path
}

// realCli runs one real command and returns its stdout, failing the test on a
// non-zero exit. stderr is included in the failure because that is where prlctl
// puts the explanation.
func realCli(t *testing.T, binary string, args ...string) string {
	t.Helper()
	command := exec.Command(binary, args...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("%s %v failed: %v\nstderr: %s", binary, args, err, stderr.String())
	}
	return stdout.String()
}

// TestReal_CliReportsItsVersion pins the assumption every version-sensitive
// branch rests on: that --version prints something with a major.minor.patch in
// it, in the form `26.2.2 (57373)`. The fake reproduces that shape; this says
// whether the shape is still the real one.
func TestReal_CliReportsItsVersion(t *testing.T) {
	path := requireRealCli(t)

	output := strings.TrimSpace(realCli(t, path, "--version"))
	t.Logf("prlctl --version = %q", output)
	if output == "" {
		t.Fatal("--version printed nothing")
	}
	if !regexp.MustCompile(`^\d+\.\d+`).MatchString(output) {
		t.Errorf("--version = %q, want it to begin with a major.minor number", output)
	}
}

// TestReal_ListFields_MatchWhatTheServiceReads is the contract test this tier
// exists for. It asks the real tool for the inventory, asks the service for the
// same inventory, and compares them field by field. Where the two disagree, the
// service is mis-parsing what Parallels actually prints — the class of bug the
// fake cannot find because the fake and the parser were written from the same
// assumption.
func TestReal_ListFields_MatchWhatTheServiceReads(t *testing.T) {
	path := requireRealCli(t)
	env := pdenv.Boot(t, pdenv.WithoutCli(), pdenv.WithoutBackgroundWorkers())

	var reported []models.ParallelsVM
	if err := json.Unmarshal([]byte(realCli(t, path, "list", "-a", "-i", "--json")), &reported); err != nil {
		t.Fatalf("the real list --json is not the shape the service decodes: %v", err)
	}
	if len(reported) == 0 {
		t.Skip("this Mac has no virtual machines registered, so there is nothing to compare")
	}

	served, err := env.Service.GetVms(env.Ctx, "")
	if err != nil {
		t.Fatalf("GetVms: %v", err)
	}
	byId := map[string]models.ParallelsVM{}
	for _, vm := range served {
		byId[strings.ToUpper(vm.ID)] = vm
	}

	for _, want := range reported {
		got, ok := byId[strings.ToUpper(want.ID)]
		if !ok {
			t.Errorf("the service does not report %s (%s), which prlctl lists", want.Name, want.ID)
			continue
		}
		if got.Name != want.Name {
			t.Errorf("%s: the service reports name %q, prlctl says %q", want.ID, got.Name, want.Name)
		}
		if !strings.EqualFold(got.State, want.State) {
			t.Errorf("%s: the service reports state %q, prlctl says %q", want.ID, got.State, want.State)
		}
		if got.Type == "" {
			t.Errorf("%s: the service lost the VM type (prlctl says %q)", want.ID, want.Type)
		}
		if want.InternalIpAddress != "" && got.InternalIpAddress != want.InternalIpAddress {
			t.Errorf("%s: the service reports the address %q, prlctl says %q",
				want.ID, got.InternalIpAddress, want.InternalIpAddress)
		}
		if want.Hardware.CPU.Cpus != 0 && got.Hardware.CPU.Cpus != want.Hardware.CPU.Cpus {
			t.Errorf("%s: the service reports %d vCPU(s), prlctl says %d",
				want.ID, got.Hardware.CPU.Cpus, want.Hardware.CPU.Cpus)
		}
	}
}

// TestReal_BulkListOmitsTheHomeDirectory checks the assumption the whole harness
// is built around: the bulk listing does not carry a VM's home directory, which
// is why the service has to fetch a VM one at a time to learn where its bundle
// lives. If Parallels ever starts filling it in, the extra calls can go away —
// and this test says so, in the failure message, rather than letting the
// optimisation rot unnoticed.
func TestReal_BulkListOmitsTheHomeDirectory(t *testing.T) {
	path := requireRealCli(t)

	var bulk []models.ParallelsVM
	if err := json.Unmarshal([]byte(realCli(t, path, "list", "-a", "-i", "--json")), &bulk); err != nil {
		t.Fatalf("the real bulk list is not decodable: %v", err)
	}
	if len(bulk) == 0 {
		t.Skip("no virtual machines registered on this Mac")
	}
	withHome := []string{}
	for _, vm := range bulk {
		if vm.Home != "" {
			withHome = append(withHome, vm.Name)
		}
	}
	if len(withHome) > 0 {
		t.Errorf("the bulk list now carries Home for %v; the per-VM fetch that the service does to recover it may no longer be needed", withHome)
	}

	// The single-machine form is where the home does appear.
	var single []models.ParallelsVM
	if err := json.Unmarshal([]byte(realCli(t, path, "list", bulk[0].ID, "-a", "-i", "--json")), &single); err != nil {
		t.Fatalf("the real single-VM list is not decodable: %v", err)
	}
	if len(single) != 1 {
		t.Fatalf("asking for one VM returned %d records", len(single))
	}
	if single[0].Home == "" {
		t.Errorf("the single-VM list has no Home for %s either; the service cannot locate VM bundles", single[0].Name)
	}
}

// TestReal_SnapshotListing_KeyShape pins how the snapshot tree arrives. The
// service keys the listing by a braced UUID and reads a plain parent pointer, so
// `unflattenVMSnapshots` can nest it. Real prlctl has to keep that shape, or the
// desktop's snapshot panel is a list of orphans.
func TestReal_SnapshotListing_KeyShape(t *testing.T) {
	path := requireRealCli(t)

	var bulk []models.ParallelsVM
	if err := json.Unmarshal([]byte(realCli(t, path, "list", "-a", "-i", "--json")), &bulk); err != nil {
		t.Fatalf("the real bulk list is not decodable: %v", err)
	}
	for _, vm := range bulk {
		raw := realCli(t, path, "snapshot-list", vm.ID, "--json")
		if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "{}" {
			continue
		}
		var listing map[string]map[string]interface{}
		if err := json.Unmarshal([]byte(raw), &listing); err != nil {
			t.Fatalf("snapshot-list for %s is not the object keyed by id that the service decodes: %v\n%s", vm.Name, err, raw)
		}
		for key, snapshot := range listing {
			if !strings.HasPrefix(key, "{") || !strings.HasSuffix(key, "}") {
				t.Errorf("%s: snapshot key %q is not braced; the service trims braces and would key this snapshot wrongly", vm.Name, key)
			}
			parent, _ := snapshot["parent"].(string)
			if parent == "" {
				continue
			}
			if strings.HasPrefix(parent, "{") {
				t.Errorf("%s: parent is braced (%q); unflattenVMSnapshots compares plain ids and would orphan the child", vm.Name, parent)
			}
			if !uuidShape.MatchString(strings.Trim(parent, "{}")) {
				t.Errorf("%s: parent %q is not a uuid", vm.Name, parent)
			}
		}
		// One VM with snapshots is enough to answer the question.
		t.Logf("%s: %d snapshot(s), parent pointers plain", vm.Name, len(listing))
		return
	}
	t.Skip("no virtual machine on this Mac has snapshots, so the listing shape could not be checked")
}

// TestReal_InfoAndLicense_MapTheServerPayload checks the two prlsrvctl payloads
// the console renders. They are parsed by struct, which means a renamed field is
// silently invisible rather than an error — the worst kind of drift, and the
// reason this tier prints them.
func TestReal_InfoAndLicense_MapTheServerPayload(t *testing.T) {
	requireRealCli(t)
	env := pdenv.Boot(t, pdenv.WithoutCli(), pdenv.WithoutBackgroundWorkers())

	info, err := env.Service.GetInfo()
	if err != nil {
		t.Fatalf("GetInfo: %v", err)
	}
	if info.Version == "" {
		t.Errorf("prlsrvctl info gave no version: %+v", info)
	}
	t.Logf("info: version=%q os=%q home=%q", info.Version, info.OS, info.VMHome)

	licence, err := env.Service.GetLicense()
	if err != nil {
		t.Fatalf("GetLicense: %v", err)
	}
	if licence.Status == "" {
		t.Errorf("the licence has no status: %+v", licence)
	}
	if !licence.IsActive() {
		t.Logf("the host licence is %q, not ACTIVE; endpoints that require a licence will refuse", licence.Status)
	}
	t.Logf("licence: status=%q edition=%q trial=%s", licence.Status, licence.Edition, licence.IsTrial)
}

// TestReal_EventStream_IsWellFormed listens to the channel the whole event
// feature rests on. A quiet Mac produces no events, which is a skip rather than
// a pass: the reader's contract is only exercised once something happens, so
// `make test-prlctl-real` is worth running while a VM is being started and
// stopped.
func TestReal_EventStream_IsWellFormed(t *testing.T) {
	path := requireRealCli(t)

	command := exec.Command(path, "monitor-events", "--json")
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatalf("cannot start monitor-events: %v", err)
	}
	if err := command.Start(); err != nil {
		t.Fatalf("cannot start monitor-events: %v", err)
	}
	defer func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	}()

	lines := readLinesFor(t, stdout, 5*time.Second)
	if len(lines) == 0 {
		t.Skip("nothing happened on this host within 5s; run this tier while starting or stopping a VM to exercise the reader")
	}
	seen := map[string]int{}
	for _, line := range lines {
		var event models.ParallelsServiceEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Errorf("monitor-events printed a line that is not the event shape the service decodes: %v\n%s", err, line)
			continue
		}
		if event.EventName == "" {
			t.Errorf("an event arrived with no name: %s", line)
			continue
		}
		seen[event.EventName]++
	}
	t.Logf("observed %d event(s): %v", len(lines), seen)
}
