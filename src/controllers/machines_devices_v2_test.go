package controllers

// Spike verification (card 01): the repo's first second API version. These
// tests stand up the listener the way startup.InitApi does — v1 default plus
// a non-default v2 — and drive real requests through the router to pin the
// findings that cards 06/07 build on:
//
//   - /api/v2/... routes register and dispatch to v2 handlers;
//   - the bare /api/... alias registered by Controller.Serve works for v2
//     controllers too (collision-free: v2 only adds paths v1 never had);
//   - v1 routes are unaffected by the second version;
//   - the auth/claims middleware chain applies to v2 routes exactly as it
//     does to v1 (401 without a token, never reaching the handler);
//   - GetFullPathPrefix keeps v1 as the default version.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/data"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/Parallels/prl-devops-service/serviceprovider"

	str "github.com/stretchr/testify/require"
)

func spikeCtx() basecontext.ApiContext {
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()
	return ctx
}

func spikeListener(t *testing.T) *restapi.HttpListener {
	t.Helper()

	t.Setenv(constants.API_PREFIX_ENV_VAR, "/api")
	config.New(spikeCtx())

	// The claims chain reaches the provider for API-key validation, so give it
	// a scratch JSON store (same setup as restapi/apikey_authorization_middleware_test.go).
	sp := serviceprovider.NewMockProvider()
	sp.JsonDatabase = data.NewJsonDatabase(spikeCtx(), filepath.Join(t.TempDir(), "spike_db.json"))

	listener := restapi.NewHttpListener()
	listener.Options.ApiPrefix = "/api"
	listener.WithVersion("Version 1", "v1", true)
	listener.WithVersion("Version 2", "v2", false)

	registerVirtualMachinesHandlers(spikeCtx(), "v1")
	registerVirtualMachineDevicesV2Handlers(spikeCtx(), "v2")

	// Controller.Start is what calls Serve in production; drive it the same way.
	for _, controller := range listener.Controllers {
		_ = controller.Serve()
	}

	return listener
}

func TestV2Spike_RoutesRegisterUnderTheSecondVersion(t *testing.T) {
	listener := spikeListener(t)

	var v2Paths, v1Paths []string
	for _, controller := range listener.Controllers {
		switch controller.GetVersion().Version {
		case "Version 2":
			v2Paths = append(v2Paths, controller.Path())
		case "Version 1":
			v1Paths = append(v1Paths, controller.Path())
		}
	}

	str.NotEmpty(t, v2Paths, "v2 controllers must resolve to a registered version")
	str.Contains(t, v2Paths, "/api/v2/machines/{id}/devices-spike")
	// Finding: the bare /api/... alias that Controller.Serve registers for a
	// versioned controller is router-level only — it never appears as a second
	// entry in listener.Controllers. Its registration is verified at runtime in
	// TestV2Spike_ClaimsMiddlewareAppliesToV2.
	str.NotEmpty(t, v1Paths, "v1 registration must be untouched")
	str.Contains(t, v1Paths, "/api/v1/machines/{id}/set")

	// The default version stays v1: everything built on GetFullPathPrefix
	// (swagger, URL builders) keeps pointing at v1.
	str.True(t, strings.HasSuffix(listener.GetFullPathPrefix(), "v1"),
		"default prefix must stay v1, got %q", listener.GetFullPathPrefix())
}

func TestV2Spike_ClaimsMiddlewareAppliesToV2(t *testing.T) {
	listener := spikeListener(t)

	probe := func(t *testing.T, method, target string, want int) {
		t.Helper()
		recorder := httptest.NewRecorder()
		listener.Router.ServeHTTP(recorder, httptest.NewRequest(method, target, nil))
		str.Equal(t, want, recorder.Code, target)
	}

	// Claimed v2 route without a token: the auth chain answers, not the handler
	// (401 would mean routed-and-guarded; 404 would mean not routed at all).
	probe(t, http.MethodGet, "/api/v2/machines/qa-1/devices-spike", http.StatusUnauthorized)
	// The bare alias is guarded the same way (finding: Serve registers the
	// versionless alias for v2 controllers, and v1 has taken no such path).
	probe(t, http.MethodGet, "/api/machines/qa-1/devices-spike", http.StatusUnauthorized)
	// Negative control: an unknown path under the same prefix really 404s.
	probe(t, http.MethodGet, "/api/v2/machines/qa-1/definitely-not-registered", http.StatusNotFound)
	// v1 behaves exactly as before (the /set route is PUT, carries UPDATE_VM_CLAIM).
	probe(t, http.MethodPut, "/api/v1/machines/qa-1/set", http.StatusUnauthorized)
}

func TestV2Spike_HandlerDispatchUnderV2(t *testing.T) {
	listener := spikeListener(t)

	// An unclaimed twin of the spike handler proves the mux actually dispatches
	// the /v2 path to the handler body (the claimed probe above proves the
	// guard runs; this one proves the handler is reachable).
	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion("v2").
		WithPath("/machines/{id}/devices-spike-open").
		WithHandler(VmDevicesSpikeHandler()).
		Register()
	for _, controller := range listener.Controllers {
		_ = controller.Serve()
	}

	recorder := httptest.NewRecorder()
	listener.Router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v2/machines/qa-1/devices-spike-open", nil))

	str.Equal(t, http.StatusOK, recorder.Code)
	var body map[string]string
	str.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	str.Equal(t, "v2-devices", body["spike"])
	str.Equal(t, "qa-1", body["id"])
}
