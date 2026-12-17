package controllers

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog"
	catalog_helpers "github.com/Parallels/prl-devops-service/catalog/common"
	catalog_models "github.com/Parallels/prl-devops-service/catalog/models"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/jobs"
	"github.com/Parallels/prl-devops-service/mappers"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	"github.com/Parallels/prl-devops-service/serviceprovider/parallelsdesktop"
	"github.com/Parallels/prl-devops-service/serviceprovider/system"

	"github.com/cjlapao/common-go/helper"
	"github.com/cjlapao/common-go/helper/http_helper"
	"github.com/gorilla/mux"
)

func registerVirtualMachinesHandlers(ctx basecontext.ApiContext, version string) {
	// provider := serviceprovider.Get()
	// Validation is now done at startup via 'host' module check
	ctx.LogInfof("Registering version %s virtual machine handlers", version)
	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/machines").
		WithRequiredClaim(constants.LIST_VM_CLAIM).
		WithHandler(GetVirtualMachinesHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/machines/{id}").
		WithRequiredClaim(constants.LIST_VM_CLAIM).
		WithHandler(GetVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/machines").
		WithRequiredClaim(constants.CREATE_VM_CLAIM).
		WithHandler(CreateVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/machines/async").
		WithRequiredClaim(constants.CREATE_VM_CLAIM).
		WithHandler(AsyncCreateVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/machines/{id}/snapshots").
		WithOrClaims().
		WithRequiredClaim(constants.CREATE_SNAPSHOT_VM_CLAIM).
		WithRequiredClaim(constants.CREATE_OWN_VM_SNAPSHOT_CLAIM).
		WithHandler(CreateVMSnapshot()).
		Register()

	restapi.NewController().
		WithMethod(restapi.DELETE).
		WithVersion(version).
		WithPath("/machines/{id}/snapshots/{snapshot_id}").
		WithOrClaims().
		WithRequiredClaim(constants.DELETE_SNAPSHOT_VM_CLAIM).
		WithRequiredClaim(constants.DELETE_OWN_VM_SNAPSHOT_CLAIM).
		WithHandler(DeleteVMSnapshot()).
		Register()

	restapi.NewController().
		WithMethod(restapi.DELETE).
		WithVersion(version).
		WithPath("/machines/{id}/snapshots").
		WithOrClaims().
		WithRequiredClaim(constants.DELETE_ALL_SNAPSHOTS_VM_CLAIM).
		WithRequiredClaim(constants.DELETE_ALL_OWN_VM_SNAPSHOTS_CLAIM).
		WithHandler(DeleteAllVMSnapshots()).
		Register()

	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/machines/{id}/snapshots").
		WithOrClaims().
		WithRequiredClaim(constants.LIST_SNAPSHOT_VM_CLAIM).
		WithRequiredClaim(constants.LIST_OWN_VM_SNAPSHOT_CLAIM).
		WithHandler(ListVMSnapshot()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithOrClaims().
		WithPath("/machines/{id}/snapshots/{snapshot_id}/revert").
		WithRequiredClaim(constants.REVERT_SNAPSHOT_VM_CLAIM).
		WithRequiredClaim(constants.REVERT_OWN_VM_SNAPSHOT_CLAIM).
		WithHandler(RevertVMSnapshot()).
		Register()

	restapi.NewController().
		WithMethod(restapi.DELETE).
		WithVersion(version).
		WithPath("/machines/{id}").
		WithRequiredClaim(constants.DELETE_VM_CLAIM).
		WithHandler(DeleteVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/machines/register").
		WithRequiredClaim(constants.CREATE_VM_CLAIM).
		WithHandler(RegisterVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/machines/{id}/unregister").
		WithRequiredClaim(constants.UPDATE_VM_CLAIM).
		WithHandler(UnregisterVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/start").
		WithRequiredClaim(constants.UPDATE_VM_STATES_CLAIM).
		WithHandler(StartVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/stop").
		WithRequiredClaim(constants.UPDATE_VM_STATES_CLAIM).
		WithHandler(StopVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/restart").
		WithRequiredClaim(constants.UPDATE_VM_STATES_CLAIM).
		WithHandler(RestartVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/pause").
		WithRequiredClaim(constants.UPDATE_VM_STATES_CLAIM).
		WithHandler(PauseVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/resume").
		WithRequiredClaim(constants.UPDATE_VM_STATES_CLAIM).
		WithHandler(ResumeMachineController()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/reset").
		WithRequiredClaim(constants.UPDATE_VM_STATES_CLAIM).
		WithHandler(ResetMachineController()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/suspend").
		WithRequiredClaim(constants.UPDATE_VM_STATES_CLAIM).
		WithHandler(SuspendVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/machines/{id}/status").
		WithRequiredClaim(constants.LIST_VM_CLAIM).
		WithHandler(GetVirtualMachineStatusHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/set").
		WithRequiredClaim(constants.UPDATE_VM_CLAIM).
		WithHandler(SetVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/execute").
		WithRequiredClaim(constants.EXECUTE_COMMAND_VM_CLAIM).
		WithHandler(ExecuteCommandOnVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/machines/{id}/upload").
		WithRequiredClaim(constants.UPDATE_VM_CLAIM).
		WithHandler(UploadFileToVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/rename").
		WithRequiredClaim(constants.UPDATE_VM_CLAIM).
		WithHandler(RenameVirtualMachineHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.PUT).
		WithVersion(version).
		WithPath("/machines/{id}/clone").
		WithRequiredClaim(constants.CREATE_VM_CLAIM).
		WithHandler(CloneVirtualMachineHandler()).
		Register()
}

// @Summary		Gets all the virtual machines
// @Description	This endpoint returns all the virtual machines
// @Tags			Machines
// @Produce		json
// @Param			filter	header		string	false	"X-Filter"
// @Param			noCache	query		string	false	"Set to true to bypass the cache and fetch live data from prlctl"
// @Success		200		{object}	[]models.ParallelsVM
// @Failure		400		{object}	models.ApiErrorResponse
// @Failure		401		{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines [get]
func GetVirtualMachinesHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		var vms []models.ParallelsVM
		var err error
		if r.URL.Query().Get("noCache") == "true" {
			// Live path: fresh prlctl data (cache entries only merge in as IP
			// preservation). A live read also arms IP poke workers for VMs that
			// still need resolution.
			vms, err = svc.GetVms(ctx, GetFilterHeader(r))
			if err == nil {
				svc.NotifyMissingIps(vms)
			}
		} else {
			vms, err = svc.GetCachedVms(ctx, GetFilterHeader(r))
		}
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		if len(vms) == 0 {
			w.WriteHeader(http.StatusOK)
			vms = make([]models.ParallelsVM, 0)
			defer r.Body.Close()
			_ = json.NewEncoder(w).Encode(vms)
			ctx.LogInfof("No machines found")
			return
		}

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(vms)
		ctx.LogInfof("Machines returned: %v", len(vms))
	}
}

// @Summary		Gets a virtual machine
// @Description	This endpoint returns a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id		path		string	true	"Machine ID"
// @Param			noCache	query		string	false	"Set to true to bypass the cache and fetch live data from prlctl"
// @Success		200		{object}	models.ParallelsVM
// @Failure		400		{object}	models.ApiErrorResponse
// @Failure		401		{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id} [get]
func GetVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]

		var vm *models.ParallelsVM
		var err error
		if r.URL.Query().Get("noCache") == "true" {
			vm, err = svc.GetVmLive(ctx, id)
		} else {
			vm, err = svc.GetVmSync(ctx, id)
		}
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		if vm == nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: fmt.Sprintf("Machine %v not found", id),
				Code:    http.StatusNotFound,
			})
			return
		}

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(vm)
		ctx.LogInfof("Machine returned: %v", vm.ID)
	}
}

// @Summary		Starts a virtual machine
// @Description	This endpoint starts a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id	path		string	true	"Machine ID"
// @Success		200	{object}	models.VirtualMachineOperationResponse
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/start [put]
func StartVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]

		err := svc.StartVm(ctx, id)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		w.WriteHeader(http.StatusOK)
		result := models.VirtualMachineOperationResponse{
			ID:        id,
			Operation: "Start",
			Status:    "Success",
		}

		_ = json.NewEncoder(w).Encode(result)
		ctx.LogInfof("Machine started: %v", id)
	}
}

// @Summary		Stops a virtual machine
// @Description	This endpoint stops a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id		path		string	true	"Machine ID"
// @Param			force	query		bool	false	"Force stop the virtual machine"
// @Success		200		{object}	models.VirtualMachineOperationResponse
// @Failure		400		{object}	models.ApiErrorResponse
// @Failure		401		{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/stop [put]
func StopVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]

		// Get force parameter from query string
		force := r.URL.Query().Get("force") == "true"

		var flags parallelsdesktop.DesiredStateFlags
		if force {
			flags = parallelsdesktop.NewDesiredStateFlags("--force")
		} else {
			flags = parallelsdesktop.NewDesiredStateFlags()
		}

		err := svc.StopVm(ctx, id, flags)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		w.WriteHeader(http.StatusOK)
		result := models.VirtualMachineOperationResponse{
			ID:        id,
			Operation: "Stop",
			Status:    "Success",
		}

		_ = json.NewEncoder(w).Encode(result)
		if force {
			ctx.LogInfof("Machine force stopped: %v", id)
		} else {
			ctx.LogInfof("Machine stopped: %v", id)
		}
	}
}

// @Summary		Restarts a virtual machine
// @Description	This endpoint restarts a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id	path		string	true	"Machine ID"
// @Success		200	{object}	models.VirtualMachineOperationResponse
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/restart [put]
func RestartVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]

		err := svc.RestartVm(ctx, id)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		w.WriteHeader(http.StatusOK)
		result := models.VirtualMachineOperationResponse{
			ID:        id,
			Operation: "Restart",
			Status:    "Success",
		}
		_ = json.NewEncoder(w).Encode(result)
		ctx.LogInfof("Machine restarted: %v", id)
	}
}

// @Summary		Suspends a virtual machine
// @Description	This endpoint suspends a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id	path		string	true	"Machine ID"
// @Success		200	{object}	models.VirtualMachineOperationResponse
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/suspend [put]
func SuspendVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]

		err := svc.SuspendVm(ctx, id)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		w.WriteHeader(http.StatusOK)
		result := models.VirtualMachineOperationResponse{
			ID:        id,
			Operation: "Suspend",
			Status:    "Success",
		}
		_ = json.NewEncoder(w).Encode(result)
		ctx.LogInfof("Machine suspended: %v", id)
	}
}

