//go:build prlctl_integration

package prlctl_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
)

// Snapshots are the part of the service where the wire format leaks the most:
// prlctl prints a human sentence when it creates one, keys its listing by a
// braced UUID, and nests nothing — the tree the UI draws is rebuilt here from
// the parent pointers. Each of those quirks has its own test below, because each
// fails in a different way and none of them fail loudly.

// TestCreateSnapshot_ParsesTheIdOutOfASentence is the parsing contract. prlctl
// does not return JSON when it takes a snapshot; it prints
// "The snapshot with id {…} has been successfully created." and the service has
// to lift the identifier out of that sentence. Get it wrong and the caller gets
// an empty ID, the DB mirror stores a snapshot nobody can delete, and the UI
// shows a snapshot that cannot be reverted to.
func TestCreateSnapshot_ParsesTheIdOutOfASentence(t *testing.T) {
	env := pdenv.Boot(t)
	env.ClearCalls(t)

	response, err := env.Service.CreateVMSnapshot(env.Ctx, fakeprlctl.WindowsID, &models.CreateVMSnapshotRequest{
		SnapshotName:        "before-upgrade",
		SnapshotDescription: "taken by the integration suite",
	})
	if err != nil {
		t.Fatalf("CreateVMSnapshot: %v", err)
	}
	if response.SnapshotName != "before-upgrade" {
		t.Errorf("name = %q, want the requested one", response.SnapshotName)
	}
	if response.SnapshotId == "" {
		t.Fatal("no snapshot ID came back; the caller cannot address the snapshot it just took")
	}
	if !looksLikeUUID(response.SnapshotId) {
		t.Errorf("snapshot ID = %q, want a bare UUID without the braces prlctl prints", response.SnapshotId)
	}

	env.RequireArgv(t, pdenv.Argv("prlctl", "snapshot", fakeprlctl.WindowsID,
		"-n", "before-upgrade", "-d", "taken by the integration suite")...)

	// The hypervisor really took it, and it is addressable by the ID the service
	// handed back.
	found := false
	for _, snapshot := range env.VM(t, fakeprlctl.WindowsID).Snapshots {
		if snapshot.ID == response.SnapshotId && snapshot.Name == "before-upgrade" {
			found = true
		}
	}
	if !found {
		t.Errorf("snapshot %s is not in the inventory: %v", response.SnapshotId, env.VM(t, fakeprlctl.WindowsID).Snapshots)
	}
}

