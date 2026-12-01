package controllers

import (
	"encoding/json"
	"net/http"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/orchestrator"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/cjlapao/common-go/helper/http_helper"
	"github.com/gorilla/mux"
)

// v2 device management on the orchestrator, by-VM family (card 07). Claims
// copy the v1 orchestrator VM routes: LIST_CLAIM for reads, UPDATE_CLAIM for
// the configuration writes (/set). The orchestrator forwards to the host's
// v2 route and returns its answer unchanged.

func registerOrchestratorDevicesV2Handlers(ctx basecontext.ApiContext, version string) {
	ctx.LogInfof("Registering version %s orchestrator virtual machine device handlers", version)

	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/orchestrator/machines/{id}/devices").
		WithRequiredClaim(constants.LIST_CLAIM).
		WithHandler(ListOrchestratorVirtualMachineDevicesV2Handler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/orchestrator/machines/{id}/devices/{name}").
		WithRequiredClaim(constants.LIST_CLAIM).
		WithHandler(GetOrchestratorVirtualMachineDeviceV2Handler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/orchestrator/machines/{id}/devices").
		WithRequiredClaim(constants.UPDATE_CLAIM).
		WithHandler(AddOrchestratorVirtualMachineDeviceV2Handler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PATCH).
		WithVersion(version).
		WithPath("/orchestrator/machines/{id}/devices/{name}").
		WithRequiredClaim(constants.UPDATE_CLAIM).
		WithHandler(PatchOrchestratorVirtualMachineDeviceV2Handler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.DELETE).
		WithVersion(version).
		WithPath("/orchestrator/machines/{id}/devices/{name}").
		WithRequiredClaim(constants.UPDATE_CLAIM).
		WithHandler(RemoveOrchestratorVirtualMachineDeviceV2Handler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/orchestrator/machines/{id}/devices/{name}/connect").
		WithRequiredClaim(constants.UPDATE_CLAIM).
		WithHandler(ConnectOrchestratorVirtualMachineDeviceV2Handler(true)).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/orchestrator/machines/{id}/devices/{name}/disconnect").
		WithRequiredClaim(constants.UPDATE_CLAIM).
		WithHandler(ConnectOrchestratorVirtualMachineDeviceV2Handler(false)).
		Register()

	registerOrchestratorHostDevicesV2Handlers(ctx, version)
}

func orchestratorNoCache(r *http.Request) bool {
	// Copied from the v1 set handler (controllers/orchestrator.go).
	return r.Header.Get("X-No-Cache") == "true"
}

// ListOrchestratorVirtualMachineDevicesV2Handler forwards the device list.
//
//	@Summary		List virtual machine devices (orchestrator)
//	@Description	Forwards to the VM's host and returns its answer unchanged.
//	@Tags			Orchestrator
//	@Produce		json
//	@Param			id	path		string	true	"Machine ID or name"
//	@Success		200	{object}	models.VmDeviceList
//	@Failure		401	{object}	models.OAuthErrorResponse
//	@Failure		404	{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/orchestrator/machines/{id}/devices [get]
func ListOrchestratorVirtualMachineDevicesV2Handler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		orchestratorSvc := orchestrator.NewOrchestratorService(ctx)

		vars := mux.Vars(r)
		response, err := orchestratorSvc.ListVirtualMachineDevicesV2(ctx, vars["id"], orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// GetOrchestratorVirtualMachineDeviceV2Handler forwards one device read.
//
//	@Summary		Get a virtual machine device (orchestrator)
//	@Description	Forwards to the VM's host and returns its answer unchanged.
//	@Tags			Orchestrator
//	@Produce		json
//	@Param			id		path		string	true	"Machine ID or name"
//	@Param			name	path		string	true	"Device name"
//	@Success		200		{object}	models.VmDevice
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404	{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/orchestrator/machines/{id}/devices/{name} [get]
func GetOrchestratorVirtualMachineDeviceV2Handler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		orchestratorSvc := orchestrator.NewOrchestratorService(ctx)

		vars := mux.Vars(r)
		response, err := orchestratorSvc.GetVirtualMachineDeviceV2(ctx, vars["id"], vars["name"], orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// AddOrchestratorVirtualMachineDeviceV2Handler forwards a device creation.
//
//	@Summary		Add a virtual machine device (orchestrator)
//	@Description	Forwards to the VM's host; the host's 201 body is returned unchanged.
//	@Tags			Orchestrator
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
//	@Router			/v2/orchestrator/machines/{id}/devices [post]
func AddOrchestratorVirtualMachineDeviceV2Handler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.VmDeviceAddRequest
		orchestratorSvc := orchestrator.NewOrchestratorService(ctx)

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

		vars := mux.Vars(r)
		response, err := orchestratorSvc.AddVirtualMachineDeviceV2(ctx, vars["id"], request, orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// PatchOrchestratorVirtualMachineDeviceV2Handler forwards a device update.
//
//	@Summary		Update a virtual machine device (orchestrator)
//	@Description	Forwards to the VM's host and returns its answer unchanged.
//	@Tags			Orchestrator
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
//	@Router			/v2/orchestrator/machines/{id}/devices/{name} [patch]
func PatchOrchestratorVirtualMachineDeviceV2Handler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.VmDevicePatchRequest
		orchestratorSvc := orchestrator.NewOrchestratorService(ctx)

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

		vars := mux.Vars(r)
		response, err := orchestratorSvc.PatchVirtualMachineDeviceV2(ctx, vars["id"], vars["name"], request, orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// RemoveOrchestratorVirtualMachineDeviceV2Handler forwards a device removal.
//
//	@Summary		Remove a virtual machine device (orchestrator)
//	@Description	Forwards to the VM's host; image modes and the snapshot_in_use refusal behave exactly as on the host.
//	@Tags			Orchestrator
//	@Produce		json
//	@Param			id		path		string	true	"Machine ID or name"
//	@Param			name	path		string	true	"Device name"
//	@Param			image	query		string	false	"detach (default) | destroy | destroy_force" Enums(detach, destroy, destroy_force)
//	@Param			confirm	query		string	false	"Must equal the device name when image=destroy_force"
//	@Success		200		{object}	models.VmDeviceMutationResponse
//	@Failure		400		{object}	models.ApiErrorResponse
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Failure		409		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/orchestrator/machines/{id}/devices/{name} [delete]
func RemoveOrchestratorVirtualMachineDeviceV2Handler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		orchestratorSvc := orchestrator.NewOrchestratorService(ctx)

		query := models.VmDeviceRemoveQuery{
			Image:   r.URL.Query().Get("image"),
			Confirm: r.URL.Query().Get("confirm"),
		}
		if err := query.Validate(); err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}

		vars := mux.Vars(r)
		response, err := orchestratorSvc.RemoveVirtualMachineDeviceV2(ctx, vars["id"], vars["name"], query, orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// ConnectOrchestratorVirtualMachineDeviceV2Handler forwards connect/disconnect.
//
//	@Summary		Connect or disconnect a virtual machine device (orchestrator)
//	@Description	Forwards to the VM's host and returns its answer unchanged.
//	@Tags			Orchestrator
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
//	@Router			/v2/orchestrator/machines/{id}/devices/{name}/connect [post]
//	@Router			/v2/orchestrator/machines/{id}/devices/{name}/disconnect [post]
func ConnectOrchestratorVirtualMachineDeviceV2Handler(connect bool) restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		orchestratorSvc := orchestrator.NewOrchestratorService(ctx)

		vars := mux.Vars(r)
		response, err := orchestratorSvc.ConnectVirtualMachineDeviceV2(ctx, vars["id"], vars["name"], connect, orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}
