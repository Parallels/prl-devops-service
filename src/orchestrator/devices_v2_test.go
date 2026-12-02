package orchestrator

// v2 device forwarding (card 07): the host is an httptest.Server; assertions
// pin the verb/path/query/body forwarded, and that a non-2xx host answer
// keeps its status, message and Stack (409 snapshot_in_use must survive
// forwarding, not degrade to a generic 500).

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/data"
	dbmodels "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	"github.com/Parallels/prl-devops-service/serviceprovider/apiclient"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func deviceV2Host(url string) *dbmodels.OrchestratorHost {
	return &dbmodels.OrchestratorHost{ID: "host-1", Host: url, Enabled: true, State: "healthy"}
}

type deviceV2Probe struct {
	method    string
	path      string
	rawQuery  string
	body      string
	status    int
	respBody  string
	requested *bool
}

func deviceV2Server(t *testing.T, probe deviceV2Probe) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		assert.Equal(t, probe.method, r.Method)
		assert.Equal(t, probe.path, r.URL.Path)
		assert.Equal(t, probe.rawQuery, r.URL.RawQuery)
		if probe.body != "" {
			assert.JSONEq(t, probe.body, string(body))
		} else {
			assert.Empty(t, body)
		}
		if probe.requested != nil {
			*probe.requested = true
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(probe.status)
		_, _ = w.Write([]byte(probe.respBody))
	}))
}

func TestDeviceV2BaseUrlNormalisesTheVersionSegment(t *testing.T) {
	tests := []struct {
		name string
		host dbmodels.OrchestratorHost
		want string
	}{
		{"bare host gets api/v2", dbmodels.OrchestratorHost{Host: "http://127.0.0.1:9000"}, "http://127.0.0.1:9000/v2"},
		{"api prefix appends v2", dbmodels.OrchestratorHost{Host: "http://127.0.0.1:9000/api"}, "http://127.0.0.1:9000/api/v2"},
		{"versioned prefix is replaced", dbmodels.OrchestratorHost{Host: "http://127.0.0.1:9000/api/v1"}, "http://127.0.0.1:9000/api/v2"},
		{"schema/host/port via fields", dbmodels.OrchestratorHost{Host: "127.0.0.1", Port: "8881", Schema: "http", PathPrefix: "/api/v1"}, "http://127.0.0.1:8881/api/v2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u, err := deviceV2BaseUrl(&tc.host)
			require.NoError(t, err)
			assert.Equal(t, tc.want, u.String())
		})
	}
}

func TestCallHostDeviceV2ForwardsEveryOperation(t *testing.T) {
	mutationResp, _ := json.Marshal(models.VmDeviceMutationResponse{Operation: "add", VmID: "vm-1", VmState: "stopped"})
	listResp, _ := json.Marshal(models.VmDeviceList{Devices: []models.VmDevice{{Name: "hdd0", Type: "hdd"}}, BootOrder: "hdd0", VmState: "stopped"})
	addReq := models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 1024}}
	patchReq := models.VmDevicePatchRequest{Enabled: ptrTrue()}
	addBody, _ := json.Marshal(addReq)
	patchBody, _ := json.Marshal(patchReq)

	tests := []struct {
		name  string
		probe deviceV2Probe
		call  func(*OrchestratorService, *dbmodels.OrchestratorHost) error
	}{
		{"list", deviceV2Probe{method: "GET", path: "/api/v2/machines/vm-1/devices", status: 200, respBody: string(listResp)},
			func(s *OrchestratorService, h *dbmodels.OrchestratorHost) error {
				var dest models.VmDeviceList
				return s.CallHostDeviceV2(h, "vm-1", deviceV2Request{verb: apiclient.HttpClientServiceVerbGet, path: "/devices"}, &dest)
			}},
		{"get",
			deviceV2Probe{method: "GET", path: "/api/v2/machines/vm-1/devices/hdd0", status: 200, respBody: `{"name":"hdd0","type":"hdd","enabled":true}`},
			func(s *OrchestratorService, h *dbmodels.OrchestratorHost) error {
				var dest models.VmDevice
				return s.CallHostDeviceV2(h, "vm-1", deviceV2Request{verb: apiclient.HttpClientServiceVerbGet, path: "/devices/hdd0"}, &dest)
			}},
		{"add",
			deviceV2Probe{method: "POST", path: "/api/v2/machines/vm-1/devices", status: 201, respBody: string(mutationResp),
				body: string(addBody)},
			func(s *OrchestratorService, h *dbmodels.OrchestratorHost) error {
				var dest models.VmDeviceMutationResponse
				return s.CallHostDeviceV2(h, "vm-1", deviceV2Request{verb: apiclient.HttpClientServiceVerbPost, path: "/devices", body: addReq}, &dest)
			}},
		{"patch",
			deviceV2Probe{method: "PATCH", path: "/api/v2/machines/vm-1/devices/hdd0", status: 200, respBody: string(mutationResp),
				body: string(patchBody)},
			func(s *OrchestratorService, h *dbmodels.OrchestratorHost) error {
				var dest models.VmDeviceMutationResponse
				return s.CallHostDeviceV2(h, "vm-1", deviceV2Request{verb: apiclient.HttpClientServiceVerbPatch, path: "/devices/hdd0", body: patchReq}, &dest)
			}},
		{"remove",
			deviceV2Probe{method: "DELETE", path: "/api/v2/machines/vm-1/devices/hdd1", rawQuery: "confirm=hdd1&image=destroy_force", status: 200, respBody: string(mutationResp)},
			func(s *OrchestratorService, h *dbmodels.OrchestratorHost) error {
				var dest models.VmDeviceMutationResponse
				return s.CallHostDeviceV2(h, "vm-1", deviceV2Request{verb: apiclient.HttpClientServiceVerbDelete, path: "/devices/hdd1",
					query: map[string]string{"image": "destroy_force", "confirm": "hdd1"}}, &dest)
			}},
		{"connect",
			deviceV2Probe{method: "POST", path: "/api/v2/machines/vm-1/devices/cdrom0/connect", status: 200, respBody: string(mutationResp)},
			func(s *OrchestratorService, h *dbmodels.OrchestratorHost) error {
				var dest models.VmDeviceMutationResponse
				return s.CallHostDeviceV2(h, "vm-1", deviceV2Request{verb: apiclient.HttpClientServiceVerbPost, path: "/devices/cdrom0/connect"}, &dest)
			}},
		{"disconnect",
			deviceV2Probe{method: "POST", path: "/api/v2/machines/vm-1/devices/cdrom0/disconnect", status: 200, respBody: string(mutationResp)},
			func(s *OrchestratorService, h *dbmodels.OrchestratorHost) error {
				var dest models.VmDeviceMutationResponse
				return s.CallHostDeviceV2(h, "vm-1", deviceV2Request{verb: apiclient.HttpClientServiceVerbPost, path: "/devices/cdrom0/disconnect"}, &dest)
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := deviceV2Server(t, tc.probe)
			defer server.Close()
			svc := &OrchestratorService{ctx: basecontext.NewRootBaseContext()}
			err := tc.call(svc, deviceV2Host(server.URL+"/api/v1"))
			require.NoError(t, err)
		})
	}
}

