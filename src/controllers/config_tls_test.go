package controllers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/stretchr/testify/require"
)

// The reload handler contract with TLS not configured (the G5 shape):
// 200 + reason in "errors", never a half-applied change; and request
// validation failures answer 4xx before anything runs.

func newJsonRequest(t *testing.T, method, target, body string) *http.Request {
	t.Helper()

	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestReloadConfigurationHandler_RejectsUnknownScope(t *testing.T) {
	restapi.NewHttpListener() // listener exists, TLS off

	recorder := httptest.NewRecorder()
	ReloadConfigurationHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/reload", `{"scope":"vault"}`))

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Contains(t, recorder.Body.String(), "unsupported reload scope")
}

func TestReloadConfigurationHandler_RejectsMalformedBody(t *testing.T) {
	restapi.NewHttpListener()

	recorder := httptest.NewRecorder()
	ReloadConfigurationHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/reload", `{"scope":`))

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Contains(t, recorder.Body.String(), "invalid request body")
}

func TestReloadConfigurationHandler_TlsDisabledReportsError(t *testing.T) {
	restapi.NewHttpListener()

	recorder := httptest.NewRecorder()
	ReloadConfigurationHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/reload", `{}`))

	require.Equal(t, http.StatusOK, recorder.Code)

	response := models.ConfigReloadResponse{}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Len(t, response.Errors, 1)
	require.Contains(t, response.Errors[0], "TLS is not enabled")
	require.Empty(t, response.Applied)
	require.NotNil(t, response.Tls)
}

func TestGetTlsCertificateStatusHandler_TlsDisabledIs404(t *testing.T) {
	restapi.NewHttpListener()

	recorder := httptest.NewRecorder()
	GetTlsCertificateStatusHandler()(recorder, httptest.NewRequest(http.MethodGet, "/v1/config/tls", nil))

	require.Equal(t, http.StatusNotFound, recorder.Code)
	require.Contains(t, recorder.Body.String(), "TLS is not enabled")
}

// Config half of the endpoint (task 05): scopes config/all are accepted and
// a failing config reload degrades to 200 + "errors" exactly like the TLS
// half — nothing is half-applied.
func TestReloadConfigurationHandler_ConfigScopeWithoutLoadedFile(t *testing.T) {
	restapi.NewHttpListener()

	recorder := httptest.NewRecorder()
	ReloadConfigurationHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/reload", `{"scope":"config"}`))

	require.Equal(t, http.StatusOK, recorder.Code)
	response := models.ConfigReloadResponse{}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Len(t, response.Errors, 1)
	require.Contains(t, response.Errors[0], "configuration file")
}

func TestReloadConfigurationHandler_AllScopeReportsBothHalves(t *testing.T) {
	restapi.NewHttpListener()

	recorder := httptest.NewRecorder()
	ReloadConfigurationHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/reload", `{"scope":"all"}`))

	require.Equal(t, http.StatusOK, recorder.Code)
	response := models.ConfigReloadResponse{}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Len(t, response.Errors, 2) // TLS off + unreadable config file
	require.Contains(t, response.Errors[0], "TLS is not enabled")
	require.Contains(t, response.Errors[1], "configuration file")
}

// Task 06: a committed Tier 2 change must trigger the listener's soft
// restart. Without the startup-injected hooks the restart reports its "not
// wired" error through the same 200 + errors contract, proving the trigger
// fires after the config commit and before the response is rendered.
func TestReloadConfigurationHandler_ConfigScopeTriggersSoftRestart(t *testing.T) {
	restapi.NewHttpListener()

	const file = "prldevops_config"
	require.NoError(t, os.WriteFile(file,
		[]byte("environment:\n  DATABASE_NUMBER_BACKUP_FILES: \"7\"\n"), 0o600))
	t.Cleanup(func() { _ = os.Remove(file) })

	recorder := httptest.NewRecorder()
	ReloadConfigurationHandler()(recorder, newJsonRequest(t, http.MethodPost, "/v1/config/tools/reload", `{"scope":"config"}`))

	require.Equal(t, http.StatusOK, recorder.Code)
	response := models.ConfigReloadResponse{}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))

	foundTier := ""
	for _, applied := range response.Applied {
		if applied.Key == "DATABASE_NUMBER_BACKUP_FILES" {
			foundTier = applied.Tier
		}
	}
	require.Equal(t, "2", foundTier, "changed Tier 2 key must be reported")
	require.Empty(t, response.SoftRestarted, "no modules touched (hooks unwired)")

	softRestartReported := false
	for _, failure := range response.Errors {
		if strings.Contains(failure, "not wired") {
			softRestartReported = true
		}
	}
	require.True(t, softRestartReported, "soft restart must be attempted after Tier 2 changes")
}
