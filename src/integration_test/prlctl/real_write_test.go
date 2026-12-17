//go:build prlctl_real

package prlctl_test

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
)

// The write tier and the fixture capture. Both are opt-in and both are
// hard-guarded, because on this tier "the VM" means one of the user's real
// virtual machines.

// writeTierEnv is the single switch that lets a test change the state of a real
// host. It is deliberately awkward to set by accident.
const writeTierEnv = "PRLCTL_INTEGRATION_WRITE"

// managedPrefix is the only name prefix this tier is allowed to touch. VMs the
// suite created are named devops-it-<run>-…; anything else belongs to the user
// and is off limits, however the caller spells it.
const managedPrefix = "devops-it-"

// requireWritableVm returns the id of a VM this tier may change, or skips. The
// caller names it with PRLCTL_IT_VM (id or name) and has to have said so with
// PRLCTL_INTEGRATION_WRITE=1; a name that is not one of the suite's own is a
// refusal, not a warning.
func requireWritableVm(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the write tier runs on macOS")
	}
	if value := strings.TrimSpace(os.Getenv(writeTierEnv)); value != "1" && !strings.EqualFold(value, "true") {
		t.Skipf("set %s=1 and PRLCTL_IT_VM to let this tier touch a real VM", writeTierEnv)
	}
	wanted := strings.TrimSpace(os.Getenv("PRLCTL_IT_VM"))
	if wanted == "" {
		t.Skipf("%s is set but PRLCTL_IT_VM does not name a VM", writeTierEnv)
	}

	var inventory []models.ParallelsVM
	if err := json.Unmarshal([]byte(realCli(t, "prlctl", "list", "-a", "-i", "--json")), &inventory); err != nil {
		t.Fatalf("the real bulk list is not decodable: %v", err)
	}
	for _, vm := range inventory {
		if !strings.EqualFold(vm.ID, wanted) && vm.Name != wanted {
			continue
		}
		if !strings.HasPrefix(vm.Name, managedPrefix) {
			t.Fatalf("%s is not a VM this suite owns; only %s%s VMs may be modified", vm.Name, managedPrefix, "<run>")
		}
		t.Logf("this tier will operate on %s (%s)", vm.Name, vm.ID)
		return vm.ID
	}
	t.Fatalf("no VM called or ided %q is registered on this host", wanted)
	return ""
}

// TestReal_SnapshotLifecycle_OnAVmTheCallerOwns drives the whole snapshot stack
// against the real tool: the service takes a snapshot, reads the tree back
// through its own parser and database mirror, reverts to it, and removes it
// again. It is the test that would notice prlctl changing the sentence it prints
// when a snapshot is created, or the JSON keys of snapshot-list.
func TestReal_SnapshotLifecycle_OnAVmTheCallerOwns(t *testing.T) {
	requireRealCli(t)
	vmID := requireWritableVm(t)
	env := pdenv.Boot(t, pdenv.WithoutCli(), pdenv.WithoutBackgroundWorkers())

	name := managedPrefix + "real-" + time.Now().UTC().Format("20060102150405")
	created, err := env.Service.CreateVMSnapshot(env.Ctx, vmID, &models.CreateVMSnapshotRequest{
		SnapshotName:        name,
		SnapshotDescription: "created by the real-prlctl integration tier",
	})
	if err != nil {
		t.Fatalf("CreateVMSnapshot: %v", err)
	}
	// Deleting the branch is the cleanup, and it runs whatever the rest of the
	// test does: a snapshot left behind on a user's VM is worse than a red test.
	t.Cleanup(func() {
		if err := env.Service.DeleteVMSnapshot(env.Ctx, vmID, created.SnapshotId, &models.DeleteVMSnapshotRequest{
			DeleteChildren: true,
		}); err != nil {
			t.Logf("cleanup could not delete snapshot %s: %v", created.SnapshotId, err)
		}
	})

	if created.SnapshotId == "" {
		t.Fatal("the service did not extract an identifier from prlctl's output; the desktop cannot address the snapshot")
	}

	env.InitSnapshotTreeInDB(t)
	mirror, err := env.Service.GetVMSnapshotsFromDB(env.Ctx, vmID)
	if err != nil {
		t.Fatalf("GetVMSnapshotsFromDB: %v", err)
	}
	found := false
	for _, snapshot := range mirror.Snapshots {
		if snapshot.ID == created.SnapshotId && snapshot.Name == name {
			found = true
		}
	}
	if !found {
		t.Errorf("the snapshot is missing from the mirror the console reads: %v", mirror.Snapshots)
	}

	// Reverting needs the machine off, exactly as in production; the service is
	// expected to get it there rather than fail.
	if err := env.Service.RevertVMSnapshot(env.Ctx, vmID, created.SnapshotId, &models.RevertVMSnapshotRequest{
		SkipResume: true,
	}); err != nil {
		t.Errorf("RevertVMSnapshot: %v", err)
	}
}

