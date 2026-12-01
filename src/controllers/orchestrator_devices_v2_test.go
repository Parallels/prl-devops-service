package controllers

// Orchestrator v2 device routes (card 07): registration, claims copied from
// the v1 orchestrator VM routes, boundary validation. The forwarding itself
// (and its status/body fidelity) is covered in the orchestrator package.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/gorilla/mux"

	str "github.com/stretchr/testify/require"
)

func orchestratorDevicesListener(t *testing.T) *restapi.HttpListener {
	t.Helper()

	t.Setenv(constants.API_PREFIX_ENV_VAR, "/api")
	config.New(devicesCtx())

	listener := restapi.NewHttpListener()
	listener.Options.ApiPrefix = "/api"
	listener.WithVersion("Version 1", "v1", true)
	listener.WithVersion("Version 2", "v2", false)

	registerOrchestratorDevicesV2Handlers(devicesCtx(), "v2")
	for _, controller := range listener.Controllers {
		_ = controller.Serve()
	}
	return listener
}

func TestV2OrchestratorDevices_RoutesAndClaimsRegistered(t *testing.T) {
	listener := orchestratorDevicesListener(t)

	type route struct {
		path   string
		method string
		claim  string
	}
	want := []route{}
	for _, family := range []string{
		"/api/v2/orchestrator/machines/{id}/devices",
		"/api/v2/orchestrator/hosts/{id}/machines/{vmId}/devices",
	} {
		want = append(want,
			route{family, "GET", constants.LIST_CLAIM},
			route{family + "/{name}", "GET", constants.LIST_CLAIM},
			route{family, "POST", constants.UPDATE_CLAIM},
			route{family + "/{name}", "PATCH", constants.UPDATE_CLAIM},
			route{family + "/{name}", "DELETE", constants.UPDATE_CLAIM},
			route{family + "/{name}/connect", "POST", constants.UPDATE_CLAIM},
			route{family + "/{name}/disconnect", "POST", constants.UPDATE_CLAIM},
		)
	}

	seen := map[route]bool{}
	for _, controller := range listener.Controllers {
		if controller.GetVersion().Version != "Version 2" {
			continue
		}
		for _, w := range want {
			if controller.Path() == w.path && string(controller.Method) == w.method &&
				len(controller.RequiredClaims) == 1 && controller.RequiredClaims[0] == w.claim {
				seen[w] = true
			}
		}
	}
	for _, w := range want {
		str.True(t, seen[w], "route %s %s with claim %s must be registered under v2", w.method, w.path, w.claim)
	}
}

func TestV2OrchestratorDevices_ClaimsMiddlewareApplies(t *testing.T) {
	listener := orchestratorDevicesListener(t)

	probe := func(t *testing.T, method, target string, want int) {
		t.Helper()
		recorder := httptest.NewRecorder()
		listener.Router.ServeHTTP(recorder, httptest.NewRequest(method, target, nil))
		str.Equal(t, want, recorder.Code, method+" "+target)
	}

	probe(t, http.MethodGet, "/api/v2/orchestrator/machines/qa-1/devices", http.StatusUnauthorized)
	probe(t, http.MethodPost, "/api/v2/orchestrator/machines/qa-1/devices", http.StatusUnauthorized)
	probe(t, http.MethodPatch, "/api/v2/orchestrator/machines/qa-1/devices/hdd0", http.StatusUnauthorized)
	probe(t, http.MethodDelete, "/api/v2/orchestrator/hosts/h-1/machines/qa-1/devices/hdd0", http.StatusUnauthorized)
	probe(t, http.MethodPost, "/api/v2/orchestrator/hosts/h-1/machines/qa-1/devices/cdrom0/connect", http.StatusUnauthorized)
	probe(t, http.MethodGet, "/api/v2/orchestrator/hosts/h-1/machines/qa-1/devices/nope/not/here", http.StatusNotFound)
}

func TestV2OrchestratorDevices_BoundaryValidation(t *testing.T) {
	config.New(basecontext.NewBaseContext())

	// Invalid bodies/queries are rejected before the orchestrator service is
	// ever asked to forward anything.
	recorder, apiResp := deviceCall(t, AddOrchestratorVirtualMachineDeviceV2Handler(), http.MethodPost,
		"/api/v2/orchestrator/machines/qa-1/devices",
		models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{}},
		map[string]string{"id": "qa-1"}, "")
	str.Equal(t, 400, recorder.Code, recorder.Body.String())
	str.Contains(t, apiResp.Message, "size_mb")
	str.Equal(t, models.DeviceSlugInvalidRequest, apiResp.Stack[0].Error)

	recorder, apiResp = deviceCall(t, RemoveOrchestratorHostVirtualMachineDeviceV2Handler(), http.MethodDelete,
		"/api/v2/orchestrator/hosts/h-1/machines/qa-1/devices/hdd0", nil,
		map[string]string{"id": "h-1", "vmId": "qa-1", "name": "hdd0"}, "image=destroy_force")
	str.Equal(t, 400, recorder.Code, recorder.Body.String())
	str.Contains(t, apiResp.Message, "requires confirm")

	r := httptest.NewRequest(http.MethodPost, "/api/v2/orchestrator/machines/qa-1/devices", strings.NewReader("{broken"))
	r.Header.Set("Content-Type", "application/json")
	r = mux.SetURLVars(r, map[string]string{"id": "qa-1"})
	bad := httptest.NewRecorder()
	AddOrchestratorVirtualMachineDeviceV2Handler()(bad, r)
	str.Equal(t, 400, bad.Code)
	str.Contains(t, bad.Body.String(), "Invalid request body")
}
