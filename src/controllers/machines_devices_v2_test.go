package controllers

// v2 device controllers (card 06): the service is faked through
// vmDeviceOpsGetter; version registration and the claims middleware are
// driven through the real router the way startup.InitApi does.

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
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	"github.com/gorilla/mux"

	str "github.com/stretchr/testify/require"
)

// ---- fake service ----

type fakeDeviceOps struct {
	calls []string

	listResult *models.VmDeviceList
	devResult  *models.VmDevice
	mutResult  *models.VmDeviceMutationResponse
	err        error

	addReq   models.VmDeviceAddRequest
	patchReq models.VmDevicePatchRequest
	removeQ  models.VmDeviceRemoveQuery
	connect  *bool
}

func (f *fakeDeviceOps) ListVmDevices(ctx basecontext.ApiContext, vmID string) (*models.VmDeviceList, error) {
	f.calls = append(f.calls, "list:"+vmID)
	return f.listResult, f.err
}

func (f *fakeDeviceOps) GetVmDevice(ctx basecontext.ApiContext, vmID, name string) (*models.VmDevice, error) {
	f.calls = append(f.calls, "get:"+vmID+":"+name)
	return f.devResult, f.err
}

func (f *fakeDeviceOps) AddVmDevice(ctx basecontext.ApiContext, vmID string, req models.VmDeviceAddRequest) (*models.VmDeviceMutationResponse, error) {
	f.calls = append(f.calls, "add:"+vmID)
	f.addReq = req
	return f.mutResult, f.err
}

func (f *fakeDeviceOps) PatchVmDevice(ctx basecontext.ApiContext, vmID, name string, req models.VmDevicePatchRequest) (*models.VmDeviceMutationResponse, error) {
	f.calls = append(f.calls, "patch:"+vmID+":"+name)
	f.patchReq = req
	return f.mutResult, f.err
}

func (f *fakeDeviceOps) RemoveVmDevice(ctx basecontext.ApiContext, vmID, name string, q models.VmDeviceRemoveQuery) (*models.VmDeviceMutationResponse, error) {
	f.calls = append(f.calls, "remove:"+vmID+":"+name)
	f.removeQ = q
	return f.mutResult, f.err
}

func (f *fakeDeviceOps) ConnectVmDevice(ctx basecontext.ApiContext, vmID, name string, connect bool) (*models.VmDeviceMutationResponse, error) {
	f.calls = append(f.calls, "connect:"+vmID+":"+name)
	f.connect = &connect
	return f.mutResult, f.err
}

func useFakeDeviceOps(t *testing.T, fake vmDeviceOps) {
	t.Helper()
	old := vmDeviceOpsGetter
	vmDeviceOpsGetter = func() vmDeviceOps { return fake }
	t.Cleanup(func() { vmDeviceOpsGetter = old })
}

// deviceServiceError builds the shape the service produces: slug in
// Stack[0].Error, data in Stack[0].Description, human text in the message.
func deviceServiceError(code int, slug, message, data string) *errors.SystemError {
	e := errors.NewWithCodef(code, "%s", message)
	item := errors.StackItem{Error: slug}
	if data != "" {
		payload := data
		item.Description = &payload
	}
	e.Stack = []errors.StackItem{item}
	return e
}

