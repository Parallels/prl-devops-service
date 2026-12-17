//go:build prlctl_integration

package prlctl_test

import (
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
	"github.com/gorilla/websocket"
)

// The suites so far drive the service through its Go surface. This one comes in
// through the front door: HTTP and the WebSocket, with the fake CLI underneath.
// It is the layer where the pieces that each work on their own — auth, the
// router, the cache, the emitter, prlctl — have to agree, and disagreements
// between them are exactly the bugs a unit test cannot see.

// requireHostEndpoints skips the tests that need the /machines routes. Those are
// registered only when the host module is enabled, and the configuration layer
// drops the host module on anything that is not macOS — Parallels Desktop does not
// exist elsewhere. The assertions below are written for the real thing and run on
// a Mac; here they would silently test an empty router.
func requireHostEndpoints(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the host module, and with it /machines, is only mounted on macOS")
	}
}

// TestApi_License_ReportsWhatTheHostHolds is the one read-only endpoint that does
// not depend on the host module: it is mounted whenever Parallels is present, and
// it is the call the console makes to decide whether to nag the user about a
// trial. The answer comes from prlsrvctl, so a change in that tool's output
// shape surfaces here rather than in the UI.
func TestApi_License_ReportsWhatTheHostHolds(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())
	token := env.Token(t)
	env.ClearCalls(t)

	var licence models.ParallelsDesktopLicense
	code := env.JSON(t, http.MethodGet, "/config/parallels-desktop/license", nil, token, &licence)
	if code != http.StatusOK {
		t.Fatalf("GET /config/parallels-desktop/license returned HTTP %d", code)
	}
	env.RequireArgv(t, pdenv.Argv("prlsrvctl", "info", "--license", "--json")...)
	if licence.Status != "ACTIVE" || licence.Serial == "" {
		t.Errorf("the endpoint served %+v, want the licence the host reports", licence)
	}
}

// TestApi_License_AnonymousCallersShouldNotSeeTheSerial documents a gap this
// suite found: the route is registered without a claim or a role, so
// Controller.NeedsAuthorization is false and it is mounted with no auth adapters
// at all — while its own swagger block declares BearerAuth and a 401. Anyone who
// can reach the port reads the host's Parallels serial, edition and expiry.
//
// It is skipped rather than failing because the fix is a production change
// (a WithRequiredClaim on the registration) and this suite deliberately changes
// no production code. Delete the skip once the claim is there.
func TestApi_License_AnonymousCallersShouldNotSeeTheSerial(t *testing.T) {
	t.Skip("known gap: /config/parallels-desktop/license is registered without a claim and answers anonymously")

	env := pdenv.Boot(t, pdenv.WithAPI())
	code, body := env.Raw(t, http.MethodGet, "/config/parallels-desktop/license", "")
	if code != http.StatusUnauthorized {
		t.Errorf("anonymous GET returned HTTP %d, want 401. Body: %s", code, body)
	}
}

// TestApi_MachineList_RequiresACredential is the cheapest test in the suite and
// the one that would be worst to lose: a list endpoint that answers anonymous
// callers leaks every VM on the host, its name, its state and its address.
func TestApi_MachineList_RequiresACredential(t *testing.T) {
	requireHostEndpoints(t)
	env := pdenv.Boot(t, pdenv.WithAPI())

	code, body := env.Raw(t, http.MethodGet, "/machines", "")
	if code != http.StatusUnauthorized {
		t.Errorf("anonymous GET /machines returned HTTP %d, want 401. Body: %s", code, body)
	}

	// A token that is not one must not be treated as "no opinion".
	code, _ = env.Raw(t, http.MethodGet, "/machines", "not-a-jwt")
	if code != http.StatusUnauthorized {
		t.Errorf("GET /machines with a forged token returned HTTP %d, want 401", code)
	}
}

