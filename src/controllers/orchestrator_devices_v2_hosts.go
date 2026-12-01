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

// v2 device management on the orchestrator, by-host + VM family (card 07).
// Same operations, same claims, same forwarding as the by-VM family — only
// the resolution differs: host + VM are addressed explicitly.

func registerOrchestratorHostDevicesV2Handlers(ctx basecontext.ApiContext, version string) {
	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/orchestrator/hosts/{id}/machines/{vmId}/devices").
		WithRequiredClaim(constants.LIST_CLAIM).
		WithHandler(ListOrchestratorHostVirtualMachineDevicesV2Handler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/orchestrator/hosts/{id}/machines/{vmId}/devices/{name}").
		WithRequiredClaim(constants.LIST_CLAIM).
		WithHandler(GetOrchestratorHostVirtualMachineDeviceV2Handler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/orchestrator/hosts/{id}/machines/{vmId}/devices").
		WithRequiredClaim(constants.UPDATE_CLAIM).
		WithHandler(AddOrchestratorHostVirtualMachineDeviceV2Handler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PATCH).
		WithVersion(version).
		WithPath("/orchestrator/hosts/{id}/machines/{vmId}/devices/{name}").
		WithRequiredClaim(constants.UPDATE_CLAIM).
		WithHandler(PatchOrchestratorHostVirtualMachineDeviceV2Handler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.DELETE).
		WithVersion(version).
		WithPath("/orchestrator/hosts/{id}/machines/{vmId}/devices/{name}").
		WithRequiredClaim(constants.UPDATE_CLAIM).
		WithHandler(RemoveOrchestratorHostVirtualMachineDeviceV2Handler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/orchestrator/hosts/{id}/machines/{vmId}/devices/{name}/connect").
		WithRequiredClaim(constants.UPDATE_CLAIM).
		WithHandler(ConnectOrchestratorHostVirtualMachineDeviceV2Handler(true)).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/orchestrator/hosts/{id}/machines/{vmId}/devices/{name}/disconnect").
		WithRequiredClaim(constants.UPDATE_CLAIM).
		WithHandler(ConnectOrchestratorHostVirtualMachineDeviceV2Handler(false)).
		Register()
}

// ListOrchestratorHostVirtualMachineDevicesV2Handler forwards the device list.
//
//	@Summary		List virtual machine devices on a host (orchestrator)
//	@Description	Forwards to the named host and returns its answer unchanged.
//	@Tags			Orchestrator
//	@Produce		json
//	@Param			id		path		string	true	"Host ID or name"
//	@Param			vmId	path		string	true	"Machine ID or name"
//	@Success		200		{object}	models.VmDeviceList
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/orchestrator/hosts/{id}/machines/{vmId}/devices [get]
func ListOrchestratorHostVirtualMachineDevicesV2Handler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		orchestratorSvc := orchestrator.NewOrchestratorService(ctx)

		vars := mux.Vars(r)
		response, err := orchestratorSvc.ListHostVirtualMachineDevicesV2(ctx, vars["id"], vars["vmId"], orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// GetOrchestratorHostVirtualMachineDeviceV2Handler forwards one device read.
//
//	@Summary		Get a virtual machine device on a host (orchestrator)
//	@Description	Forwards to the named host and returns its answer unchanged.
//	@Tags			Orchestrator
//	@Produce		json
//	@Param			id		path		string	true	"Host ID or name"
//	@Param			vmId	path		string	true	"Machine ID or name"
//	@Param			name	path		string	true	"Device name"
//	@Success		200		{object}	models.VmDevice
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/orchestrator/hosts/{id}/machines/{vmId}/devices/{name} [get]
func GetOrchestratorHostVirtualMachineDeviceV2Handler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		orchestratorSvc := orchestrator.NewOrchestratorService(ctx)

		vars := mux.Vars(r)
		response, err := orchestratorSvc.GetHostVirtualMachineDeviceV2(ctx, vars["id"], vars["vmId"], vars["name"], orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// AddOrchestratorHostVirtualMachineDeviceV2Handler forwards a device creation.
//
//	@Summary		Add a virtual machine device on a host (orchestrator)
//	@Description	Forwards to the named host; the host's 201 body is returned unchanged.
//	@Tags			Orchestrator
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string						true	"Host ID or name"
//	@Param			vmId	path		string						true	"Machine ID or name"
//	@Param			request	body		models.VmDeviceAddRequest	true	"Device to add"
//	@Success		201		{object}	models.VmDeviceMutationResponse
//	@Failure		400		{object}	models.ApiErrorResponse
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Failure		409		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/orchestrator/hosts/{id}/machines/{vmId}/devices [post]
func AddOrchestratorHostVirtualMachineDeviceV2Handler() restapi.ControllerHandler {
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
		response, err := orchestratorSvc.AddHostVirtualMachineDeviceV2(ctx, vars["id"], vars["vmId"], request, orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// PatchOrchestratorHostVirtualMachineDeviceV2Handler forwards a device update.
//
//	@Summary		Update a virtual machine device on a host (orchestrator)
//	@Description	Forwards to the named host and returns its answer unchanged.
//	@Tags			Orchestrator
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string							true	"Host ID or name"
//	@Param			vmId	path		string							true	"Machine ID or name"
//	@Param			name	path		string							true	"Device name"
//	@Param			request	body		models.VmDevicePatchRequest		true	"Fields to change"
//	@Success		200		{object}	models.VmDeviceMutationResponse
//	@Failure		400		{object}	models.ApiErrorResponse
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Failure		409		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/orchestrator/hosts/{id}/machines/{vmId}/devices/{name} [patch]
func PatchOrchestratorHostVirtualMachineDeviceV2Handler() restapi.ControllerHandler {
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
		response, err := orchestratorSvc.PatchHostVirtualMachineDeviceV2(ctx, vars["id"], vars["vmId"], vars["name"], request, orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// RemoveOrchestratorHostVirtualMachineDeviceV2Handler forwards a device removal.
//
//	@Summary		Remove a virtual machine device on a host (orchestrator)
//	@Description	Forwards to the named host; image modes and the snapshot_in_use refusal behave exactly as on the host.
//	@Tags			Orchestrator
//	@Produce		json
//	@Param			id		path		string	true	"Host ID or name"
//	@Param			vmId	path		string	true	"Machine ID or name"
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
//	@Router			/v2/orchestrator/hosts/{id}/machines/{vmId}/devices/{name} [delete]
func RemoveOrchestratorHostVirtualMachineDeviceV2Handler() restapi.ControllerHandler {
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
		response, err := orchestratorSvc.RemoveHostVirtualMachineDeviceV2(ctx, vars["id"], vars["vmId"], vars["name"], query, orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// ConnectOrchestratorHostVirtualMachineDeviceV2Handler forwards connect/disconnect.
//
//	@Summary		Connect or disconnect a virtual machine device on a host (orchestrator)
//	@Description	Forwards to the named host and returns its answer unchanged.
//	@Tags			Orchestrator
//	@Produce		json
//	@Param			id		path		string	true	"Host ID or name"
//	@Param			vmId	path		string	true	"Machine ID or name"
//	@Param			name	path		string	true	"Device name"
//	@Success		200		{object}	models.VmDeviceMutationResponse
//	@Failure		400		{object}	models.ApiErrorResponse
//	@Failure		401		{object}	models.OAuthErrorResponse
//	@Failure		404		{object}	models.ApiErrorResponse
//	@Failure		409		{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/orchestrator/hosts/{id}/machines/{vmId}/devices/{name}/connect [post]
//	@Router			/v2/orchestrator/hosts/{id}/machines/{vmId}/devices/{name}/disconnect [post]
func ConnectOrchestratorHostVirtualMachineDeviceV2Handler(connect bool) restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		orchestratorSvc := orchestrator.NewOrchestratorService(ctx)

		vars := mux.Vars(r)
		response, err := orchestratorSvc.ConnectHostVirtualMachineDeviceV2(ctx, vars["id"], vars["vmId"], vars["name"], connect, orchestratorNoCache(r))
		if err != nil {
			ReturnApiError(ctx, w, deviceErrorResponse(err))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}