func deviceCall(t *testing.T, handler restapi.ControllerHandler, method, target string, body interface{}, vars map[string]string, query string) (*httptest.ResponseRecorder, models.ApiErrorResponse) {
	t.Helper()
	var r *http.Request
	if body == nil {
		r = httptest.NewRequest(method, target, nil)
	} else {
		raw, err := json.Marshal(body)
		str.NoError(t, err)
		r = httptest.NewRequest(method, target, strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
	}
	if query != "" {
		r.URL.RawQuery = query
	}
	r = mux.SetURLVars(r, vars)
	recorder := httptest.NewRecorder()
	handler(recorder, r)
	var apiResp models.ApiErrorResponse
	if recorder.Body.Len() > 0 {
		_ = json.Unmarshal(recorder.Body.Bytes(), &apiResp)
	}
	return recorder, apiResp
}

func sampleMutation() *models.VmDeviceMutationResponse {
	return &models.VmDeviceMutationResponse{
		Operation: models.VmDeviceOperationAdd,
		VmID:      "qa-1",
		VmState:   "stopped",
		Device:    &models.VmDevice{Name: "hdd1", Type: "hdd", Enabled: true, SizeMB: 1024},
	}
}

// ---- router-level: registration, claims ----

func devicesListener(t *testing.T) *restapi.HttpListener {
	t.Helper()

	t.Setenv(constants.API_PREFIX_ENV_VAR, "/api")
	config.New(devicesCtx())

	// The claims chain reaches the provider for API-key validation, so give
	// it a scratch JSON store (as the apikey middleware tests do).
	sp := serviceprovider.NewMockProvider()
	sp.JsonDatabase = data.NewJsonDatabase(devicesCtx(), filepath.Join(t.TempDir(), "devices_db.json"))

	listener := restapi.NewHttpListener()
	listener.Options.ApiPrefix = "/api"
	listener.WithVersion("Version 1", "v1", true)
	listener.WithVersion("Version 2", "v2", false)

	registerVirtualMachinesHandlers(devicesCtx(), "v1")
	registerVirtualMachineDevicesV2Handlers(devicesCtx(), "v2")
	for _, controller := range listener.Controllers {
		_ = controller.Serve()
	}
	return listener
}

func devicesCtx() basecontext.ApiContext {
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()
	return ctx
}

func TestV2Devices_RoutesAndClaimsRegistered(t *testing.T) {
	listener := devicesListener(t)

	type route struct {
		path   string
		method string
		claim  string
	}
	want := []route{
		{"/api/v2/machines/{id}/devices", "GET", constants.LIST_VM_CLAIM},
		{"/api/v2/machines/{id}/devices/{name}", "GET", constants.LIST_VM_CLAIM},
		{"/api/v2/machines/{id}/devices", "POST", constants.UPDATE_VM_CLAIM},
		{"/api/v2/machines/{id}/devices/{name}", "PATCH", constants.UPDATE_VM_CLAIM},
		{"/api/v2/machines/{id}/devices/{name}", "DELETE", constants.UPDATE_VM_CLAIM},
		{"/api/v2/machines/{id}/devices/{name}/connect", "POST", constants.UPDATE_VM_CLAIM},
		{"/api/v2/machines/{id}/devices/{name}/disconnect", "POST", constants.UPDATE_VM_CLAIM},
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

	// v1 untouched, default version still v1 (swagger/URL builders rely on it).
	str.True(t, strings.HasSuffix(listener.GetFullPathPrefix(), "v1"),
		"default prefix must stay v1, got %q", listener.GetFullPathPrefix())
}

func TestV2Devices_ClaimsMiddlewareApplies(t *testing.T) {
	listener := devicesListener(t)

	probe := func(t *testing.T, method, target string, want int) {
		t.Helper()
		recorder := httptest.NewRecorder()
		listener.Router.ServeHTTP(recorder, httptest.NewRequest(method, target, nil))
		str.Equal(t, want, recorder.Code, method+" "+target)
	}

	probe(t, http.MethodGet, "/api/v2/machines/qa-1/devices", http.StatusUnauthorized)
	probe(t, http.MethodGet, "/api/v2/machines/qa-1/devices/hdd0", http.StatusUnauthorized)
	probe(t, http.MethodPost, "/api/v2/machines/qa-1/devices", http.StatusUnauthorized)
	probe(t, http.MethodPatch, "/api/v2/machines/qa-1/devices/hdd0", http.StatusUnauthorized)
	probe(t, http.MethodDelete, "/api/v2/machines/qa-1/devices/hdd0", http.StatusUnauthorized)
	probe(t, http.MethodPost, "/api/v2/machines/qa-1/devices/cdrom0/connect", http.StatusUnauthorized)
	probe(t, http.MethodPost, "/api/v2/machines/qa-1/devices/cdrom0/disconnect", http.StatusUnauthorized)
	// The bare /api alias is guarded the same way (Controller.Serve registers it).
	probe(t, http.MethodGet, "/api/machines/qa-1/devices", http.StatusUnauthorized)
	// Negative control: nothing answers under the device tree that is not registered.
	probe(t, http.MethodGet, "/api/v2/machines/qa-1/devices/definitely/not/registered", http.StatusNotFound)
}

func TestV2Devices_HandlerDispatchUnderV2(t *testing.T) {
	listener := devicesListener(t)
	fake := &fakeDeviceOps{listResult: &models.VmDeviceList{Devices: []models.VmDevice{{Name: "hdd0", Type: "hdd"}}}}
	useFakeDeviceOps(t, fake)

	// Unclaimed twin of the real list handler proves the mux dispatches the
	// /v2 path into the handler body (the probes above prove the guard runs).
	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion("v2").
		WithPath("/machines/{id}/devices-open").
		WithHandler(ListVmDevicesHandler()).
		Register()
	for _, controller := range listener.Controllers {
		_ = controller.Serve()
	}

	recorder := httptest.NewRecorder()
	listener.Router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v2/machines/qa-1/devices-open", nil))

	str.Equal(t, http.StatusOK, recorder.Code)
	var body models.VmDeviceList
	str.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	str.Len(t, body.Devices, 1)
	str.Equal(t, "hdd0", body.Devices[0].Name)
	str.Equal(t, []string{"list:qa-1"}, fake.calls)
}

// ---- handler-level: status codes, validation, error mapping ----

func TestV2Devices_HappyPaths(t *testing.T) {
	tests := []struct {
		name    string
		handler restapi.ControllerHandler
		method  string
		path    string
		vars    map[string]string
		body    interface{}
		query   string
		want    int
		call    string
	}{
		{"list", ListVmDevicesHandler(), http.MethodGet, "/api/v2/machines/qa-1/devices",
			map[string]string{"id": "qa-1"}, nil, "", 200, "list:qa-1"},
		{"get", GetVmDeviceHandler(), http.MethodGet, "/api/v2/machines/qa-1/devices/hdd0",
			map[string]string{"id": "qa-1", "name": "hdd0"}, nil, "", 200, "get:qa-1:hdd0"},
		{"add", AddVmDeviceHandler(), http.MethodPost, "/api/v2/machines/qa-1/devices",
			map[string]string{"id": "qa-1"}, models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 1024}}, "", 201, "add:qa-1"},
		{"patch", PatchVmDeviceHandler(), http.MethodPatch, "/api/v2/machines/qa-1/devices/hdd0",
			map[string]string{"id": "qa-1", "name": "hdd0"}, models.VmDevicePatchRequest{Enabled: boolPointer(false)}, "", 200, "patch:qa-1:hdd0"},
		{"remove", RemoveVmDeviceHandler(), http.MethodDelete, "/api/v2/machines/qa-1/devices/hdd0",
			map[string]string{"id": "qa-1", "name": "hdd0"}, nil, "image=destroy", 200, "remove:qa-1:hdd0"},
		{"connect", ConnectVmDeviceHandler(true), http.MethodPost, "/api/v2/machines/qa-1/devices/cdrom0/connect",
			map[string]string{"id": "qa-1", "name": "cdrom0"}, nil, "", 200, "connect:qa-1:cdrom0"},
		{"disconnect", ConnectVmDeviceHandler(false), http.MethodPost, "/api/v2/machines/qa-1/devices/cdrom0/disconnect",
			map[string]string{"id": "qa-1", "name": "cdrom0"}, nil, "", 200, "connect:qa-1:cdrom0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeDeviceOps{
				listResult: &models.VmDeviceList{Devices: []models.VmDevice{}, BootOrder: "hdd0", VmState: "stopped"},
				devResult:  &models.VmDevice{Name: "hdd0", Type: "hdd", Enabled: true},
				mutResult:  sampleMutation(),
			}
			useFakeDeviceOps(t, fake)

			recorder, _ := deviceCall(t, tc.handler, tc.method, tc.path, tc.body, tc.vars, tc.query)
			str.Equal(t, tc.want, recorder.Code, recorder.Body.String())
			str.Equal(t, []string{tc.call}, fake.calls)
		})
	}
}

