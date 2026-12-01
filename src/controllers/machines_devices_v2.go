package controllers

import (
	"encoding/json"
	"net/http"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	"github.com/cjlapao/common-go/helper/http_helper"
	"github.com/gorilla/mux"
)

// v2 device management (card 06). Claims mirror v1 /machines/{id}/set exactly
// (UPDATE_VM_CLAIM for writes, LIST_VM_CLAIM for reads — no *_OWN_CLAIM exists
// on the v1 VM routes, so none is invented here). No business logic: decode,
// validate, call the service, render.

// vmDeviceOps is the slice of parallelsdesktop.ParallelsService these
// handlers use; tests swap vmDeviceOpsGetter for a fake.
type vmDeviceOps interface {
	ListVmDevices(ctx basecontext.ApiContext, vmID string) (*models.VmDeviceList, error)
	GetVmDevice(ctx basecontext.ApiContext, vmID, name string) (*models.VmDevice, error)
	AddVmDevice(ctx basecontext.ApiContext, vmID string, req models.VmDeviceAddRequest) (*models.VmDeviceMutationResponse, error)
	PatchVmDevice(ctx basecontext.ApiContext, vmID, name string, req models.VmDevicePatchRequest) (*models.VmDeviceMutationResponse, error)
	RemoveVmDevice(ctx basecontext.ApiContext, vmID, name string, q models.VmDeviceRemoveQuery) (*models.VmDeviceMutationResponse, error)
	ConnectVmDevice(ctx basecontext.ApiContext, vmID, name string, connect bool) (*models.VmDeviceMutationResponse, error)
}

var vmDeviceOpsGetter = func() vmDeviceOps {
	return serviceprovider.Get().ParallelsDesktopService
}