// TestApi_MachineList_ServesTheCacheAndAsksTheToolOnlyWhenAskedTo pins the two
// modes of the list endpoint. The default answer comes from the cache, because
// the console polls it constantly and every poll forking prlctl would make the
// host unusable; `noCache=true` is the escape hatch that really goes to the
// hypervisor.
func TestApi_MachineList_ServesTheCacheAndAsksTheToolOnlyWhenAskedTo(t *testing.T) {
	requireHostEndpoints(t)
	env := pdenv.Boot(t, pdenv.WithAPI(), pdenv.WithoutBackgroundWorkers())
	token := env.Token(t)

	env.ClearCalls(t)
	var cached []models.ParallelsVM
	if code := env.JSON(t, http.MethodGet, "/machines", nil, token, &cached); code != http.StatusOK {
		t.Fatalf("GET /machines returned HTTP %d", code)
	}
	if len(cached) != 3 {
		t.Fatalf("the cache reported %d machines, want the three the host holds: %+v", len(cached), cached)
	}
	if got := env.CountCalls(t, pdenv.Argv("prlctl", "list")...); got != 0 {
		t.Errorf("the cached listing forked prlctl %d time(s); the cache is supposed to answer", got)
	}

	env.ClearCalls(t)
	var live []models.ParallelsVM
	if code := env.JSON(t, http.MethodGet, "/machines?noCache=true", nil, token, &live); code != http.StatusOK {
		t.Fatalf("GET /machines?noCache=true returned HTTP %d", code)
	}
	if got := env.CountCalls(t, pdenv.Argv("prlctl", "list")...); got == 0 {
		t.Error("noCache=true was answered from the cache; the caller explicitly asked for the hypervisor")
	}
	if len(live) != len(cached) {
		t.Errorf("the live inventory holds %d machines and the cache %d; they have to agree", len(live), len(cached))
	}

	names := map[string]bool{}
	for _, vm := range cached {
		names[vm.Name] = true
	}
	for _, want := range []string{fakeprlctl.UbuntuName, fakeprlctl.MacName, fakeprlctl.WindowsName} {
		if !names[want] {
			t.Errorf("%s is missing from the listing", want)
		}
	}
}

// TestApi_MachineList_TracksTheHypervisorWithoutBeingRefreshed checks that the
// cache the endpoint serves is the live one, not a snapshot taken at start-up.
// The user stopped the VM in the desktop; the console has to say so on its next
// poll without anyone forcing a sync.
func TestApi_MachineList_TracksTheHypervisorWithoutBeingRefreshed(t *testing.T) {
	requireHostEndpoints(t)
	env := pdenv.Boot(t, pdenv.WithAPI())
	token := env.Token(t)

	env.SetState(t, fakeprlctl.UbuntuID, "suspended")

	var machines []models.ParallelsVM
	if code := env.JSON(t, http.MethodGet, "/machines", nil, token, &machines); code != http.StatusOK {
		t.Fatalf("GET /machines returned HTTP %d", code)
	}
	for _, vm := range machines {
		if vm.ID == fakeprlctl.UbuntuID && vm.State != "suspended" {
			t.Errorf("the listing still says %q after the hypervisor reported it suspended", vm.State)
		}
	}
}

// TestApi_PowerOperation_RunsTheCommandAndStreamsTheResult is the round trip the
// desktop depends on: a REST call runs the command, the hypervisor reports the
// consequence, and the result reaches both the cache and the subscribed clients.
// Each half is tested elsewhere; what this catches is the seam — a stop that
// reaches prlctl but never the UI, or an event that updates the cache but is not
// broadcast.
func TestApi_PowerOperation_RunsTheCommandAndStreamsTheResult(t *testing.T) {
	requireHostEndpoints(t)
	env := pdenv.Boot(t, pdenv.WithAPI())
	stream := env.Subscribe(t, "pdfm")
	token := env.Token(t)

	env.ClearCalls(t)
	if code := env.JSON(t, http.MethodPost, "/machines/"+fakeprlctl.UbuntuID+"/stop", nil, token, nil); code >= 300 {
		t.Fatalf("POST /machines/%s/stop returned HTTP %d", fakeprlctl.UbuntuID, code)
	}
	env.WaitForCall(t, 20*time.Second, pdenv.Argv("prlctl", "stop", fakeprlctl.UbuntuID)...)

	// The command returning is not the end of the story: the hypervisor reports
	// the state on its own channel, and that is what the service trusts.
	env.QueueStateEvent(t, fakeprlctl.UbuntuID, "stopped")
	message := stream.Await(t, awaitEvent, "VM_STATE_CHANGED after the REST stop", func(m models.EventMessage) bool {
		return m.Message == "VM_STATE_CHANGED"
	})
	var change models.VmStateChange
	pdenv.Body(t, message, &change)
	if change.VmID != fakeprlctl.UbuntuID || change.CurrentState != "stopped" || change.PreviousState != "running" {
		t.Errorf("VM_STATE_CHANGED = %+v, want running -> stopped for %s", change, fakeprlctl.UbuntuID)
	}

	var machines []models.ParallelsVM
	if code := env.JSON(t, http.MethodGet, "/machines", nil, token, &machines); code != http.StatusOK {
		t.Fatalf("GET /machines returned HTTP %d", code)
	}
	for _, vm := range machines {
		if vm.ID == fakeprlctl.UbuntuID && vm.State != "stopped" {
			t.Errorf("the listing says %q after the whole round trip", vm.State)
		}
	}
}