func boolPointer(v bool) *bool { return &v }

func TestV2Devices_AddEchoAndQueryPassThrough(t *testing.T) {
	fake := &fakeDeviceOps{mutResult: sampleMutation()}
	useFakeDeviceOps(t, fake)

	recorder, _ := deviceCall(t, AddVmDeviceHandler(), http.MethodPost, "/api/v2/machines/qa-1/devices",
		models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 1024}},
		map[string]string{"id": "qa-1"}, "")
	str.Equal(t, 201, recorder.Code)
	var resp models.VmDeviceMutationResponse
	str.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	str.Equal(t, "add", resp.Operation)
	str.Equal(t, "hdd1", resp.Device.Name)
	str.Equal(t, int64(1024), fake.addReq.Hdd.SizeMB)

	fake = &fakeDeviceOps{mutResult: &models.VmDeviceMutationResponse{Operation: "remove", VmID: "qa-1"}}
	useFakeDeviceOps(t, fake)
	recorder, _ = deviceCall(t, RemoveVmDeviceHandler(), http.MethodDelete, "/api/v2/machines/qa-1/devices/hdd0", nil,
		map[string]string{"id": "qa-1", "name": "hdd0"}, "image=destroy_force&confirm=hdd0")
	str.Equal(t, 200, recorder.Code)
	str.Equal(t, "destroy_force", fake.removeQ.Image)
	str.Equal(t, "hdd0", fake.removeQ.Confirm)
}

