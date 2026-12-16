package restapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Parallels/prl-devops-service/constants"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestIdMiddlewareAdapter(t *testing.T) {
	var finalRequest *http.Request
	var requestId string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestId = r.Context().Value(constants.REQUEST_ID_KEY).(string)
		assert.NotEmpty(t, requestId)
		finalRequest = r
		w.WriteHeader(http.StatusOK)
	})

	adapter := RequestIdMiddlewareAdapter()
	wrappedHandler := adapter(handler)

	req, err := http.NewRequest(http.MethodGet, "/", nil)
	require.NoError(t, err)

	rr := httptest.NewRecorder()
	wrappedHandler.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.NotEmpty(t, finalRequest.Header.Get("X-Request-Id"))
	assert.Equal(t, finalRequest.Header.Get("X-Request-Id"), requestId)
}

func TestTelemetryRoutePath_UsesRouteTemplate(t *testing.T) {
	router := mux.NewRouter()
	var got string
	router.HandleFunc("/api/v1/orchestrator/machines/{id}/status", func(w http.ResponseWriter, r *http.Request) {
		got = telemetryRoutePath(r)
	})
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/orchestrator/machines/abc-123/status", nil))
	assert.Equal(t, "/api/v1/orchestrator/machines/{id}/status", got)
}

func TestTelemetryRoutePath_FallsBackToPath(t *testing.T) {
	r := httptest.NewRequest("GET", "/some/path", nil)
	assert.Equal(t, "/some/path", telemetryRoutePath(r))
}