// @Summary		Resumes a virtual machine
// @Description	This endpoint resumes a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id	path		string	true	"Machine ID"
// @Success		200	{object}	models.VirtualMachineOperationResponse
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/resume [put]
func ResumeMachineController() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]

		err := svc.ResumeVm(ctx, id)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		w.WriteHeader(http.StatusOK)
		result := models.VirtualMachineOperationResponse{
			ID:        id,
			Operation: "Resume",
			Status:    "Success",
		}
		_ = json.NewEncoder(w).Encode(result)
		ctx.LogInfof("Machine resumed: %v", id)
	}
}

// @Summary		Reset a virtual machine
// @Description	This endpoint reset a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id	path		string	true	"Machine ID"
// @Success		200	{object}	models.VirtualMachineOperationResponse
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/reset [put]
func ResetMachineController() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]

		err := svc.ResetVm(ctx, id)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		w.WriteHeader(http.StatusOK)
		result := models.VirtualMachineOperationResponse{
			ID:        id,
			Operation: "Reset",
			Status:    "Success",
		}
		_ = json.NewEncoder(w).Encode(result)
		ctx.LogInfof("Machine reset: %v", id)
	}
}

// @Summary		Pauses a virtual machine
// @Description	This endpoint pauses a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id	path		string	true	"Machine ID"
// @Success		200	{object}	models.VirtualMachineOperationResponse
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/pause [put]
func PauseVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]

		err := svc.PauseVm(ctx, id)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		w.WriteHeader(http.StatusOK)
		result := models.VirtualMachineOperationResponse{
			ID:        id,
			Operation: "Pause",
			Status:    "Success",
		}

		_ = json.NewEncoder(w).Encode(result)
		ctx.LogInfof("Machine paused: %v", id)
	}
}

// @Summary		Deletes a virtual machine
// @Description	This endpoint deletes a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id	path	string	true	"Machine ID"
// @Success		202
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id} [delete]
func DeleteVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]

		// Get force parameter from query string
		force := r.URL.Query().Get("force") == "true"

		err := svc.DeleteVm(ctx, id, force)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		w.WriteHeader(http.StatusAccepted)
		ctx.LogInfof("Machine deleted: %v", id)
	}
}

// @Summary		Get the current state of a virtual machine
// @Description	This endpoint returns the current state of a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id	path		string	true	"Machine ID"
// @Success		200	{object}	models.VirtualMachineStatusResponse
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/status [get]
func GetVirtualMachineStatusHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]

		response, err := svc.VmStatus(ctx, id)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		result := models.VirtualMachineStatusResponse{
			ID:           response.UUID,
			Status:       response.Status,
			IpConfigured: response.IPConfigured,
		}

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(result)
		ctx.LogInfof("Machine status returned: %v", id)
	}
}

// @Summary		Configures a virtual machine
// @Description	This endpoint configures a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id				path		string								true	"Machine ID"
// @Param			configRequest	body		models.VirtualMachineConfigRequest	true	"Machine Set Request"
// @Success		200				{object}	models.VirtualMachineConfigResponse
// @Failure		400				{object}	models.ApiErrorResponse
// @Failure		401				{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/set [put]
func SetVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.VirtualMachineConfigRequest
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}
		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		params := mux.Vars(r)
		id := params["id"]

		if err := svc.ConfigureVm(ctx, id, &request); err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		result := models.VirtualMachineConfigResponse{
			Operations: make([]models.VirtualMachineConfigResponseOperation, 0),
		}

		for _, op := range request.Operations {
			rOp := models.VirtualMachineConfigResponseOperation{
				Group:     op.Group,
				Operation: op.Operation,
			}
			if op.Error != nil {
				rOp.Status = "Error"
				rOp.Error = op.Error.Error()
			} else {
				rOp.Status = "Success"
			}

			result.Operations = append(result.Operations, rOp)
		}

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(result)
		ctx.LogInfof("Machine configured: %v", id)
	}
}

