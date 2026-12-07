package controllers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Parallels/prl-devops-service/drain"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/stretchr/testify/require"
)

// Drain endpoints (task 07): the state contract from implementation guide
// §5 — drain answers 202 with the running-jobs count, undrain 200 with
// state active; both are idempotent.

func TestDrainNodeHandler_ReportsDraining(t *testing.T) {
	defer drain.End()

	recorder := httptest.NewRecorder()
	DrainNodeHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/drain", `{"timeout_seconds":30}`))

	require.Equal(t, http.StatusAccepted, recorder.Code)

	response := models.DrainResponse{}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, drain.StateDraining, response.State)
	require.GreaterOrEqual(t, response.RunningJobs, 0)

	require.True(t, drain.IsDraining())
}

func TestDrainNodeHandler_IdempotentAndEmptyBody(t *testing.T) {
	defer drain.End()

	for i := 0; i < 2; i++ {
		recorder := httptest.NewRecorder()
		DrainNodeHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/drain", ``))
		require.Equal(t, http.StatusAccepted, recorder.Code)
	}

	require.True(t, drain.IsDraining())
}

func TestDrainNodeHandler_RejectsNegativeTimeout(t *testing.T) {
	defer drain.End()

	recorder := httptest.NewRecorder()
	DrainNodeHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/drain", `{"timeout_seconds":-1}`))

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.False(t, drain.IsDraining(), "rejected request must not begin a drain")
}

func TestDrainNodeHandler_RejectsMalformedBody(t *testing.T) {
	defer drain.End()

	recorder := httptest.NewRecorder()
	DrainNodeHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/drain", `{"timeout_seconds":`))

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.False(t, drain.IsDraining(), "rejected request must not begin a drain")
}

func TestUndrainNodeHandler_ReturnsToActive(t *testing.T) {
	drain.Begin("test")

	recorder := httptest.NewRecorder()
	UndrainNodeHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/undrain", ``))

	require.Equal(t, http.StatusOK, recorder.Code)

	response := models.DrainResponse{}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, drain.StateActive, response.State)
	require.False(t, drain.IsDraining())

	// Undraining an active node is fine too.
	recorder = httptest.NewRecorder()
	UndrainNodeHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/undrain", ``))
	require.Equal(t, http.StatusOK, recorder.Code)
}
