package orchestrator

// v2 device management forwarding (card 07). Patterned on
// configure_host_virtual_machine.go: same lookups, same host checks, same
// 3-minute client timeout. The host's reply — success or failure — is
// returned unchanged: a 409 snapshot_in_use must reach the caller as 409
// with the snapshot names, never as a generic 500.

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/serviceprovider/apiclient"
)

// deviceV2Request describes one forwarded host call under
// /machines/{vmId}/devices.
type deviceV2Request struct {
	verb  apiclient.HttpClientServiceVerb
	path  string // under /machines/{vmId}, e.g. "/devices/hdd0/connect"
	query map[string]string
	body  interface{}
}

// deviceV2BaseUrl builds the host base with an explicit /v2 segment.
// Registration stores the host's api prefix (often "api" without a version;
// a versioned prefix is seen with older hosts); v2 must not rely on the
// versionless alias Controller.Serve adds, so the version is set here.
func deviceV2BaseUrl(host *data_models.OrchestratorHost) (*url.URL, error) {
	base := host.GetHost()
	if base == "" {
		return nil, errors.NewWithCodef(500, "Host %s has an invalid address", host.ID)
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segments) == 1 && segments[0] == "" {
		segments = nil
	}
	if n := len(segments); n > 0 && isDeviceV2VersionSegment(segments[n-1]) {
		segments[n-1] = "v2"
	} else {
		segments = append(segments, "v2")
	}
	u.Path = "/" + strings.Join(segments, "/")
	return u, nil
}