// @Summary		Clones a virtual machine
// @Description	This endpoint clones a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id				path		string										true	"Machine ID"
// @Param			configRequest	body		models.VirtualMachineCloneCommandRequest	true	"Machine Clone Request"
// @Success		200				{object}	models.VirtualMachineCloneCommandResponse
// @Failure		400				{object}	models.ApiErrorResponse
// @Failure		401				{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/clone [put]
func CloneVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.VirtualMachineCloneCommandRequest
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}
		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		params := mux.Vars(r)
		id := params["id"]

		// Per-host VM count limit: a clone adds one VM to the host.
		releaseSlot, err := svc.ReserveVmSlot(ctx, "")
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}
		defer releaseSlot()

		// Per-host CPU/memory gate. A clone request carries no specs of its own — the
		// clone inherits the source's hardware — so it is admitted count-only rather
		// than charged an amount the request never stated.
		releaseCapacity, err := svc.ReserveVmCapacity(ctx, "", 0, 0)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}
		defer releaseCapacity()

		cloneStart := time.Now()
		cloneErr := svc.CloneVm(ctx, id, strings.TrimSpace(request.CloneName), strings.TrimSpace(request.DestinationPath))
		trackCloneTelemetry(ctx, svc, id, strings.TrimSpace(request.DestinationPath), cloneStart, cloneErr)
		if cloneErr != nil {
			ReturnApiError(ctx, w, models.NewFromError(cloneErr))
			return
		}
		result := models.VirtualMachineCloneCommandResponse{}

		vmId, err := svc.GetVmSync(ctx, request.CloneName)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		result.Id = vmId.ID
		result.Status = "Success"

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(result)
		ctx.LogInfof("Machine %v cloned successfully to %v with id %v", id, request.CloneName, result.Id)
	}
}

// @Summary		Executes a command on a virtual machine
// @Description	This endpoint executes a command on a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id				path		string										true	"Machine ID"
// @Param			executeRequest	body		models.VirtualMachineExecuteCommandRequest	true	"Machine Execute Command Request"
// @Success		200				{object}	models.VirtualMachineExecuteCommandResponse
// @Failure		400				{object}	models.ApiErrorResponse
// @Failure		401				{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/execute [put]
func ExecuteCommandOnVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.VirtualMachineExecuteCommandRequest
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService
		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}
		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		params := mux.Vars(r)
		id := params["id"]

		if response, err := svc.ExecuteCommandOnVm(ctx, id, &request); err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		} else {
			w.WriteHeader(http.StatusOK)
			defer r.Body.Close()
			_ = json.NewEncoder(w).Encode(response)
			ctx.LogInfof("Command executed on machine: %v", id)
		}
	}
}

// @Summary		Uploads a file to a virtual machine
// @Description	This endpoint executes a command on a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id				path		string								true	"Machine ID"
// @Param			executeRequest	body		models.VirtualMachineUploadRequest	true	"Machine Upload file Command Request"
// @Success		200				{object}	models.VirtualMachineUploadResponse
// @Failure		400				{object}	models.ApiErrorResponse
// @Failure		401				{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/upload [post]
func UploadFileToVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.VirtualMachineUploadRequest
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService
		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}
		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		params := mux.Vars(r)
		id := params["id"]

		if response, err := svc.LocalUploadToVm(ctx, id, &request); err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		} else {
			w.WriteHeader(http.StatusOK)
			defer r.Body.Close()
			_ = json.NewEncoder(w).Encode(response)
			ctx.LogInfof("Command executed on machine: %v", id)
		}
	}
}

// @Summary		Renames a virtual machine
// @Description	This endpoint Renames a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id				path		string								true	"Machine ID"
// @Param			renameRequest	body		models.RenameVirtualMachineRequest	true	"Machine Rename Request"
// @Success		200				{object}	models.ParallelsVM
// @Failure		400				{object}	models.ApiErrorResponse
// @Failure		401				{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/rename [put]
func RenameVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.RenameVirtualMachineRequest
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		params := mux.Vars(r)
		id := params["id"]
		request.ID = id

		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}
		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		if err := svc.RenameVm(ctx, request); err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		vm, err := svc.GetVmSync(ctx, id)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		if vm == nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: fmt.Sprintf("Machine %v not found", id),
				Code:    http.StatusNotFound,
			})
			return
		}

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(vm)
		ctx.LogInfof("Machine renamed: %v", id)
	}
}

// @Summary		Registers a virtual machine
// @Description	This endpoint registers a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id				path		string									true	"Machine ID"
// @Param			registerRequest	body		models.RegisterVirtualMachineRequest	true	"Machine Register Request"
// @Success		200				{object}	models.ParallelsVM
// @Failure		400				{object}	models.ApiErrorResponse
// @Failure		401				{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/register [post]
func RegisterVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.RegisterVirtualMachineRequest
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}
		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		if err := svc.RegisterVm(ctx, request); err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		filter := fmt.Sprintf("Home=%s/,i", request.Path)
		vms := []models.ParallelsVM{}
		var err error
		// To avoid race condition, retry fetching the VM from cache for up to 30 seconds
		retryTime := 30 * time.Second
		endTime := time.Now().Add(retryTime)
		for time.Now().Before(endTime) {
			vms, err = svc.GetCachedVms(ctx, filter)
			if err == nil && len(vms) > 0 {
				ctx.LogInfof("Vm found in cache after register: %v", vms[0].ID)
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if len(vms) == 0 {
			ctx.LogInfof("Cache vm timeout reached, trying direct fetch")
			vms, err = svc.GetVms(ctx, filter)
		}
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		if len(vms) == 0 {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: fmt.Sprintf("Machine %v not found", request.Path),
				Code:    http.StatusNotFound,
			})
			return
		}

		if len(vms) != 1 {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: fmt.Sprintf("Multiple machines found for %v", request.Path),
				Code:    http.StatusInternalServerError,
			})
			return
		}

		if request.MachineName != "" {
			if err := svc.RenameVm(ctx, models.RenameVirtualMachineRequest{
				ID:      vms[0].ID,
				NewName: request.MachineName,
			}); err != nil {
				message := err.Error()
				if message != "error: VM is not stopped" {
					ReturnApiError(ctx, w, models.ApiErrorResponse{
						Message: "Failed to rename VM: " + err.Error(),
						Code:    http.StatusBadRequest,
					})
					return
				}
			}

			vms[0].Name = request.MachineName
		}

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(vms[0])
		ctx.LogInfof("Machine registered: %v", vms[0].ID)
	}
}

// @Summary		Unregister a virtual machine
// @Description	This endpoint unregister a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id					path		string									true	"Machine ID"
// @Param			unregisterRequest	body		models.UnregisterVirtualMachineRequest	true	"Machine Unregister Request"
// @Success		200					{object}	models.ApiCommonResponse
// @Failure		400					{object}	models.ApiErrorResponse
// @Failure		401					{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/unregister [post]
func UnregisterVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.UnregisterVirtualMachineRequest
		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService
		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}
		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		params := mux.Vars(r)
		id := params["id"]
		request.ID = id

		if err := svc.UnregisterVm(ctx, request); err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}

		ReturnApiCommonResponse(w)
		ctx.LogInfof("Machine unregistered: %v", id)
	}
}