func registerVirtualMachineDevicesV2Handlers(ctx basecontext.ApiContext, version string) {
	ctx.LogInfof("Registering version %s virtual machine device handlers", version)

	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/machines/{id}/devices").
		WithRequiredClaim(constants.LIST_VM_CLAIM).
		WithHandler(ListVmDevicesHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/machines/{id}/devices/{name}").
		WithRequiredClaim(constants.LIST_VM_CLAIM).
		WithHandler(GetVmDeviceHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/machines/{id}/devices").
		WithRequiredClaim(constants.UPDATE_VM_CLAIM).
		WithHandler(AddVmDeviceHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PATCH).
		WithVersion(version).
		WithPath("/machines/{id}/devices/{name}").
		WithRequiredClaim(constants.UPDATE_VM_CLAIM).
		WithHandler(PatchVmDeviceHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.DELETE).
		WithVersion(version).
		WithPath("/machines/{id}/devices/{name}").
		WithRequiredClaim(constants.UPDATE_VM_CLAIM).
		WithHandler(RemoveVmDeviceHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/machines/{id}/devices/{name}/connect").
		WithRequiredClaim(constants.UPDATE_VM_CLAIM).
		WithHandler(ConnectVmDeviceHandler(true)).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/machines/{id}/devices/{name}/disconnect").
		WithRequiredClaim(constants.UPDATE_VM_CLAIM).
		WithHandler(ConnectVmDeviceHandler(false)).
		Register()
}

// deviceErrorResponse renders a service error per plan §3.5: human text in
// Message, the slug in Stack[0].Error and extra data (snapshot names, image
// path, stderr) in Stack[0].Description. The shared error DTO is untouched —
// the service already carries the slug in its SystemError stack.
func deviceErrorResponse(err error) models.ApiErrorResponse {
	if sysErr, ok := err.(*errors.SystemError); ok {
		code := sysErr.Code()
		if code == 0 {
			code = http.StatusInternalServerError
		}
		resp := models.ApiErrorResponse{
			Message: sysErr.Message(),
			Code:    code,
		}
		for _, item := range sysErr.Stack {
			stack := models.ApiErrorStack{Error: item.Error}
			if item.Description != nil {
				stack.Description = *item.Description
			}
			resp.Stack = append(resp.Stack, stack)
		}
		if len(resp.Stack) == 0 {
			// Plain SystemError (e.g. the models' Validate before the service
			// stamped its slug): still a plan §3.5 shape.
			resp.Stack = []models.ApiErrorStack{{Error: deviceSlugForCode(code)}}
		}
		return resp
	}
	return models.NewFromError(err)
}

func deviceSlugForCode(code int) string {
	switch code {
	case http.StatusBadRequest:
		return models.DeviceSlugInvalidRequest
	case http.StatusNotFound:
		return models.DeviceSlugNotFound
	case http.StatusConflict:
		return models.DeviceSlugAlreadyExists
	default:
		return models.DeviceSlugPrlctlFailed
	}
}

func deviceServiceUnavailable(ctx basecontext.ApiContext, w http.ResponseWriter) bool {
	if vmDeviceOpsGetter() == nil {
		ReturnApiError(ctx, w, models.ApiErrorResponse{
			Message: "Parallels Desktop service is not available on this host",
			Code:    http.StatusServiceUnavailable,
		})
		return true
	}
	return false
}

// ListVmDevicesHandler lists the normalised devices of a VM.
//
//	@Summary		List virtual machine devices
//	@Description	Returns every device of the virtual machine in the normalised v2 shape, plus the boot order and the VM state. Reads come from a live prlctl read, not a cache.
//	@Tags			Machines
//	@Produce		json
//	@Param			id	path		string	true	"Machine ID or name"
//	@Success		200	{object}	models.VmDeviceList
//	@Failure		401	{object}	models.OAuthErrorResponse
//	@Failure		404	{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/machines/{id}/devices [get]
func ListVmDevicesHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		if deviceServiceUnavailable(ctx, w) {
			return
		}

		params := mux.Vars(r)
		resp, err := vmDeviceOpsGetter().ListVmDevices(ctx, params["id"])
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// GetVmDeviceHandler returns one device by name.
//
//	@Summary		Get a virtual machine device
//	@Description	Returns one device by its prlctl name (hdd0, cdrom1, net0, serial0, sound0, usb).
//	@Tags			Machines
//	@Produce		json
//	@Param			id		path		string	true	"Machine ID or name"
//	@Param			name	path		string	true	"Device name (hdd0, cdrom1, net0, serial0, sound0, usb)"
//	@Success		200		{object}	models.VmDevice
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/machines/{id}/devices/{name} [get]
func GetVmDeviceHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		if deviceServiceUnavailable(ctx, w) {
			return
		}

		params := mux.Vars(r)
		resp, err := vmDeviceOpsGetter().GetVmDevice(ctx, params["id"], params["name"])
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// AddVmDeviceHandler creates a device.
//
//	@Summary		Add a virtual machine device
//	@Description	Creates one device. Body carries the type and exactly one matching sub-object (hdd/cdrom/net/serial/sound); usb has none. hdd needs exactly one of size_mb or image; adding a sound or usb device when one exists returns 409 already_exists. A device added while the VM runs is answered with requires_restart=true.
//	@Tags			Machines
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string						true	"Machine ID or name"
//	@Param			request	body		models.VmDeviceAddRequest	true	"Device to add"
//	@Success		201		{object}	models.VmDeviceMutationResponse
//	@Failure		400		{object}	models.ApiErrorResponse
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Failure		409		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/machines/{id}/devices [post]
func AddVmDeviceHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		if deviceServiceUnavailable(ctx, w) {
			return
		}

		var request models.VmDeviceAddRequest
		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}
		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}

		params := mux.Vars(r)
		resp, err := vmDeviceOpsGetter().AddVmDevice(ctx, params["id"], request)
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// PatchVmDeviceHandler updates one device.
//
//	@Summary		Update a virtual machine device
//	@Description	Enables/disables any device or updates the mutable fields of the type matching the name. Growing an hdd (size_mb) requires the VM stopped; shrinking is refused (400). Equal size is reported as no change (400), not a silent no-op.
//	@Tags			Machines
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string							true	"Machine ID or name"
//	@Param			name	path		string							true	"Device name"
//	@Param			request	body		models.VmDevicePatchRequest		true	"Fields to change"
//	@Success		200		{object}	models.VmDeviceMutationResponse
//	@Failure		400		{object}	models.ApiErrorResponse
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Failure		409		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/machines/{id}/devices/{name} [patch]
func PatchVmDeviceHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		if deviceServiceUnavailable(ctx, w) {
			return
		}

		var request models.VmDevicePatchRequest
		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}
		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}

		params := mux.Vars(r)
		resp, err := vmDeviceOpsGetter().PatchVmDevice(ctx, params["id"], params["name"], request)
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// RemoveVmDeviceHandler deletes one device.
//
//	@Summary		Remove a virtual machine device
//	@Description	Removes one device. image defaults to detach (the device disappears, the file stays). image=destroy also deletes the hdd image file; image=destroy_force skips prlctl safety checks and additionally requires confirm=<device name>. Removing the only disk of an offline snapshot is refused by prlctl (409 snapshot_in_use, naming the snapshots); removing a disk referenced by snapshots without force also answers 409 snapshot_in_use rather than corrupting them. ISOs are detached, never deleted.
//	@Tags			Machines
//	@Produce		json
//	@Param			id		path		string	true	"Machine ID or name"
//	@Param			name	path		string	true	"Device name"
//	@Param			image	query		string	false	"detach (default) | destroy | destroy_force — hdd only" Enums(detach, destroy, destroy_force)
//	@Param			confirm	query		string	false	"Must equal the device name when image=destroy_force"
//	@Success		200		{object}	models.VmDeviceMutationResponse
//	@Failure		400		{object}	models.ApiErrorResponse
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Failure		409		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/machines/{id}/devices/{name} [delete]
func RemoveVmDeviceHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		if deviceServiceUnavailable(ctx, w) {
			return
		}

		query := models.VmDeviceRemoveQuery{
			Image:   r.URL.Query().Get("image"),
			Confirm: r.URL.Query().Get("confirm"),
		}
		if err := query.Validate(); err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}

		params := mux.Vars(r)
		resp, err := vmDeviceOpsGetter().RemoveVmDevice(ctx, params["id"], params["name"], query)
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// ConnectVmDeviceHandler connects or disconnects one device.
//
//	@Summary		Connect or disconnect a virtual machine device
//	@Description	Attaches (connect) or detaches (disconnect) a cdrom or serial device. On a VM that has pending changes prlctl refuses the live switch: 409 restart_required, the change applies at the next boot.
//	@Tags			Machines
//	@Produce		json
//	@Param			id		path		string	true	"Machine ID or name"
//	@Param			name	path		string	true	"Device name"
//	@Success		200		{object}	models.VmDeviceMutationResponse
//	@Failure		400		{object}	models.ApiErrorResponse
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Failure		409		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/machines/{id}/devices/{name}/connect [post]
//	@Router			/v2/machines/{id}/devices/{name}/disconnect [post]
func ConnectVmDeviceHandler(connect bool) restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		if deviceServiceUnavailable(ctx, w) {
			return
		}

		params := mux.Vars(r)
		resp, err := vmDeviceOpsGetter().ConnectVmDevice(ctx, params["id"], params["name"], connect)
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}
}