// TestCapture_RealFixtures writes the raw output of the real tool into
// testsupport/fakeprlctl/testdata/real so the fake can be corrected against it.
// It is not an assertion: run it with `make capture-prlctl-fixtures`, or
// PRLCTL_CAPTURE=1, and read the files.
func TestCapture_RealFixtures(t *testing.T) {
	requireRealCli(t)
	if os.Getenv("PRLCTL_CAPTURE") != "1" {
		t.Skip("set PRLCTL_CAPTURE=1 (or run `make capture-prlctl-fixtures`) to write the fixtures")
	}

	target := os.Getenv("PRLCTL_CAPTURE_DIR")
	if target == "" {
		target = filepath.Join("..", "..", "testsupport", "fakeprlctl", "testdata", "real")
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatalf("cannot create %s: %v", target, err)
	}

	var inventory []models.ParallelsVM
	if err := json.Unmarshal([]byte(realCli(t, "prlctl", "list", "-a", "-i", "--json")), &inventory); err != nil {
		t.Fatalf("the real bulk list is not decodable: %v", err)
	}

	captures := map[string]string{
		"prlctl_version.txt":     realCli(t, "prlctl", "--version"),
		"prlctl_list_bulk.json":  realCli(t, "prlctl", "list", "-a", "-i", "--json"),
		"prlsrvctl_info.json":    realCli(t, "prlsrvctl", "info", "--json"),
		"prlsrvctl_license.json": realCli(t, "prlsrvctl", "info", "--license", "--json"),
	}
	if len(inventory) > 0 {
		captures["prlctl_list_single.json"] = realCli(t, "prlctl", "list", inventory[0].ID, "-a", "-i", "--json")
		captures["prlctl_snapshot_list.json"] = realCli(t, "prlctl", "snapshot-list", inventory[0].ID, "--json")
		captures["prlctl_user_list.json"] = realCli(t, "prlsrvctl", "user", "list", "--json")
	}
	if events := captureEvents(t, 5*time.Second); events != "" {
		captures["prlctl_monitor_events.ndjson"] = events
	}

	for name, payload := range captures {
		path := filepath.Join(target, name)
		if err := os.WriteFile(path, []byte(payload), 0o644); err != nil {
			t.Errorf("cannot write %s: %v", path, err)
			continue
		}
		t.Logf("captured %s (%d bytes)", path, len(payload))
	}
}

// captureEvents samples the event stream for a while. Whatever the host happened
// to report is what the fake should be able to replay, so an empty sample is
// worth capturing too — it is the quiet case the reader has to survive.
func captureEvents(t *testing.T, window time.Duration) string {
	t.Helper()
	command := exec.Command("prlctl", "monitor-events", "--json")
	stdout, err := command.StdoutPipe()
	if err != nil {
		return ""
	}
	if err := command.Start(); err != nil {
		return ""
	}
	defer func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	}()
	return strings.Join(readLinesFor(t, stdout, window), "\n")
}

// readLinesFor drains lines from a reader until the window closes. It returns
// what arrived, which may legitimately be nothing.
func readLinesFor(t *testing.T, reader io.Reader, window time.Duration) []string {
	t.Helper()

	lines := make(chan string, 64)
	go func() {
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			select {
			case lines <- line:
			default:
			}
		}
		close(lines)
	}()

	deadline := time.After(window)
	seen := []string{}
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				return seen
			}
			seen = append(seen, line)
		case <-deadline:
			return seen
		}
	}
}