// @Summary		Creates a virtual machine
// @Description	This endpoint creates a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			createRequest	body		models.CreateVirtualMachineRequest	true	"New Machine Request"
// @Success		200				{object}	models.CreateVirtualMachineResponse
// @Failure		400				{object}	models.ApiErrorResponse
// @Failure		401				{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines [post]
func CreateVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)

		var request models.CreateVirtualMachineRequest
		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		if err := populateMachineRequestArchitecture(ctx, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		// Decide which service to use to create the VM
		if request.PackerTemplate != nil {
			response, err := createPackerTemplate(ctx, request)
			if err != nil {
				ReturnApiError(ctx, w, models.NewFromError(err))
				return
			}

			w.WriteHeader(http.StatusOK)
			defer r.Body.Close()
			_ = json.NewEncoder(w).Encode(response)
			ctx.LogInfof("Machine created using packer template: %v", response.ID)
			return
		} else if request.VagrantBox != nil {
			response, err := createVagrantBox(ctx, request)
			if err != nil {
				ReturnApiError(ctx, w, models.NewFromError(err))
				return
			}

			w.WriteHeader(http.StatusOK)
			defer r.Body.Close()
			_ = json.NewEncoder(w).Encode(response)
			ctx.LogInfof("Machine created using vagrant box: %v", response.ID)
			return
		} else if request.CatalogManifest != nil {
			isInternalCall := r.Header.Get(constants.INTERNAL_API_CLIENT) == "true"
			callerID, _ := getEffectiveCallerID(ctx)

			if isInternalCall {
				orchestratorJobID := r.Header.Get(constants.ORCHESTRATOR_JOB_ID_HEADER)

				jobManager := jobs.Get(ctx)
				if jobManager == nil {
					ReturnApiError(ctx, w, models.NewFromErrorWithCode(errors.New("Job Manager is not available"), http.StatusInternalServerError))
					return
				}

				job, err := jobManager.CreateOrchestratorJob(callerID, "orchestrator", "create", "Initializing catalog machine creation (orchestrator)", orchestratorJobID)
				if err != nil {
					if ReturnDrainingError(ctx, w, err) {
						return
					}
					ReturnApiError(ctx, w, models.NewFromErrorWithCode(err, http.StatusInternalServerError))
					return
				}
				ctx.LogInfof("[Orchestrator] [Host] Created local job with orchestrator ID %s", job.ID)

				response, err := createCatalogMachine(ctx, request, orchestratorJobID)
				if err != nil {
					if jobManager != nil {
						_ = jobManager.MarkJobError(orchestratorJobID, err)
					}
					ReturnApiError(ctx, w, models.NewFromError(err))
					return
				}
				w.WriteHeader(http.StatusOK)
				defer r.Body.Close()
				_ = json.NewEncoder(w).Encode(response)
				ctx.LogInfof("Machine created using catalog: %v", response.ID)
				return
			}

			jobManager := jobs.Get(ctx)
			if jobManager == nil {
				ReturnApiError(ctx, w, models.NewFromErrorWithCode(errors.New("Job Manager is not available"), http.StatusInternalServerError))
				return
			}

			job, err := jobManager.CreateNewJob(callerID, "machines", "create", "Initializing catalog machine creation")
			if err != nil {
				if ReturnDrainingError(ctx, w, err) {
					return
				}
				ReturnApiError(ctx, w, models.NewFromErrorWithCode(err, http.StatusInternalServerError))
				return
			}

			_, _ = jobManager.UpdateJobProgress(job.ID, 1, constants.JobStateRunning)
			response, err := createCatalogMachine(ctx, request, job.ID)
			if err != nil {
				_ = jobManager.MarkJobError(job.ID, err)
				ReturnApiError(ctx, w, models.NewFromError(err))
				return
			}

			resultMessage := fmt.Sprintf("Virtual machine %s created", response.ID)
			_ = jobManager.MarkJobCompleteWithRecord(job.ID, resultMessage, response.ID, response.Name, "virtual_machine", response.Host)

			w.WriteHeader(http.StatusOK)
			defer r.Body.Close()
			_ = json.NewEncoder(w).Encode(response)
			ctx.LogInfof("Machine created using catalog: %v", response.ID)
			return
		} else {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: no template was specified",
				Code:    http.StatusBadRequest,
			})
			return
		}
	}
}

// @Summary		Creates a virtual machine asynchronously
// @Description	This endpoint creates a virtual machine in the background and returns a Job ID to track progress
// @Tags			Machines
// @Produce		json
// @Param			createRequest	body		models.CreateVirtualMachineRequest	true	"New Machine Request"
// @Success		202				{object}	models.JobResponse
// @Failure		400				{object}	models.ApiErrorResponse
// @Failure		401				{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/async [post]
func AsyncCreateVirtualMachineHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)

		callerID, ok := getEffectiveCallerID(ctx)
		if !ok {
			ReturnApiError(ctx, w, models.ApiErrorResponse{Code: http.StatusUnauthorized, Message: "User not found"})
			return
		}

		var request models.CreateVirtualMachineRequest
		if err := http_helper.MapRequestBody(r, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		if request.CatalogManifest == nil || request.PackerTemplate != nil || request.VagrantBox != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: async machine creation currently supports only catalog_manifest",
				Code:    http.StatusBadRequest,
			})
			return
		}

		if err := populateMachineRequestArchitecture(ctx, &request); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		if err := request.Validate(); err != nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Invalid request body: " + err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		if r.Header.Get(constants.INTERNAL_API_CLIENT) == "true" {
			orchestratorJobID := r.Header.Get(constants.ORCHESTRATOR_JOB_ID_HEADER)
			if orchestratorJobID != "" {
				jobManager := jobs.Get(ctx)
				if jobManager != nil {
					job, _ := jobManager.CreateOrchestratorJob(callerID, "orchestrator", "create", "Initializing catalog machine creation (orchestrator)", orchestratorJobID)
					if job != nil {
						ctx.LogInfof("[Orchestrator] [Host] Created local job with orchestrator ID %s", job.ID)
					}
				}
				go func(orchJobID string, req models.CreateVirtualMachineRequest) {
					asyncCtx := basecontext.NewRootBaseContext()
					defer func() {
						if rec := recover(); rec != nil {
							asyncCtx.LogErrorf("[Machines] Panic in internal async create for job %s: %v", orchJobID, rec)
							if jobManager != nil {
								_ = jobManager.MarkJobError(orchJobID, fmt.Errorf("internal error: %v", rec))
							}
						}
					}()
					result, err := createCatalogMachine(asyncCtx, req, orchJobID)
					if err != nil {
						if jobManager != nil {
							_ = jobManager.MarkJobError(orchJobID, err)
						}
						return
					}
					if jobManager != nil {
						_ = jobManager.MarkJobCompleteWithRecord(orchJobID,
							fmt.Sprintf("Virtual machine %s created", result.ID),
							result.ID, result.Name, "virtual_machine", result.Host)
					}
				}(orchestratorJobID, request)
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(models.JobResponse{ID: orchestratorJobID})
				ctx.LogInfof("Internal async machine create started for orchestrator job: %v", orchestratorJobID)
				return
			}
		}

		catalogConnection, err := resolveCatalogMachineConnection(ctx, request.CatalogManifest)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}
		request.CatalogManifest.Connection = catalogConnection
		request.CatalogManifest.CatalogManagerId = ""

		jobManager := jobs.Get(ctx)
		if jobManager == nil {
			ReturnApiError(ctx, w, models.NewFromErrorWithCode(errors.New("Job Manager is not available"), http.StatusInternalServerError))
			return
		}

		job, err := jobManager.CreateNewJob(callerID, "machines", "create", "Initializing catalog machine creation")
		if err != nil {
			if ReturnDrainingError(ctx, w, err) {
				return
			}
			ReturnApiError(ctx, w, models.NewFromErrorWithCode(err, http.StatusInternalServerError))
			return
		}

		go func(jobID string, req models.CreateVirtualMachineRequest) {
			asyncCtx := basecontext.NewRootBaseContext()
			defer func() {
				if rec := recover(); rec != nil {
					asyncCtx.LogErrorf("[Machines] Panic in async create goroutine for job %s: %v", jobID, rec)
					_ = jobManager.MarkJobError(jobID, fmt.Errorf("internal error: %v", rec))
				}
			}()
			_, _ = jobManager.UpdateJobProgress(jobID, 1, constants.JobStateRunning)
			result, err := createCatalogMachine(asyncCtx, req, jobID)
			if err != nil {
				_ = jobManager.MarkJobError(jobID, err)
				return
			}

			resultMessage := fmt.Sprintf("Virtual machine %s created", result.ID)
			_ = jobManager.MarkJobCompleteWithRecord(jobID, resultMessage, result.ID, result.Name, "virtual_machine", result.Host)
		}(job.ID, request)

		response := mappers.MapJobToApiJob(*job)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(response)
		ctx.LogInfof("Async machine create started, job ID: %v", response.ID)
	}
}

