//go:build prlctl_integration

package prlctl_test

import (
	"net/http"
	"sort"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
)

// TestBootWiresTheServiceToTheFake is the harness's own acceptance test. If it
// fails, nothing else in this suite means anything: it proves the service
// resolved prlctl to the sandbox shim, read its inventory through the real
// exec path, and considers the desktop usable.
func TestBootWiresTheServiceToTheFake(t *testing.T) {
	env := pdenv.Boot(t)

	if !env.Service.Installed() {
		t.Fatal("the service does not consider Parallels Desktop installed, so every code path below short-circuits")
	}
	if !env.Service.IsLicensed() {
		t.Fatal("the service does not consider the license valid; GetInfo should have set it from the fake's prlsrvctl output")
	}
	if !serviceprovider.Get().IsParallelsDesktopAvailable() {
		t.Fatal("serviceprovider reports Parallels Desktop as unavailable")
	}

	// The inventory has to come back through the real command path, not from
	// anything the harness handed the service in-process.
	vms, err := env.Service.GetVms(env.Ctx, "")
	if err != nil {
		t.Fatalf("GetVms failed: %v", err)
	}
	got := names(vms)
	want := []string{fakeprlctl.MacName, fakeprlctl.UbuntuName, fakeprlctl.WindowsName}
	if !equalStrings(got, want) {
		t.Fatalf("GetVms returned %v, want %v", got, want)
	}

	// And the call log proves it went through the CLI.
	if env.CountCalls(t, pdenv.Argv("prlctl", "list")...) == 0 {
		t.Fatalf("no `prlctl list` was recorded; the VMs did not come from the fake CLI.\n%s", callsOf(env, t))
	}
}

func TestBootServesTheV1ApiAndRejectsAnonymous(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithAPI())

	code, body := env.Raw(t, http.MethodGet, "/ws/stats", "")
	if code != http.StatusUnauthorized {
		t.Fatalf("GET /ws/stats without a token returned %d, want 401. Body: %s", code, body)
	}

	token := env.Token(t)
	var stats models.EventEmitterStats
	if code := env.JSON(t, http.MethodGet, "/ws/stats", nil, token, &stats); code != http.StatusOK {
		t.Fatalf("GET /ws/stats returned %d, want 200", code)
	}
	if stats.StartTime.IsZero() {
		t.Fatalf("the stats payload has no start time: %+v", stats)
	}

	// A websocket subscriber must show up in the stats, which is also proof
	// the upgrade path works against this listener.
	stream := env.Subscribe(t, "pdfm")
	_ = stream
	pdenv.WaitFor(t, 5*time.Second, "the subscriber to be registered", func() bool {
		var refreshed models.EventEmitterStats
		if code := env.JSON(t, http.MethodGet, "/ws/stats", nil, token, &refreshed); code != http.StatusOK {
			return false
		}
		return refreshed.TotalClients >= 1
	})
}

func names(vms []models.ParallelsVM) []string {
	out := make([]string, 0, len(vms))
	for _, vm := range vms {
		out = append(out, vm.Name)
	}
	sort.Strings(out)
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func callsOf(env *pdenv.Env, t *testing.T) string {
	calls := env.Calls(t)
	out := ""
	for _, call := range calls {
		out += "\n  " + call.Role + " " + join(call.Argv)
	}
	return out
}

func join(argv []string) string {
	out := ""
	for i, arg := range argv {
		if i > 0 {
			out += " "
		}
		out += arg
	}
	return out
}