func TestV2Devices_InvalidBodyIs400(t *testing.T) {
	useFakeDeviceOps(t, &fakeDeviceOps{mutResult: sampleMutation()})

	r := httptest.NewRequest(http.MethodPost, "/api/v2/machines/qa-1/devices", strings.NewReader("{not json"))
	r.Header.Set("Content-Type", "application/json")
	r = mux.SetURLVars(r, map[string]string{"id": "qa-1"})
	recorder := httptest.NewRecorder()
	AddVmDeviceHandler()(recorder, r)

	str.Equal(t, 400, recorder.Code)
	str.Contains(t, recorder.Body.String(), "Invalid request body")
}

func TestV2Devices_ValidationRejections(t *testing.T) {
	useFakeDeviceOps(t, &fakeDeviceOps{mutResult: sampleMutation()})

	tests := []struct {
		name    string
		handler restapi.ControllerHandler
		method  string
		body    interface{}
		query   string
		message string
	}{
		{"add with the wrong sub-object", AddVmDeviceHandler(), http.MethodPost,
			models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 1024},
				Net: &models.VmDeviceNetAdd{NetType: "shared"}}, "", "only the hdd object"},
		{"add hdd without size or image", AddVmDeviceHandler(), http.MethodPost,
			models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{}}, "", "size_mb"},
		{"patch with nothing to change", PatchVmDeviceHandler(), http.MethodPatch,
			models.VmDevicePatchRequest{}, "", "at least one field"},
		{"delete destroy_force without confirm", RemoveVmDeviceHandler(), http.MethodDelete,
			nil, "image=destroy_force", "requires confirm"},
		{"delete with an unknown image mode", RemoveVmDeviceHandler(), http.MethodDelete,
			nil, "image=obliterate", "must be one of"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			recorder, apiResp := deviceCall(t, tc.handler, tc.method, "/api/v2/machines/qa-1/devices/hdd0", tc.body,
				map[string]string{"id": "qa-1", "name": "hdd0"}, tc.query)
			str.Equal(t, 400, recorder.Code, recorder.Body.String())
			str.Contains(t, apiResp.Message, tc.message)
			// plan §3.5: every mapped failure carries its slug in Stack[0].Error.
			str.NotEmpty(t, apiResp.Stack, "slug must travel in Stack[0].Error")
			str.Equal(t, models.DeviceSlugInvalidRequest, apiResp.Stack[0].Error)
		})
	}
}