// @Summary		Creates a snapshot for a virtual machine
// @Description	This endpoint creates a snapshot for a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id				path		string							true	"Machine ID"
// @Param			createRequest	body		models.CreateVMSnapshotRequest	true	"Create Snapshot Request"
// @Success		202				{object}	models.ApiCommonResponse
// @Failure		400				{object}	models.ApiErrorResponse
// @Failure		401				{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/snapshots [post]
func CreateVMSnapshot() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.CreateVMSnapshotRequest
		ctx.LogInfof("[controllers/machines][snapshots] Creating snapshot")

		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			ctx.LogErrorf("[controllers/machines][snapshots] Error decoding JSON: %v", err)
			return
		}

		// Extract ID from path
		params := mux.Vars(r)
		VMId := params["id"]

		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		response, err := svc.CreateVMSnapshot(ctx, VMId, &request)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}
		var snapshots *models.ListVMSnapshotResponse
		for i := 0; i < 20; i++ {
			time.Sleep(500 * time.Millisecond)
			snapshots, err = svc.GetVMSnapshotsFromDB(ctx, VMId)
			if err != nil {
				ReturnApiError(ctx, w, models.NewFromError(err))
				return
			}
			if snapshots == nil {
				ReturnApiError(ctx, w, models.NewFromError(errors.NewWithCodef(http.StatusInternalServerError, "snapshot database is unavailable for virtual machine %s", VMId)))
				return
			}
			for _, snapshot := range snapshots.Snapshots {
				if snapshot.ID == response.SnapshotId {
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(response)
					return
				}
			}
		}

		ReturnApiError(ctx, w, models.ApiErrorResponse{
			Message: "Snapshot not created",
			Code:    http.StatusBadRequest,
		})
	}
}

// @Summary		Deletes a snapshot of a virtual machine
// @Description	This endpoint deletes a snapshot of a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id			path	string	true	"Machine ID"
// @Param			snapshot_id	path	string	true	"Snapshot ID"
// @Success		202
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/snapshots/{snapshot_id} [delete]
func DeleteVMSnapshot() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.DeleteVMSnapshotRequest
		ctx.LogInfof("[controllers/machines][snapshots] Deleting snapshot")

		params := mux.Vars(r)
		VMId := params["id"]
		SnapshotId := params["snapshot_id"]

		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		err := svc.DeleteVMSnapshot(ctx, VMId, SnapshotId, &request)
		if err != nil {
			err = fmt.Errorf("please check snapshot id[%s]: %v", SnapshotId, err)
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}

		for i := 0; i < 20; i++ {
			time.Sleep(500 * time.Millisecond)
			snapshots, err := svc.GetVMSnapshotsFromDB(ctx, VMId)
			if err != nil {
				ReturnApiError(ctx, w, models.NewFromError(err))
				return
			}
			if snapshots == nil {
				ReturnApiError(ctx, w, models.NewFromError(errors.NewWithCodef(http.StatusInternalServerError, "snapshot database is unavailable for virtual machine %s", VMId)))
				return
			}
			found := false
			for _, snapshot := range snapshots.Snapshots {
				if snapshot.ID == SnapshotId {
					found = true
					break
				}
			}
			if !found {
				w.WriteHeader(http.StatusAccepted)
				return
			}
		}

		ReturnApiError(ctx, w, models.ApiErrorResponse{
			Message: "Snapshot not deleted",
			Code:    http.StatusBadRequest,
		})
	}
}

// @Summary		Deletes all snapshots of a virtual machine
// @Description	This endpoint deletes all snapshots of a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id	path	string	true	"Machine ID"
// @Success		202
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/snapshots [delete]
func DeleteAllVMSnapshots() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)

		ctx.LogInfof("[controllers/machines][snapshots] Deleting All snapshots")

		params := mux.Vars(r)
		VMId := params["id"]

		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		snapshots, err := svc.GetVMSnapshotsFromDB(ctx, VMId)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}
		if snapshots == nil {
			ReturnApiError(ctx, w, models.NewFromError(errors.NewWithCodef(http.StatusInternalServerError, "snapshot database is unavailable for virtual machine %s", VMId)))
			return
		}

		for _, snapshot := range snapshots.Snapshots {
			err = svc.DeleteVMSnapshot(ctx, VMId, snapshot.ID, &models.DeleteVMSnapshotRequest{})
			if err != nil {
				err = fmt.Errorf("please check snapshot id[%s]: %v", snapshot.ID, err)
				ReturnApiError(ctx, w, models.ApiErrorResponse{
					Message: err.Error(),
					Code:    http.StatusBadRequest,
				})
				return
			}
		}

		for i := 0; i < 20; i++ {
			time.Sleep(500 * time.Millisecond)
			snapshot, err := svc.GetVMSnapshotsFromDB(ctx, VMId)
			if err != nil {
				ReturnApiError(ctx, w, models.NewFromError(err))
				return
			}
			if snapshot == nil {
				ReturnApiError(ctx, w, models.NewFromError(errors.NewWithCodef(http.StatusInternalServerError, "snapshot database is unavailable for virtual machine %s", VMId)))
				return
			}
			if len(snapshot.Snapshots) == 0 {
				w.WriteHeader(http.StatusAccepted)
				return
			}
		}

		ReturnApiError(ctx, w, models.ApiErrorResponse{
			Message: "Snapshots not deleted",
			Code:    http.StatusBadRequest,
		})
	}
}