func ptrTrue() *bool { v := true; return &v }

func TestCallHostDeviceV2PreservesHostFailures(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		body        string
		wantStatus  int
		wantSlug    string
		wantDescrip string
	}{
		{"409 snapshot_in_use round-trips with names", 409,
			`{"message":"snapshots reference this disk","code":409,"stack":[{"error":"snapshot_in_use","description":"e5, e6"}]}`,
			409, models.DeviceSlugSnapshotInUse, "e5, e6"},
		{"404 not_found keeps its slug", 404,
			`{"message":"virtual machine ghost not found","code":404,"stack":[{"error":"not_found"}]}`,
			404, models.DeviceSlugNotFound, ""},
		{"409 image_in_use keeps its data", 409,
			`{"message":"image is attached elsewhere","code":409,"stack":[{"error":"image_in_use","description":"/Images/x.iso is attached to virtual machine other as hdd0"}]}`,
			409, models.DeviceSlugImageInUse, "other as hdd0"},
		{"unparseable error body still keeps the status", 500,
			`not json`, 500, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := deviceV2Server(t, deviceV2Probe{method: "GET", path: "/api/v2/machines/vm-1/devices", status: tc.status, respBody: tc.body})
			defer server.Close()
			svc := &OrchestratorService{ctx: basecontext.NewRootBaseContext()}
			var dest models.VmDeviceList
			err := svc.CallHostDeviceV2(deviceV2Host(server.URL+"/api/v1"), "vm-1",
				deviceV2Request{verb: apiclient.HttpClientServiceVerbGet, path: "/devices"}, &dest)
			require.Error(t, err)
			sysErr, ok := err.(*errors.SystemError)
			require.True(t, ok, "forwarding must return a SystemError, got %T", err)
			assert.Equal(t, tc.wantStatus, sysErr.Code())
			if tc.wantSlug != "" {
				require.NotEmpty(t, sysErr.Stack)
				assert.Equal(t, tc.wantSlug, sysErr.Stack[0].Error)
				if tc.wantDescrip != "" {
					require.NotNil(t, sysErr.Stack[0].Description)
					assert.Contains(t, *sysErr.Stack[0].Description, tc.wantDescrip)
				}
			}
		})
	}
}

func TestCallHostDeviceV2UnreachableHostIs502(t *testing.T) {
	server := deviceV2Server(t, deviceV2Probe{method: "GET", path: "/api/v2/machines/vm-1/devices", status: 200, respBody: "{}"})
	url := server.URL
	server.Close()

	svc := &OrchestratorService{ctx: basecontext.NewRootBaseContext()}
	var dest models.VmDeviceList
	err := svc.CallHostDeviceV2(deviceV2Host(url+"/api/v1"), "vm-1",
		deviceV2Request{verb: apiclient.HttpClientServiceVerbGet, path: "/devices"}, &dest)
	require.Error(t, err)
	sysErr, ok := err.(*errors.SystemError)
	require.True(t, ok)
	assert.Equal(t, 502, sysErr.Code())
}