func TestV2Devices_ServiceErrorMapping(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		wantStatus  int
		wantSlug    string
		wantMessage string
		wantDescrip string
	}{
		{"unknown vm", deviceServiceError(404, models.DeviceSlugNotFound, "virtual machine ghost not found", ""),
			404, models.DeviceSlugNotFound, "ghost not found", ""},
		{"image in use", deviceServiceError(409, models.DeviceSlugImageInUse, "image is attached elsewhere",
			"/Images/ubuntu.iso is attached to virtual machine other as hdd0"),
			409, models.DeviceSlugImageInUse, "attached elsewhere", "/Images/ubuntu.iso is attached to virtual machine other as hdd0"},
		{"snapshot in use", deviceServiceError(409, models.DeviceSlugSnapshotInUse, "snapshots reference this disk", "e5, e6"),
			409, models.DeviceSlugSnapshotInUse, "snapshots reference", "e5, e6"},
		{"restart required", deviceServiceError(409, models.DeviceSlugRestartRequired, "prlctl refused the live switch", ""),
			409, models.DeviceSlugRestartRequired, "live switch", ""},
		{"vm running", deviceServiceError(409, models.DeviceSlugVmRunning, "the virtual machine must be stopped", ""),
			409, models.DeviceSlugVmRunning, "must be stopped", ""},
		{"already exists", deviceServiceError(409, models.DeviceSlugAlreadyExists, "only one sound device is supported", ""),
			409, models.DeviceSlugAlreadyExists, "sound device", ""},
		{"invalid image", deviceServiceError(400, models.DeviceSlugInvalidImage, "no such file: /Images/missing.iso", "/Images/missing.iso"),
			400, models.DeviceSlugInvalidImage, "no such file", "/Images/missing.iso"},
		{"prlctl failed", deviceServiceError(500, models.DeviceSlugPrlctlFailed, "prlctl failed: Bad parameter", "Bad parameter"),
			500, models.DeviceSlugPrlctlFailed, "Bad parameter", "Bad parameter"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeDeviceOps{err: tc.err}
			useFakeDeviceOps(t, fake)

			recorder, apiResp := deviceCall(t, ListVmDevicesHandler(), http.MethodGet, "/api/v2/machines/qa-1/devices", nil,
				map[string]string{"id": "qa-1"}, "")
			str.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
			str.Contains(t, apiResp.Message, tc.wantMessage)
			str.NotEmpty(t, apiResp.Stack)
			str.Equal(t, tc.wantSlug, apiResp.Stack[0].Error)
			str.Equal(t, tc.wantDescrip, apiResp.Stack[0].Description)
		})
	}
}

func TestV2Devices_ServiceUnavailableIs503(t *testing.T) {
	old := vmDeviceOpsGetter
	vmDeviceOpsGetter = func() vmDeviceOps { return nil }
	t.Cleanup(func() { vmDeviceOpsGetter = old })

	recorder, apiResp := deviceCall(t, ListVmDevicesHandler(), http.MethodGet, "/api/v2/machines/qa-1/devices", nil,
		map[string]string{"id": "qa-1"}, "")
	str.Equal(t, 503, recorder.Code)
	str.Contains(t, apiResp.Message, "not available")
}

func TestV2Devices_FailedValidationNeverReachesTheService(t *testing.T) {
	fake := &fakeDeviceOps{mutResult: sampleMutation()}
	useFakeDeviceOps(t, fake)

	_, _ = deviceCall(t, AddVmDeviceHandler(), http.MethodPost, "/api/v2/machines/qa-1/devices",
		models.VmDeviceAddRequest{Type: "sound", Sound: nil}, map[string]string{"id": "qa-1"}, "")
	_, _ = deviceCall(t, RemoveVmDeviceHandler(), http.MethodDelete, "/api/v2/machines/qa-1/devices/hdd0", nil,
		map[string]string{"id": "qa-1", "name": "hdd0"}, "image=destroy_force")
	str.Empty(t, fake.calls, "the service must not be called with an invalid request")
}