// @Summary		Lists snapshots of a virtual machine
// @Description	This endpoint lists snapshots of a virtual machine
// @Tags			Machines
// @Produce		json
// @Param			id	path		string	true	"Machine ID"
// @Success		202	{object}	models.ApiCommonResponse
// @Failure		400	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/snapshots [get]
func ListVMSnapshot() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		ctx.LogInfof("[controllers/machines][snapshots] Listing snapshots")

		params := mux.Vars(r)
		VMId := params["id"]
		// qeury params for grouping snapshots by parent or not
		query := r.URL.Query()
		groupByParent := query.Get("group")

		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		var response *models.ListVMSnapshotResponse
		var err error
		if groupByParent == "true" {
			response, err = svc.GetVMSnapshotsTreeFromDB(ctx, VMId)
		} else {
			response, err = svc.GetVMSnapshotsFromDB(ctx, VMId)
		}

		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}
		if response == nil {
			ReturnApiError(ctx, w, models.NewFromError(errors.NewWithCodef(http.StatusInternalServerError, "snapshot database is unavailable for virtual machine %s", VMId)))
			return
		}

		w.WriteHeader(http.StatusAccepted)
		defer r.Body.Close()
		_ = json.NewEncoder(w).Encode(response)
	}
}

// @Summary		Reverts a virtual machine to a snapshot
// @Description	This endpoint reverts a virtual machine to a snapshot
// @Tags			Machines
// @Produce		json
// @Param			id				path		string							true	"Machine ID"
// @Param			snapshot_id		path		string							true	"Snapshot ID"
// @Param			revertRequest	body		models.RevertVMSnapshotRequest	false	"Revert Snapshot Request"
// @Success		202				{object}	models.ApiCommonResponse
// @Failure		400				{object}	models.ApiErrorResponse
// @Failure		401				{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/machines/{id}/snapshots/{snapshot_id}/revert [post]
func RevertVMSnapshot() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)
		var request models.RevertVMSnapshotRequest
		ctx.LogInfof("[controllers/machines][snapshots] Reverting snapshot")

		params := mux.Vars(r)
		VMId := params["id"]
		SnapshotId := params["snapshot_id"]

		provider := serviceprovider.Get()
		svc := provider.ParallelsDesktopService

		err := svc.RevertVMSnapshot(ctx, VMId, SnapshotId, &request)
		if err != nil {
			err = fmt.Errorf("please check snapshot id[%s]: %v", SnapshotId, err)
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: err.Error(),
				Code:    http.StatusBadRequest,
			})
			return
		}
		var snapshot *models.ListVMSnapshotResponse
		for i := 0; i < 20; i++ {
			time.Sleep(500 * time.Millisecond)
			snapshot, err = svc.GetVMSnapshotsFromDB(ctx, VMId)
			if err != nil {
				ReturnApiError(ctx, w, models.NewFromError(err))
				return
			}
			if snapshot == nil {
				ReturnApiError(ctx, w, models.NewFromError(errors.NewWithCodef(http.StatusInternalServerError, "snapshot database is unavailable for virtual machine %s", VMId)))
				return
			}
			for _, snapshot := range snapshot.Snapshots {
				if snapshot.ID == SnapshotId && snapshot.Current {
					w.WriteHeader(http.StatusAccepted)
					return
				}
			}

		}
		ReturnApiError(ctx, w, models.ApiErrorResponse{
			Message: "Snapshot not reverted",
			Code:    http.StatusBadRequest,
		})
	}
}

// vmCapacityCharge converts what a create is about to apply into the units the host
// CPU/memory admission gate compares against: logical CPUs and MiB.
//
// A dimension the request does not state is charged as nothing, which makes the gate
// admit count-only instead of blocking a create on a number we cannot read (the same
// posture an host takes when it has no limit configured). specs.Memory follows
// prlctl --memsize and is a plain MiB number; a suffixed "512 MB" is normalised through
// the parser the VM inventory itself uses so both sides of the comparison agree.
func vmCapacityCharge(specs *models.CreateVirtualMachineSpecs) (int64, float64) {
	if specs == nil {
		return 0, 0
	}

	var cpus int64
	if value := strings.TrimSpace(specs.Cpu); value != "" {
		if count, err := strconv.ParseInt(value, 10, 64); err == nil && count > 0 {
			cpus = count
		}
	}

	var memory float64
	if value := strings.TrimSpace(specs.Memory); value != "" {
		if size, err := strconv.ParseFloat(value, 64); err == nil && size > 0 {
			memory = size
		} else if size, err := helpers.GetSizeByteFromString(value); err == nil && size > 0 {
			memory = helpers.ConvertByteToMegabyte(size)
		}
	}

	return cpus, memory
}

func createPackerTemplate(ctx basecontext.ApiContext, request models.CreateVirtualMachineRequest) (*models.CreateVirtualMachineResponse, error) {
	provider := serviceprovider.Get()
	config := config.Get()
	if !config.GetBoolKey(constants.ENABLE_VAGRANT_PLUGIN_ENV_VAR) {
		return nil, errors.NewWithCode("Vagrant plugin is not enabled, please enable it before trying", 400)
	}

	parallelsDesktopService := provider.ParallelsDesktopService

	dbService, err := serviceprovider.GetDatabaseService(ctx)
	if err != nil {
		return nil, err
	}

	template, err := dbService.GetPackerTemplate(ctx, request.PackerTemplate.Template)
	if err != nil {
		return nil, err
	}

	if template == nil {
		return nil, errors.NewWithCodef(404, "Template %v not found", request.PackerTemplate.Template)
	}

	template.Name = request.Name
	template.Owner = request.Owner
	if request.PackerTemplate.Specs != nil {
		if request.PackerTemplate.Specs.Cpu != "" {
			template.Specs["cpu"] = request.PackerTemplate.Specs.Cpu
		}
		if request.PackerTemplate.Specs.Memory != "" {
			template.Specs["memory"] = request.PackerTemplate.Specs.Memory
		}
	}

	// Per-host VM count limit: admit the create immediately before the VM is built, so
	// a rejected request has touched nothing.
	releaseSlot, reserveErr := parallelsDesktopService.ReserveVmSlot(ctx, "")
	if reserveErr != nil {
		return nil, reserveErr
	}
	defer releaseSlot()

	// Same window for CPU and memory: the specs above are what CreateVm is about to
	// apply, so they are what this create is charged for.
	cpus, memory := vmCapacityCharge(request.PackerTemplate.Specs)
	releaseCapacity, reserveErr := parallelsDesktopService.ReserveVmCapacity(ctx, "", cpus, memory)
	if reserveErr != nil {
		return nil, reserveErr
	}
	defer releaseCapacity()

	createStart := time.Now()
	vm, err := parallelsDesktopService.CreateVm(ctx, *template, request.PackerTemplate.DesiredState)
	trackTemplateCreateTelemetry(ctx, vm, createStart, err)
	if err != nil {
		return nil, err
	}

	response := models.CreateVirtualMachineResponse{
		ID:           vm.ID,
		Name:         vm.Name,
		Owner:        template.Owner,
		CurrentState: vm.State,
	}

	return &response, nil
}