func TestDeviceV2HostGuardMatchesV1(t *testing.T) {
	require.EqualError(t, deviceV2HostGuard(nil, "h1"), "error 404: Host h1 not found")
	require.EqualError(t, deviceV2HostGuard(&dbmodels.OrchestratorHost{ID: "h1", Enabled: false, State: "healthy"}, "h1"),
		"error 400: Host h1 is disabled")
	require.EqualError(t, deviceV2HostGuard(&dbmodels.OrchestratorHost{ID: "h1", Enabled: true, State: "unhealthy"}, "h1"),
		"error 400: Host h1 is not healthy")
	require.NoError(t, deviceV2HostGuard(&dbmodels.OrchestratorHost{ID: "h1", Enabled: true, State: "healthy"}, "h1"))
}

func TestDeviceV2RouteFamiliesUseTheRegistry(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	ctx.DisableLog()
	db := data.NewJsonDatabase(ctx, filepath.Join(t.TempDir(), "devices-v2.json"))
	//nolint:staticcheck // legacy engine drain by design; the whole engine retires in v1.3.0 (#426)
	t.Cleanup(func() { _ = db.Disconnect(ctx) })
	serviceprovider.NewMockProvider().JsonDatabase = db

	var lastMethod, lastPath, lastQuery string
	var lastBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod, lastPath, lastQuery = r.Method, r.URL.Path, r.URL.RawQuery
		body, _ := io.ReadAll(r.Body)
		lastBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" && r.URL.Path == "/api/v2/machines/vm-1/devices" {
			_ = json.NewEncoder(w).Encode(models.VmDeviceList{Devices: []models.VmDevice{{Name: "hdd0", Type: "hdd"}}, VmState: "stopped"})
			return
		}
		_ = json.NewEncoder(w).Encode(models.VmDeviceMutationResponse{Operation: "remove", VmID: "vm-1", VmState: "stopped",
			Removed: &models.RemovedDevice{Name: "hdd1", Type: "hdd"}})
	}))
	defer server.Close()

	host, err := db.CreateOrchestratorHost(ctx, dbmodels.OrchestratorHost{
		Host: server.URL + "/api/v1", Enabled: true, State: "healthy"})
	require.NoError(t, err)
	require.NoError(t, db.UpsertOrchestratorHostVM(ctx, host.ID, dbmodels.VirtualMachine{ID: "vm-1", Name: "qa-1", HostId: host.ID}))

	svc := &OrchestratorService{ctx: ctx}

	// By-VM family resolves the VM through the registry and forwards.
	list, err := svc.ListVirtualMachineDevicesV2(ctx, "qa-1", false)
	require.NoError(t, err)
	require.Len(t, list.Devices, 1)
	assert.Equal(t, "GET", lastMethod)
	assert.Equal(t, "/api/v2/machines/vm-1/devices", lastPath) // vm.Name resolved to vm.ID, prefix moved to v2
	assert.Empty(t, lastBody)

	// By-host family resolves host + VM explicitly and forwards the query.
	resp, err := svc.RemoveHostVirtualMachineDeviceV2(ctx, host.ID, "vm-1", "hdd1", models.VmDeviceRemoveQuery{Image: "destroy"}, false)
	require.NoError(t, err)
	require.NotNil(t, resp.Removed)
	assert.Equal(t, "DELETE", lastMethod)
	assert.Equal(t, "/api/v2/machines/vm-1/devices/hdd1", lastPath)
	assert.Equal(t, "image=destroy", lastQuery)

	// Disabled/unhealthy hosts mirror the v1 errors, raised before any
	// forwarding (the guard runs first). Create forces Enabled=true, so the
	// flag is flipped through the update path.
	disabled, err := db.CreateOrchestratorHost(ctx, dbmodels.OrchestratorHost{
		Host: server.URL + "/off", Enabled: true, State: "healthy"})
	require.NoError(t, err)
	disabled.Enabled = false
	_, err = db.UpdateOrchestratorHost(ctx, disabled)
	require.NoError(t, err)
	_, err = svc.ListHostVirtualMachineDevicesV2(ctx, disabled.ID, "vm-1", false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "is disabled")

	unhealthy, err := db.CreateOrchestratorHost(ctx, dbmodels.OrchestratorHost{
		Host: server.URL + "/sick", Enabled: true, State: "healthy"})
	require.NoError(t, err)
	unhealthy.State = "unhealthy"
	_, err = db.UpdateOrchestratorHost(ctx, unhealthy)
	require.NoError(t, err)
	_, err = svc.ListHostVirtualMachineDevicesV2(ctx, unhealthy.ID, "vm-1", false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "is not healthy")

	// Unknown host answers 404 like v1.
	_, err = svc.ListHostVirtualMachineDevicesV2(ctx, "ghost-host", "vm-1", false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not found")
}
