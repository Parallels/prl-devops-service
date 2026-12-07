package orchestrator

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/stretchr/testify/require"
)

// The probe's DRAINING answer (task 07) maps to the host-level draining
// state: reachable, finishing its jobs, out of admission — and consumers
// that skip non-healthy hosts park it automatically.

func newProbeStateServer(t *testing.T, status string) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"` + status + `"}`))
	}))
}

func TestGetHostHealthCheckState_MapsProbeStatuses(t *testing.T) {
	svc := &OrchestratorService{healthCheckTimeout: 200 * time.Millisecond}

	table := []struct {
		name   string
		status string
		want   string
	}{
		{name: "ok", status: "OK", want: "healthy"},
		{name: "draining", status: "DRAINING", want: DrainingState},
		{name: "anything else", status: "DEGRADED", want: "unhealthy"},
	}

	for _, row := range table {
		t.Run(row.name, func(t *testing.T) {
			server := newProbeStateServer(t, row.status)
			defer server.Close()

			state := svc.GetHostHealthCheckState(&data_models.OrchestratorHost{Host: server.URL})
			require.Equal(t, row.want, state)
		})
	}
}

func TestGetHostHealthCheckState_UnreachableHost(t *testing.T) {
	svc := &OrchestratorService{healthCheckTimeout: 100 * time.Millisecond}

	state := svc.GetHostHealthCheckState(&data_models.OrchestratorHost{Host: "http://127.0.0.1:1"})
	require.Equal(t, "unhealthy", state)
}
