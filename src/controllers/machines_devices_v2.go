package controllers

import (
	"encoding/json"
	"net/http"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/gorilla/mux"
)

// registerVirtualMachineDevicesV2Handlers registers the v2 device management
// resource on the host module.
//
// Spike finding (card 01): WithVersion resolves against the listener versions
// registered in startup/api.go, Path resolves to <ApiPrefix>/<version>/<path>,
// Serve additionally registers the bare <ApiPrefix>/<path> alias, and the
// auth/claims middleware chain is identical for every version.
//
// The only route today is the spike probe; the six real device handlers
// (list/add/patch/remove/connect/disconnect) replace it with card 06.
func registerVirtualMachineDevicesV2Handlers(ctx basecontext.ApiContext, version string) {
	ctx.LogInfof("Registering version %s virtual machine device handlers", version)

	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/machines/{id}/devices-spike").
		WithRequiredClaim(constants.LIST_VM_CLAIM).
		WithHandler(VmDevicesSpikeHandler()).
		Register()
}

// VmDevicesSpikeHandler is a placeholder that proves /v2 routing, auth and
// swagger work end to end. Removed by card 06.
//
//	@Summary		v2 routing probe
//	@Description	Temporary spike route verifying the second API version; replaced by the device handlers.
//	@Tags			Machines
//	@Produce		json
//	@Param			id	path		string	true	"Machine ID"
//	@Success		200	{object}	map[string]string
//	@Failure		401	{object}	models.OAuthErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v2/machines/{id}/devices-spike [get]
func VmDevicesSpikeHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)

		params := mux.Vars(r)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"spike": "v2-devices",
			"id":    params["id"],
		})
	}
}