func createVagrantBox(ctx basecontext.ApiContext, request models.CreateVirtualMachineRequest) (*models.CreateVirtualMachineResponse, error) {
	provider := serviceprovider.Get()
	config := config.Get()
	if !config.GetBoolKey(constants.ENABLE_VAGRANT_PLUGIN_ENV_VAR) {
		return nil, errors.NewWithCode("Vagrant plugin is not enabled, please enable it before trying", 400)
	}

	// Per-host VM count limit: admit the create before generating any box.
	releaseSlot, reserveErr := provider.ParallelsDesktopService.ReserveVmSlot(ctx, "")
	if reserveErr != nil {
		return nil, reserveErr
	}
	defer releaseSlot()

	// The box is configured with these specs further down (ConfigureVm below), so they
	// are what the create will actually put on the hypervisor.
	cpus, memory := vmCapacityCharge(request.VagrantBox.Specs)
	releaseCapacity, reserveErr := provider.ParallelsDesktopService.ReserveVmCapacity(ctx, "", cpus, memory)
	if reserveErr != nil {
		return nil, reserveErr
	}
	defer releaseCapacity()

	vagrantService := provider.VagrantService
	parallelsDesktopService := provider.ParallelsDesktopService

	// Updating plugins
	// if err := vagrantService.UpdatePlugins(request.Owner); err != nil {
	// 	ReturnApiError(ctx, w, models.NewFromError(err))
	// 	return
	// }

	if request.VagrantBox.Box != "" {
		// Generating the vagrant file
		if content, err := vagrantService.GenerateVagrantFile(ctx, *request.VagrantBox); err != nil {
			ctx.LogErrorf("Error generating vagrant file: %v", err)
			ctx.LogErrorf("Vagrant file content: %v", content)
			return nil, err
		}
	} else {
		if !helper.FileExists(request.VagrantBox.VagrantFilePath) {
			return nil, errors.NewWithCodef(400, "Vagrant file %v not found", request.VagrantBox.VagrantFilePath)
		}
	}

	// Creating the box
	if err := vagrantService.Up(ctx, *request.VagrantBox); err != nil {
		return nil, err
	}

	var response models.CreateVirtualMachineResponse
	if request.VagrantBox.Box == "" {
		response = models.CreateVirtualMachineResponse{
			Name:         request.Name,
			ID:           "unknown",
			CurrentState: "unknown",
			Owner:        request.Owner,
		}

		vm, err := parallelsDesktopService.GetVmSync(ctx, request.Name)
		if err != nil {
			return nil, err
		}

		if vm != nil {
			response.ID = vm.ID
			response.CurrentState = vm.State
			response.Name = vm.Name
			response.Owner = vm.User
		}

	} else {
		vm, err := parallelsDesktopService.GetVmSync(ctx, request.Name)
		if err != nil {
			return nil, err
		}

		if vm == nil {
			return nil, errors.NewWithCode("The machine was not found", 404)
		}

		response = models.CreateVirtualMachineResponse{
			Name:         vm.Name,
			ID:           vm.ID,
			CurrentState: vm.State,
			Owner:        vm.User,
		}
	}

	if response.CurrentState == "running" || response.CurrentState == "unknown" {
		if err := parallelsDesktopService.StopVm(ctx, response.ID, parallelsdesktop.NewDesiredStateFlags()); err != nil {
			return nil, err
		}
		response.CurrentState = "stopped"
	}

	if request.VagrantBox.Specs != nil {
		configureRequest := models.VirtualMachineConfigRequest{
			Operations: make([]*models.VirtualMachineConfigRequestOperation, 0),
		}

		if request.VagrantBox.Specs.Cpu != "" {
			configureRequest.Operations = append(configureRequest.Operations, &models.VirtualMachineConfigRequestOperation{
				Group:     "cpu",
				Operation: "set",
				Value:     request.VagrantBox.Specs.Cpu,
			})
		}

		if request.VagrantBox.Specs.Memory != "" {
			configureRequest.Operations = append(configureRequest.Operations, &models.VirtualMachineConfigRequestOperation{
				Group:     "memory",
				Operation: "set",
				Value:     request.VagrantBox.Specs.Memory,
			})
		}

		if err := parallelsDesktopService.ConfigureVm(ctx, response.ID, &configureRequest); err != nil {
			return nil, err
		}
	}

	if request.StartOnCreate && response.CurrentState == "stopped" {
		err := parallelsDesktopService.StartVm(ctx, response.ID)
		if err != nil {
			return nil, err
		}
		response.CurrentState = "running"
	}

	return &response, nil
}

func createCatalogMachine(ctx basecontext.ApiContext, request models.CreateVirtualMachineRequest, jobID string) (*models.CreateVirtualMachineResponse, error) {
	provider := serviceprovider.Get()

	// Per-host VM count limit: admit the create before pulling anything, and hold the
	// slot for the whole operation (this call also runs inside the async goroutines).
	releaseSlot, err := provider.ParallelsDesktopService.ReserveVmSlot(ctx, jobID)
	if err != nil {
		return nil, err
	}
	defer releaseSlot()

	// Same window for CPU and memory. Only what the request states can be charged: the
	// manifest's own minimum requirements are known after the pull, and a create cannot
	// be refused over a number the pull has not produced yet — the gate admits
	// count-only and logs that it could not measure.
	cpus, memory := vmCapacityCharge(request.CatalogManifest.Specs)
	releaseCapacity, err := provider.ParallelsDesktopService.ReserveVmCapacity(ctx, jobID, cpus, memory)
	if err != nil {
		return nil, err
	}
	defer releaseCapacity()

	parallelsDesktopService := provider.ParallelsDesktopService

	catalogConnection, err := resolveCatalogMachineConnection(ctx, request.CatalogManifest)
	if err != nil {
		return nil, err
	}

	var response models.CreateVirtualMachineResponse
	pullRequest := mappers.MapPullCatalogManifestRequestFromCreateCatalogVirtualMachineRequest(*request.CatalogManifest)
	pullRequest.Connection = catalogConnection
	pullRequest.JobId = jobID
	if pullRequest.Architecture == "" {
		pullRequest.Architecture = request.Architecture
	}

	pullRequest.StartAfterPull = request.StartOnCreate

	// Validate architecture and path
	arch, err := catalog_helpers.ValidateArch(pullRequest.Architecture)
	if err != nil {
		return nil, err
	}
	path, err := catalog_helpers.ValidatePath(pullRequest.Path, pullRequest.Owner)
	if err != nil {
		return nil, err
	}
	pullRequest.Architecture = arch
	pullRequest.Path = path
	if err := pullRequest.Validate(); err != nil {
		return nil, err
	}
	err = serviceprovider.TestCacheFolderAccess(ctx)
	if err != nil {
		ctx.LogErrorf("Cache folder access test failed: %v", err)
		return nil, err
	}

	manifest := catalog.NewManifestService(ctx)
	var resultManifest *catalog_models.PullCatalogManifestResponse
	if jobID != "" {
		resultManifest = manifest.PullWithExistingJob(jobID, &pullRequest)
	} else {
		resultManifest = manifest.Pull(&pullRequest)
	}
	if resultManifest.HasErrors() {
		errorMessage := "Error pulling manifest: \n"
		for _, err := range resultManifest.Errors {
			errorMessage += "\n" + err.Error() + " "
		}

		return nil, errors.NewWithCode(errorMessage, 400)
	}

	resultData := mappers.BasePullCatalogManifestResponseToApi(*resultManifest)
	resultData.ID = resultManifest.ID

	response = models.CreateVirtualMachineResponse{
		Name:  resultData.MachineName,
		ID:    resultData.MachineID,
		Owner: request.Owner,
	}

	vm, err := parallelsDesktopService.GetVmSync(ctx, response.ID)
	if err != nil {
		return nil, err
	}
	if vm == nil {
		return nil, errors.NewWithCode("The machine was not found", 404)
	}

	response.CurrentState = vm.State

	if request.CatalogManifest.Specs != nil {

		if response.CurrentState == "running" || response.CurrentState == "unknown" {
			if err := parallelsDesktopService.StopVm(ctx, response.ID, parallelsdesktop.NewDesiredStateFlags("--drop-state")); err != nil {
				return nil, err
			}
			response.CurrentState = "stopped"
		}

		configureRequest := models.VirtualMachineConfigRequest{
			Operations: make([]*models.VirtualMachineConfigRequestOperation, 0),
		}

		if request.CatalogManifest.Specs.Cpu != "" {
			configureRequest.Operations = append(configureRequest.Operations, &models.VirtualMachineConfigRequestOperation{
				Group:     "cpu",
				Operation: "set",
				Value:     request.CatalogManifest.Specs.Cpu,
			})
		}

		if request.CatalogManifest.Specs.Memory != "" {
			configureRequest.Operations = append(configureRequest.Operations, &models.VirtualMachineConfigRequestOperation{
				Group:     "memory",
				Operation: "set",
				Value:     request.CatalogManifest.Specs.Memory,
			})
		}

		if err := parallelsDesktopService.ConfigureVm(ctx, response.ID, &configureRequest); err != nil {
			return nil, err
		}
	}

	if request.StartOnCreate && response.CurrentState == "stopped" {
		response.CurrentState = "running"
	}

	return &response, nil
}

