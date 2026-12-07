package controllers

// Drain mode (task 07): take a node out of admission without taking it out
// of service. Draining flips the health probe to DRAINING (the orchestrator
// then parks the host instead of flushing it), refuses new jobs with
// 503 + Retry-After, and lets running jobs finish up to DRAIN_TIMEOUT — the
// upgrade flow the binary replacement rides on. SUPER_USER only (D8), like
// the reload endpoints.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/drain"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/restapi"
)

// drainRequest is the optional body of the drain endpoint; an empty body
// drains with the configured default timeout.
type drainRequest struct {
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

func registerConfigDrainHandlers(ctx basecontext.ApiContext, version string) {
	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/config/tools/drain").
		WithRequiredRole(constants.SUPER_USER_ROLE).
		WithHandler(DrainNodeHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/config/tools/undrain").
		WithRequiredRole(constants.SUPER_USER_ROLE).
		WithHandler(UndrainNodeHandler()).
		Register()
}

// @Summary		Drains the node
// @Description	Puts the node into drain mode: the health probe reports DRAINING (still HTTP 200), new jobs and long operations are refused with 503 and Retry-After, and running jobs keep working up to DRAIN_TIMEOUT. Idempotent — draining an already draining node just re-reports the state.
// @Tags			Config
// @Accept			json
// @Produce		json
// @Param			request	body		models.DrainRequest	false	"Optional per-drain timeout (seconds)"
// @Success		202		{object}	models.DrainResponse
// @Failure		400		{object}	models.ApiErrorResponse
// @Failure		401		{object}	models.OAuthErrorResponse
// @Failure		403		{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/config/tools/drain [post]
func DrainNodeHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)

		request := drainRequest{}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromError(err))
			return
		}
		if len(body) > 0 {
			if err := json.Unmarshal(body, &request); err != nil {
				ReturnApiError(ctx, w, models.ApiErrorResponse{
					Message: fmt.Sprintf("invalid request body: %s", err.Error()),
					Code:    http.StatusBadRequest,
				})
				return
			}
		}
		if request.TimeoutSeconds < 0 {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "timeout_seconds must be positive",
				Code:    http.StatusBadRequest,
			})
			return
		}

		drain.SetTimeoutOverride(request.TimeoutSeconds)
		drain.Begin("endpoint")
		// Begin/End are idempotent; the endpoint always reports the current
		// truth rather than erroring on a repeat.

		user := "unknown"
		if claim := ctx.GetUser(); claim != nil {
			user = claim.Username
		}
		ctx.LogInfof("POST /config/tools/drain: user=%s running_jobs=%d", user, drain.RunningJobs())

		response := models.DrainResponse{
			State:       drain.Status(),
			RunningJobs: drain.RunningJobs(),
		}

		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// @Summary		Leaves drain mode
// @Description	Returns the node to active service: the probe reports OK again and new jobs are admitted. Running jobs are untouched.
// @Tags			Config
// @Produce		json
// @Success		200	{object}	models.DrainResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Failure		403	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/config/tools/undrain [post]
func UndrainNodeHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)

		drain.End()

		user := "unknown"
		if claim := ctx.GetUser(); claim != nil {
			user = claim.Username
		}
		ctx.LogInfof("POST /config/tools/undrain: user=%s", user)

		response := models.DrainResponse{State: drain.Status()}

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}
