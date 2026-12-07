package restapi

import (
	"encoding/json"
	"net/http"

	"github.com/Parallels/prl-devops-service/drain"
)

type HealthProbeResponse struct {
	Status string `json:"status"`
}

// @Summary		Gets the API Health Probe
// @Description	This endpoint returns the API Health Probe. HTTP 200 always;
// @Description	while the node is draining the status reads "DRAINING" (task 07)
// @Description	so load balancers and the orchestrator stop admitting work
// @Description	without treating the node as unhealthy.
// @Tags			Config
// @Produce		json
// @Success		200	{object}	map[string]string
// @Failure		402	{object}	models.ApiErrorResponse
// @Failure		401	{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/health/probe [get]
func (c *HttpListener) Probe() ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		response := HealthProbeResponse{
			Status: drain.ProbeStatus(),
		}

		w.WriteHeader(http.StatusOK)
		defer r.Body.Close()
		_ = json.NewEncoder(w).Encode(response)
	}
}