// TestCreateSnapshot_WithoutANameKeepsTheCommandLineShort covers the anonymous
// snapshot: the flags must not be passed empty, or prlctl creates a snapshot
// called "".
func TestCreateSnapshot_WithoutANameKeepsTheCommandLineShort(t *testing.T) {
	env := pdenv.Boot(t)
	env.ClearCalls(t)

	if _, err := env.Service.CreateVMSnapshot(env.Ctx, fakeprlctl.WindowsID, &models.CreateVMSnapshotRequest{}); err != nil {
		t.Fatalf("CreateVMSnapshot: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "snapshot", fakeprlctl.WindowsID)...)
}

// TestCreateSnapshot_FailsWhenPrlctlDoesNotSaySo is the negative half of the
// parsing contract: output that does not carry an identifier is a failure, not a
// snapshot with an empty ID.
func TestCreateSnapshot_FailsWhenPrlctlDoesNotSaySo(t *testing.T) {
	env := pdenv.Boot(t)
	env.Reply(t, pdenv.Argv("prlctl", "snapshot", fakeprlctl.WindowsID), "Snapshot created successfully.\n")

	if _, err := env.Service.CreateVMSnapshot(env.Ctx, fakeprlctl.WindowsID, &models.CreateVMSnapshotRequest{
		SnapshotName: "unreadable",
	}); err == nil {
		t.Fatal("a snapshot with no parsable ID was reported as created")
	}
}

// TestSnapshotDeletionAndRevert_IssueTheRightPrlctlVerbs pins the four argument
// vectors: delete, delete with children, revert, revert without resuming. The
// children flag in particular decides whether a whole branch disappears, and
// --skip-resume decides whether a VM the user left off starts running.
func TestSnapshotDeletionAndRevert_IssueTheRightPrlctlVerbs(t *testing.T) {
	env := pdenv.Boot(t)

	snapshots := env.VM(t, fakeprlctl.WindowsID).Snapshots
	if len(snapshots) < 2 {
		t.Fatalf("the fixture VM has %d snapshots, want a parent and a child", len(snapshots))
	}
	parent, child := snapshots[0], snapshots[1]

	env.ClearCalls(t)
	if err := env.Service.DeleteVMSnapshot(env.Ctx, fakeprlctl.WindowsID, child.ID, &models.DeleteVMSnapshotRequest{}); err != nil {
		t.Fatalf("DeleteVMSnapshot: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "snapshot-delete", fakeprlctl.WindowsID, "--id", child.ID)...)
	if got := len(env.VM(t, fakeprlctl.WindowsID).Snapshots); got != 1 {
		t.Errorf("the inventory has %d snapshots after deleting one, want 1", got)
	}

	env.SetSnapshots(t, fakeprlctl.WindowsID, snapshots)
	env.ClearCalls(t)
	if err := env.Service.DeleteVMSnapshot(env.Ctx, fakeprlctl.WindowsID, parent.ID, &models.DeleteVMSnapshotRequest{
		DeleteChildren: true,
	}); err != nil {
		t.Fatalf("DeleteVMSnapshot with children: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "snapshot-delete", fakeprlctl.WindowsID, "--id", parent.ID, "-c")...)
	if got := len(env.VM(t, fakeprlctl.WindowsID).Snapshots); got != 0 {
		t.Errorf("deleting the branch left %d snapshot(s) behind", got)
	}

	// Revert. The VM has to be in a state prlctl will switch it, and the service
	// is expected to get it there rather than fail with "machine is running".
	env.SetSnapshots(t, fakeprlctl.WindowsID, snapshots)
	env.SetState(t, fakeprlctl.WindowsID, "stopped")
	env.ClearCalls(t)
	if err := env.Service.RevertVMSnapshot(env.Ctx, fakeprlctl.WindowsID, child.ID, &models.RevertVMSnapshotRequest{}); err != nil {
		t.Fatalf("RevertVMSnapshot: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "snapshot-switch", fakeprlctl.WindowsID, "--id", child.ID)...)

	after := env.VM(t, fakeprlctl.WindowsID).Snapshots
	current := ""
	for _, snapshot := range after {
		if snapshot.Current {
			current = snapshot.ID
		}
	}
	if current != child.ID {
		t.Errorf("the current snapshot is %q after reverting to %s", current, child.ID)
	}

	env.ClearCalls(t)
	if err := env.Service.RevertVMSnapshot(env.Ctx, fakeprlctl.WindowsID, parent.ID, &models.RevertVMSnapshotRequest{
		SkipResume: true,
	}); err != nil {
		t.Fatalf("RevertVMSnapshot with SkipResume: %v", err)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "snapshot-switch", fakeprlctl.WindowsID, "--id", parent.ID, "--skip-resume")...)
}

// TestSnapshotTree_IsMirroredIntoTheDatabaseAndNested covers the two halves of
// the read path: the flat rows the database holds, and the tree the API serves.
// prlctl reports a flat list keyed by a braced UUID with a plain parent pointer;
// the service trims the braces, stores the rows, and re-nests them on the way
// out. A parent pointer that survives the round trip braced, or a row that loses
// its parent, turns the UI tree into a list of orphans.
func TestSnapshotTree_IsMirroredIntoTheDatabaseAndNested(t *testing.T) {
	env := pdenv.Boot(t)

	env.InitSnapshotTreeInDB(t)

	flat, err := env.Service.GetVMSnapshotsFromDB(env.Ctx, fakeprlctl.WindowsID)
	if err != nil {
		t.Fatalf("GetVMSnapshotsFromDB: %v", err)
	}
	if len(flat.Snapshots) != 2 {
		t.Fatalf("the database holds %d snapshots, want the two the fake reports: %+v", len(flat.Snapshots), flat.Snapshots)
	}
	for _, snapshot := range flat.Snapshots {
		if strings.ContainsAny(snapshot.ID, "{}") || strings.ContainsAny(snapshot.Parent, "{}") {
			t.Errorf("snapshot %q kept prlctl's braced identifiers: id=%q parent=%q", snapshot.Name, snapshot.ID, snapshot.Parent)
		}
	}
	if byName := snapshotsByName(flat.Snapshots); byName["after-update"].Parent != byName["base"].ID {
		t.Errorf("after-update points at parent %q, want the base snapshot %q",
			byName["after-update"].Parent, byName["base"].ID)
	}

	tree, err := env.Service.GetVMSnapshotsTreeFromDB(env.Ctx, fakeprlctl.WindowsID)
	if err != nil {
		t.Fatalf("GetVMSnapshotsTreeFromDB: %v", err)
	}
	if len(tree.Snapshots) != 1 {
		t.Fatalf("the tree has %d root(s), want 1: %+v", len(tree.Snapshots), tree.Snapshots)
	}
	root := tree.Snapshots[0]
	if root.Name != "base" {
		t.Errorf("root = %q, want base", root.Name)
	}
	if len(root.Children) != 1 || root.Children[0].Name != "after-update" {
		t.Errorf("base has no child after-update: %+v", root.Children)
	}

	// A VM without snapshots must come back as an empty tree rather than a
	// missing row, or the UI shows "no data" instead of "nothing to roll back
	// to".
	empty, err := env.Service.GetVMSnapshotsTreeFromDB(env.Ctx, fakeprlctl.UbuntuID)
	if err != nil {
		t.Fatalf("GetVMSnapshotsTreeFromDB for a VM without snapshots: %v", err)
	}
	if len(empty.Snapshots) != 0 {
		t.Errorf("the Ubuntu VM reported %d root snapshot(s)", len(empty.Snapshots))
	}
}

// TestSnapshotsTreeChangedEvent_MirrorsAndBroadcasts is the event-driven half.
// A snapshot taken in the desktop — not through this API — has to reach both the
// database and the subscribed clients; the UI's snapshot panel is refreshed
// purely off this message.
func TestSnapshotsTreeChangedEvent_MirrorsAndBroadcasts(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	env.InitSnapshotTreeInDB(t)
	stream := env.Subscribe(t, "pdfm")

	extra := models.VMSnapshot{
		ID: "5A000000-0000-4000-8000-000000000003", Name: "taken-in-the-desktop",
		Date: "2026-01-06 09:15:00", State: "stopped", Current: false,
		Parent: "5A000000-0000-4000-8000-000000000002",
	}
	env.SetSnapshots(t, fakeprlctl.WindowsID, append(env.VM(t, fakeprlctl.WindowsID).Snapshots, extra))
	env.QueueEvent(t, fakeprlctl.WindowsID, "vm_snapshots_tree_changed", nil)

	message := stream.Await(t, awaitEvent, "VM_SNAPSHOTS_UPDATED", func(m models.EventMessage) bool {
		return m.Message == "VM_SNAPSHOTS_UPDATED"
	})
	var body models.VmSnapshotsUpdated
	pdenv.Body(t, message, &body)
	if body.VmID != fakeprlctl.WindowsID {
		t.Errorf("VM_SNAPSHOTS_UPDATED carries VM %q, want %s", body.VmID, fakeprlctl.WindowsID)
	}
	if _, ok := snapshotsByName(body.VMSnapshots)["taken-in-the-desktop"]; !ok {
		t.Errorf("the broadcast does not include the new snapshot: %+v", body.VMSnapshots)
	}

	// The database has to agree, or the next page load — which reads from the
	// database, not from prlctl — loses the snapshot the client was just told
	// about.
	pdenv.WaitFor(t, 10*time.Second, "the snapshot tree to reach the database", func() bool {
		mirror, err := env.Service.GetVMSnapshotsFromDB(env.Ctx, fakeprlctl.WindowsID)
		if err != nil {
			return false
		}
		_, ok := snapshotsByName(mirror.Snapshots)["taken-in-the-desktop"]
		return ok
	})
}

// TestSnapshotListing_ReadsTheBracedKeys pins how the listing is decoded.
// prlctl's JSON is an object keyed by "{uuid}", so the identifier has to come
// from the key, not from a field inside the value.
func TestSnapshotListing_ReadsTheBracedKeys(t *testing.T) {
	env := pdenv.Boot(t)

	raw, err := env.Service.GetVMSnapshotsFromDB(env.Ctx, fakeprlctl.WindowsID)
	if err != nil {
		t.Fatalf("the database is empty before anything has mirrored it: %v", err)
	}
	if len(raw.Snapshots) != 0 {
		t.Fatalf("snapshots are in the database before InitSnapshotTreeInDB ran")
	}

	// Through the CLI-facing path: the fake emits braced keys and the service
	// must still produce plain IDs.
	env.InitSnapshotTreeInDB(t)
	mirror, err := env.Service.GetVMSnapshotsFromDB(env.Ctx, fakeprlctl.WindowsID)
	if err != nil {
		t.Fatalf("GetVMSnapshotsFromDB: %v", err)
	}
	for _, snapshot := range mirror.Snapshots {
		if snapshot.ID == "" {
			t.Errorf("snapshot %q has no ID; the braced key was not lifted into it", snapshot.Name)
		}
	}
	if got := env.CountCalls(t, pdenv.Argv("prlctl", "snapshot-list", fakeprlctl.WindowsID, "--json")...); got == 0 {
		t.Error("the snapshot tree was mirrored without asking prlctl for it")
	}
}

// snapshotsByName indexes a flat list by name, which keeps the assertions
// readable when prlctl's own order is not part of the contract.
func snapshotsByName(snapshots []models.VMSnapshot) map[string]models.VMSnapshot {
	byName := make(map[string]models.VMSnapshot, len(snapshots))
	for _, snapshot := range snapshots {
		byName[snapshot.Name] = snapshot
	}
	return byName
}

// looksLikeUUID is a shape check, not a validator: it catches the braces, the
// empty string and a whole sentence being returned as the identifier.
func looksLikeUUID(value string) bool {
	if len(value) != 36 || strings.ContainsAny(value, "{}") {
		return false
	}
	return strings.Count(value, "-") == 4
}