func isDeviceV2VersionSegment(segment string) bool {
	if len(segment) < 2 || segment[0] != 'v' {
		return false
	}
	for _, r := range segment[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// deviceV2HostGuard mirrors the v1 checks of configure_host_virtual_machine.go
// exactly: 404 host not found, 400 disabled, 400 not healthy.
func deviceV2HostGuard(host *data_models.OrchestratorHost, hostId string) error {
	if host == nil {
		return errors.NewWithCodef(404, "Host %s not found", hostId)
	}
	if !host.Enabled {
		return errors.NewWithCodef(400, "Host %s is disabled", host.ID)
	}
	if host.State != HealthyState {
		return errors.NewWithCodef(400, "Host %s is not healthy", host.ID)
	}
	return nil
}

// CallHostDeviceV2 performs one host call and preserves the host's answer.
func (s *OrchestratorService) CallHostDeviceV2(host *data_models.OrchestratorHost, vmId string, req deviceV2Request, destination interface{}) error {
	httpClient := s.getApiClient(*host)
	httpClient.WithTimeout(3 * time.Minute)

	base, err := deviceV2BaseUrl(host)
	if err != nil {
		return err
	}
	fullPath := "/machines/" + vmId + req.path
	target, err := helpers.JoinUrl([]string{base.String(), fullPath})
	if err != nil {
		return err
	}
	if len(req.query) > 0 {
		values := url.Values{}
		for k, v := range req.query {
			if v != "" {
				values.Set(k, v)
			}
		}
		target.RawQuery = values.Encode()
	}

	response, err := httpClient.RequestData(req.verb, target.String(), req.body, destination)
	if response != nil && response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	if response != nil && response.StatusCode >= 300 {
		// Mirror the host's status and body (plan §3.5 rides in Stack).
		return deviceV2HostError(response.StatusCode, response.ApiError)
	}
	return errors.NewWithCodef(502, "Host %s did not answer the device request: %v", host.ID, err)
}

// deviceV2HostError rebuilds the host's ApiErrorResponse as a SystemError
// carrying the host's status, message and stack, so the controller renders
// it verbatim.
func deviceV2HostError(status int, apiError *models.ApiErrorResponse) *errors.SystemError {
	message := "host replied with status " + strconv.Itoa(status)
	if apiError != nil && apiError.Message != "" {
		message = apiError.Message
	}
	sysErr := errors.NewWithCodef(status, "%s", message)
	if apiError != nil {
		for _, item := range apiError.Stack {
			entry := errors.StackItem{Error: item.Error}
			if item.Description != "" {
				description := item.Description
				entry.Description = &description
			}
			if item.Path != "" {
				path := item.Path
				entry.Path = &path
			}
			if item.Code != 0 {
				code := item.Code
				entry.Code = &code
			}
			sysErr.Stack = append(sysErr.Stack, entry)
		}
	}
	return sysErr
}

// deviceV2ViaVm resolves the VM through the orchestrator registry (the by-VM
// route family). noCache mirrors v1 ConfigureVirtualMachine, which accepts
// the X-No-Cache flag and still answers device state from a live host call —
// the device routes never serve cached data to begin with.
func (s *OrchestratorService) deviceV2ViaVm(ctx basecontext.ApiContext, vmId string, noCache bool, req deviceV2Request, destination interface{}) error {
	vm, err := s.GetVirtualMachine(ctx, vmId, false)
	if err != nil {
		return err
	}
	if vm == nil {
		return errors.NewWithCodef(404, "Virtual machine %s not found", vmId)
	}
	host, err := s.GetDatabaseHost(ctx, vm.HostId)
	if err != nil {
		return err
	}
	if err := deviceV2HostGuard(host, vm.HostId); err != nil {
		return err
	}
	return s.CallHostDeviceV2(host, vm.ID, req, destination)
}

// deviceV2ViaHost resolves host + VM explicitly (the by-host route family).
func (s *OrchestratorService) deviceV2ViaHost(ctx basecontext.ApiContext, hostId, vmId string, noCache bool, req deviceV2Request, destination interface{}) error {
	host, err := s.GetDatabaseHost(ctx, hostId)
	if err != nil {
		return err
	}
	if err := deviceV2HostGuard(host, hostId); err != nil {
		return err
	}
	vm, err := s.GetHostVirtualMachine(ctx, hostId, vmId, false)
	if err != nil {
		return err
	}
	if vm == nil {
		return errors.NewWithCodef(404, "Virtual machine %s not found on host %s", vmId, hostId)
	}
	return s.CallHostDeviceV2(host, vm.ID, req, destination)
}

// ---- by-VM family (deviceV2ViaVm) ----

func (s *OrchestratorService) ListVirtualMachineDevicesV2(ctx basecontext.ApiContext, vmId string, noCache bool) (*models.VmDeviceList, error) {
	var result models.VmDeviceList
	if err := s.deviceV2ViaVm(ctx, vmId, noCache, deviceV2Request{verb: apiclient.HttpClientServiceVerbGet, path: "/devices"}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *OrchestratorService) GetVirtualMachineDeviceV2(ctx basecontext.ApiContext, vmId, name string, noCache bool) (*models.VmDevice, error) {
	var result models.VmDevice
	if err := s.deviceV2ViaVm(ctx, vmId, noCache, deviceV2Request{verb: apiclient.HttpClientServiceVerbGet, path: "/devices/" + name}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *OrchestratorService) AddVirtualMachineDeviceV2(ctx basecontext.ApiContext, vmId string, request models.VmDeviceAddRequest, noCache bool) (*models.VmDeviceMutationResponse, error) {
	var result models.VmDeviceMutationResponse
	if err := s.deviceV2ViaVm(ctx, vmId, noCache, deviceV2Request{verb: apiclient.HttpClientServiceVerbPost, path: "/devices", body: request}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *OrchestratorService) PatchVirtualMachineDeviceV2(ctx basecontext.ApiContext, vmId, name string, request models.VmDevicePatchRequest, noCache bool) (*models.VmDeviceMutationResponse, error) {
	var result models.VmDeviceMutationResponse
	if err := s.deviceV2ViaVm(ctx, vmId, noCache, deviceV2Request{verb: apiclient.HttpClientServiceVerbPatch, path: "/devices/" + name, body: request}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *OrchestratorService) RemoveVirtualMachineDeviceV2(ctx basecontext.ApiContext, vmId, name string, query models.VmDeviceRemoveQuery, noCache bool) (*models.VmDeviceMutationResponse, error) {
	var result models.VmDeviceMutationResponse
	req := deviceV2Request{verb: apiclient.HttpClientServiceVerbDelete, path: "/devices/" + name,
		query: map[string]string{"image": query.Image, "confirm": query.Confirm}}
	if err := s.deviceV2ViaVm(ctx, vmId, noCache, req, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *OrchestratorService) ConnectVirtualMachineDeviceV2(ctx basecontext.ApiContext, vmId, name string, connect bool, noCache bool) (*models.VmDeviceMutationResponse, error) {
	var result models.VmDeviceMutationResponse
	action := "connect"
	if !connect {
		action = "disconnect"
	}
	if err := s.deviceV2ViaVm(ctx, vmId, noCache, deviceV2Request{verb: apiclient.HttpClientServiceVerbPost, path: "/devices/" + name + "/" + action}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// ---- by-host family (deviceV2ViaHost) ----

func (s *OrchestratorService) ListHostVirtualMachineDevicesV2(ctx basecontext.ApiContext, hostId, vmId string, noCache bool) (*models.VmDeviceList, error) {
	var result models.VmDeviceList
	if err := s.deviceV2ViaHost(ctx, hostId, vmId, noCache, deviceV2Request{verb: apiclient.HttpClientServiceVerbGet, path: "/devices"}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *OrchestratorService) GetHostVirtualMachineDeviceV2(ctx basecontext.ApiContext, hostId, vmId, name string, noCache bool) (*models.VmDevice, error) {
	var result models.VmDevice
	if err := s.deviceV2ViaHost(ctx, hostId, vmId, noCache, deviceV2Request{verb: apiclient.HttpClientServiceVerbGet, path: "/devices/" + name}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *OrchestratorService) AddHostVirtualMachineDeviceV2(ctx basecontext.ApiContext, hostId, vmId string, request models.VmDeviceAddRequest, noCache bool) (*models.VmDeviceMutationResponse, error) {
	var result models.VmDeviceMutationResponse
	if err := s.deviceV2ViaHost(ctx, hostId, vmId, noCache, deviceV2Request{verb: apiclient.HttpClientServiceVerbPost, path: "/devices", body: request}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *OrchestratorService) PatchHostVirtualMachineDeviceV2(ctx basecontext.ApiContext, hostId, vmId, name string, request models.VmDevicePatchRequest, noCache bool) (*models.VmDeviceMutationResponse, error) {
	var result models.VmDeviceMutationResponse
	if err := s.deviceV2ViaHost(ctx, hostId, vmId, noCache, deviceV2Request{verb: apiclient.HttpClientServiceVerbPatch, path: "/devices/" + name, body: request}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *OrchestratorService) RemoveHostVirtualMachineDeviceV2(ctx basecontext.ApiContext, hostId, vmId, name string, query models.VmDeviceRemoveQuery, noCache bool) (*models.VmDeviceMutationResponse, error) {
	var result models.VmDeviceMutationResponse
	req := deviceV2Request{verb: apiclient.HttpClientServiceVerbDelete, path: "/devices/" + name,
		query: map[string]string{"image": query.Image, "confirm": query.Confirm}}
	if err := s.deviceV2ViaHost(ctx, hostId, vmId, noCache, req, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *OrchestratorService) ConnectHostVirtualMachineDeviceV2(ctx basecontext.ApiContext, hostId, vmId, name string, connect bool, noCache bool) (*models.VmDeviceMutationResponse, error) {
	var result models.VmDeviceMutationResponse
	action := "connect"
	if !connect {
		action = "disconnect"
	}
	if err := s.deviceV2ViaHost(ctx, hostId, vmId, noCache, deviceV2Request{verb: apiclient.HttpClientServiceVerbPost, path: "/devices/" + name + "/" + action}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}