// TestApi_PowerOperation_ReportsWhatTheToolRefused covers the failure the user
// sees most: asking for something the hypervisor will not do. The CLI's complaint
// has to reach the caller, not be swallowed into a 200.
func TestApi_PowerOperation_ReportsWhatTheToolRefused(t *testing.T) {
	requireHostEndpoints(t)
	env := pdenv.Boot(t, pdenv.WithAPI())
	token := env.Token(t)

	// Ubuntu is running; asking to stop it again while it is being stopped is the
	// classic race, so script the tool to refuse.
	env.FailNext(t, pdenv.Argv("prlctl", "stop", fakeprlctl.UbuntuID), 1,
		"ERR Can't stop the VM: The virtual machine is not running.\n")

	code, body := env.Raw(t, http.MethodPost, "/machines/"+fakeprlctl.UbuntuID+"/stop", token)
	if code == http.StatusOK {
		t.Fatalf("the stop succeeded although prlctl refused it. Body: %s", body)
	}
	if !strings.Contains(body, "not running") {
		t.Errorf("the refusal did not reach the caller (HTTP %d): %s", code, body)
	}
}

// TestApi_Snapshots_AreTakenListedAndDeletedThroughTheRestLayer walks the
// snapshot endpoints a user presses: take one, list the tree, delete it. The
// identifiers printed by prlctl in prose have to survive every hop, including the
// database mirror the listing is served from.
func TestApi_Snapshots_AreTakenListedAndDeletedThroughTheRestLayer(t *testing.T) {
	requireHostEndpoints(t)
	env := pdenv.Boot(t, pdenv.WithAPI())
	env.InitSnapshotTreeInDB(t)
	token := env.Token(t)

	var created models.ListVMSnapshotResponse
	code := env.JSON(t, http.MethodPost, "/machines/"+fakeprlctl.WindowsID+"/snapshots",
		models.CreateVMSnapshotRequest{SnapshotName: "before-upgrade", SnapshotDescription: "via REST"}, token, &created)
	if code >= 300 {
		t.Fatalf("POST snapshots returned HTTP %d", code)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "snapshot", fakeprlctl.WindowsID,
		"-n", "before-upgrade", "-d", "via REST")...)

	var tree models.ListVMSnapshotResponse
	if code := env.JSON(t, http.MethodGet, "/machines/"+fakeprlctl.WindowsID+"/snapshots?groupByParent=true",
		nil, token, &tree); code != http.StatusAccepted {
		t.Fatalf("GET snapshots returned HTTP %d, want 202", code)
	}
	names := map[string]models.VMSnapshot{}
	var walk func(nodes []models.VMSnapshot)
	walk = func(nodes []models.VMSnapshot) {
		for _, node := range nodes {
			names[node.Name] = node
			walk(node.Children)
		}
	}
	walk(tree.Snapshots)
	for _, want := range []string{"base", "after-update", "before-upgrade"} {
		if _, ok := names[want]; !ok {
			t.Errorf("%s is missing from the tree the API served: %+v", want, tree.Snapshots)
		}
	}
	// The nesting is the product: after-update hangs under base.
	if child := names["after-update"]; child.Parent != names["base"].ID {
		t.Errorf("after-update hangs under %q, want the base snapshot %q", child.Parent, names["base"].ID)
	}

	createdID := names["before-upgrade"].ID
	if createdID == "" {
		t.Fatal("the snapshot the API created came back without an identifier")
	}
	code = env.JSON(t, http.MethodDelete, "/machines/"+fakeprlctl.WindowsID+"/snapshots/"+createdID,
		models.DeleteVMSnapshotRequest{}, token, nil)
	if code >= 300 {
		t.Fatalf("DELETE snapshot returned HTTP %d", code)
	}
	env.RequireArgv(t, pdenv.Argv("prlctl", "snapshot-delete", fakeprlctl.WindowsID, "--id", createdID)...)
}

// TestWebSocket_RequiresACredential is the same leak as the REST one, one layer
// down: the event stream carries the whole inventory in its broadcasts.
func TestWebSocket_RequiresACredential(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())

	connection, response, err := websocket.DefaultDialer.Dial(env.WSURL("/ws/subscribe"), nil)
	if err == nil {
		_ = connection.Close()
		t.Fatal("the event stream accepted an anonymous client")
	}
	if response != nil && response.StatusCode != http.StatusUnauthorized {
		t.Errorf("an anonymous subscribe got HTTP %d, want 401", response.StatusCode)
	}
}

// TestWebSocket_AcknowledgesTheSubscription pins the handshake every client waits
// for. The desktop decides it is connected — and stops showing "reconnecting" —
// when this frame arrives with its own identifier and the types it was given.
func TestWebSocket_AcknowledgesTheSubscription(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())

	stream := env.Subscribe(t, "pdfm")
	ack := stream.Ack(t, 10*time.Second)
	if ack.ClientID == "" {
		t.Error("the acknowledgement came without a client identifier; the client cannot unsubscribe")
	}
	if len(ack.Subscriptions) == 0 {
		t.Error("the acknowledgement came with an empty subscription list; the client asked for pdfm")
	}
}
