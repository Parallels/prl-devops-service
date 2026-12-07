package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Parallels/prl-devops-service/drain"
	"github.com/stretchr/testify/require"
)

// The probe stays HTTP 200 while drained (task 07) — the node must stay
// reachable for the health path that reads the status string.

func TestProbeReportsDraining(t *testing.T) {
	listener := &HttpListener{}

	recorder := httptest.NewRecorder()
	listener.Probe()(recorder, httptest.NewRequest(http.MethodGet, "/health/probe", nil))

	require.Equal(t, http.StatusOK, recorder.Code)
	response := HealthProbeResponse{}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "OK", response.Status)

	drain.Begin("test")
	defer drain.End()

	recorder = httptest.NewRecorder()
	listener.Probe()(recorder, httptest.NewRequest(http.MethodGet, "/health/probe", nil))

	require.Equal(t, http.StatusOK, recorder.Code)
	response = HealthProbeResponse{}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "DRAINING", response.Status)
}