func resolveCatalogMachineConnection(ctx basecontext.ApiContext, request *models.CreateCatalogVirtualMachineRequest) (string, error) {
	if request == nil {
		return "", errors.NewWithCode("missing catalog manifest request", http.StatusBadRequest)
	}

	connection := strings.TrimSpace(request.Connection)
	catalogManagerId := strings.TrimSpace(request.CatalogManagerId)
	if connection != "" && catalogManagerId != "" {
		return "", errors.NewWithCode("connection and catalog_manager_id cannot both be provided", http.StatusBadRequest)
	}

	if catalogManagerId != "" {
		mgr, errResp := getAuthorizedCatalogManagerForUse(ctx, catalogManagerId)
		if errResp != nil {
			return "", errors.NewWithCode(errResp.Message, errResp.Code)
		}

		managerConnection, err := buildCatalogManagerConnection(*mgr)
		if err != nil {
			return "", errors.NewWithCode(err.Error(), http.StatusBadRequest)
		}
		return managerConnection, nil
	}

	if connection == "" {
		if config.Get().IsCatalog() {
			return "", nil
		}
		return "", errors.NewWithCode("missing connection or catalog_manager_id; local catalog is not enabled", http.StatusBadRequest)
	}

	return connection, nil
}

func populateMachineRequestArchitecture(ctx basecontext.ApiContext, request *models.CreateVirtualMachineRequest) error {
	if request.Architecture != "" {
		return nil
	}

	svcCtl := system.Get()
	arch, err := svcCtl.GetArchitecture(ctx)
	if err != nil {
		return errors.NewWithCode("Failed to get architecture and none was provided", http.StatusBadRequest)
	}

	request.Architecture = arch
	return nil
}

// buildLocalCatalogConnection creates a temporary internal API key for catalog access
// Used when orchestrator IS the catalog and needs to provide credentials to remote hosts
func buildLocalCatalogConnection(ctx basecontext.ApiContext, callerID string, jobID string) (string, string, error) {
	cfg := config.Get()
	rawUrl := strings.TrimSpace(cfg.OrchestratorPublicUrl())

	ctx.LogDebugf("[Temp API Key] ORCHESTRATOR_PUBLIC_URL from config: '%s'", rawUrl)

	// Fallback to localhost:apiPort if ORCHESTRATOR_PUBLIC_URL is empty or localhost
	if rawUrl == "" || rawUrl == "localhost" {
		apiPort := cfg.ApiPort()
		if apiPort == "" {
			return "", "", fmt.Errorf("API port not configured")
		}
		schema := "http"
		if cfg.TlsEnabled() {
			schema = "https"
		}
		rawUrl = fmt.Sprintf("%s://localhost:%s", schema, apiPort)
	} else {
		// Ensure scheme (http:// or https://) is present
		if !strings.HasPrefix(rawUrl, "http://") && !strings.HasPrefix(rawUrl, "https://") {
			schema := "http"
			if cfg.TlsEnabled() {
				schema = "https"
			}
			rawUrl = fmt.Sprintf("%s://%s", schema, rawUrl)
		}
		// Remove trailing slash
		rawUrl = strings.TrimSuffix(rawUrl, "/")
	}

	// Generate unique key name and secret
	keyName := "local-catalog-" + jobID
	fullSecret := helpers.GenerateId()
	// Limit secret to 40 chars (password hashing limitation)
	plaintextSecret := fullSecret
	if len(plaintextSecret) > 40 {
		plaintextSecret = plaintextSecret[:40]
	}

	db := serviceprovider.Get().JsonDatabase
	if err := db.Connect(ctx); err != nil {
		return "", "", fmt.Errorf("failed to connect to database: %w", err)
	}

	tempKey := data_models.ApiKey{
		ID:        helpers.GenerateId(),
		Name:      keyName,
		Key:       keyName,
		Secret:    plaintextSecret, // Will be hashed by CreateApiKey
		Type:      "internal",
		UserID:    callerID,
		ExpiresAt: time.Now().Add(2 * time.Hour).Format(time.RFC3339),
	}

	_, err := db.CreateApiKey(ctx, tempKey)
	if err != nil {
		return "", "", fmt.Errorf("failed to create temp API key: %w", err)
	}

	// Connection string format for API key authentication:
	// host=<base64_encoded_apikey>@target_url
	// API key format: base64(keyName:secret)
	apiKeyValue := keyName + ":" + plaintextSecret
	encodedApiKey := base64.StdEncoding.EncodeToString([]byte(apiKeyValue))
	connStr := fmt.Sprintf("host=%s@%s", encodedApiKey, rawUrl)

	ctx.LogInfof("[Temp API Key] Created temp key '%s' for job %s", keyName, jobID)
	ctx.LogInfof("[Temp API Key] Connection string: host=<base64>@%s", rawUrl)
	ctx.LogInfof("[Temp API Key] Base64 API key starts with: %s...", encodedApiKey[:20])

	return connStr, keyName, nil
}
