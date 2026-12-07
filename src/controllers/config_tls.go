package controllers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/Parallels/prl-devops-service/security/tlsprovider"
)

// maxReloadRequestBytes bounds POST /config/tools/reload: the request is {"scope":...,"dry_run":...}.
const maxReloadRequestBytes = 4 << 10

// registerConfigTlsHandlers registers the certificate reload/observability
// endpoints (task 03). Both require SUPER_USER: they can force a certificate
// swap and expose certificate metadata (implementation guide §5, D8).
func registerConfigTlsHandlers(ctx basecontext.ApiContext, version string) {
	restapi.NewController().
		WithMethod(restapi.POST).
		WithVersion(version).
		WithPath("/config/tools/reload").
		WithRequiredRole(constants.SUPER_USER_ROLE).
		WithHandler(ReloadConfigurationHandler()).
		Register()

	restapi.NewController().
		WithMethod(restapi.GET).
		WithVersion(version).
		WithPath("/config/tls").
		WithRequiredRole(constants.SUPER_USER_ROLE).
		WithHandler(GetTlsCertificateStatusHandler()).
		Register()
}

// @Summary		Reloads the TLS certificate
// @Description	Re-reads the configured certificate source (env, files or macOS Keychain) and/or the configuration file, depending on scope (tls, config or all). Candidates are validated before any swap; on any failure the previous certificate or configuration keeps serving and the reason is reported in "errors". Key material and secret values are never echoed.
// @Tags			Config
// @Accept			json
// @Produce		json
// @Param			request	body		models.TlsReloadRequest	true	"Reload scope (tls, config or all) and optional dry_run"
// @Success		200		{object}	models.ConfigReloadResponse
// @Failure		400		{object}	models.ApiErrorResponse
// @Failure		401		{object}	models.OAuthErrorResponse
// @Failure		403		{object}	models.OAuthErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/config/tools/reload [post]
func ReloadConfigurationHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)

		request := models.TlsReloadRequest{}
		// The body is a tiny JSON object; cap it so a SUPER_USER client cannot make the node buffer an arbitrary payload.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxReloadRequestBytes))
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

		scope := request.Scope
		if scope == "" {
			scope = "tls"
		}
		switch scope {
		case "tls", "config", "all":
		default:
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: fmt.Sprintf("unsupported reload scope '%s': expected tls, config or all", scope),
				Code:    http.StatusBadRequest,
			})
			return
		}

		listener := restapi.Get()
		if listener == nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "the API listener is not running",
				Code:    http.StatusServiceUnavailable,
			})
			return
		}

		response := models.ConfigReloadResponse{
			Applied:             []models.AppliedKey{},
			SoftRestarted:       []string{},
			NeedsProcessRestart: []models.NeedsProcessRestart{},
			Errors:              []string{},
		}

		if scope != "config" {
			reloadTls(ctx, listener, &response, request.DryRun)
		}

		if scope == "config" || scope == "all" {
			softPending := reloadConfig(ctx, &response, request.DryRun)
			// Tier 2 keys are in the snapshot already; the soft restart is
			// what makes the subsystems re-read them (task 06). soft_restarted
			// lists the module services touched, per the API contract.
			if softPending && !request.DryRun {
				outcome, restartErr := listener.SoftRestart(ctx)
				if restartErr != nil {
					response.Errors = append(response.Errors, restartErr.Error())
				} else {
					response.SoftRestarted = append(response.SoftRestarted, outcome.ModulesRestarted...)
				}
			}
		}

		// Audit line: who forced a reload and what happened. No secrets.
		user := "unknown"
		if claim := ctx.GetUser(); claim != nil {
			user = claim.Username
		}
		ctx.LogInfof("POST /config/tools/reload: user=%s scope=%s dry_run=%v applied=%d errors=%d",
			user, scope, request.DryRun, len(response.Applied), len(response.Errors))

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}
}

// @Summary		Gets the TLS certificate status
// @Description	Returns the non-secret description of the certificate currently served: source, subject, issuer, serial, validity window and the last reload diagnostics. Key material is never exposed.
// @Tags			Config
// @Produce		json
// @Success		200	{object}	models.TlsCertificateStatus
// @Failure		401	{object}	models.OAuthErrorResponse
// @Failure		403	{object}	models.OAuthErrorResponse
// @Failure		404	{object}	models.ApiErrorResponse
// @Security		ApiKeyAuth
// @Security		BearerAuth
// @Router			/v1/config/tls [get]
func GetTlsCertificateStatusHandler() restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)

		listener := restapi.Get()
		if listener == nil || listener.CertReloader() == nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "TLS is not enabled on this node",
				Code:    http.StatusNotFound,
			})
			return
		}

		status := listener.CertReloader().Status()
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(tlsStatusToModel(status))
	}
}

func tlsStatusToModel(status tlsprovider.Status) *models.TlsCertificateStatus {
	return &models.TlsCertificateStatus{
		Source:          status.Source,
		Subject:         status.Subject,
		Issuer:          status.Issuer,
		Serial:          status.Serial,
		NotBefore:       status.NotBefore,
		NotAfter:        status.NotAfter,
		DaysLeft:        status.DaysLeft,
		LastReloadAt:    status.LastReloadAt,
		LastReloadError: status.LastReloadError,
	}
}

// reloadTls applies the certificate half of a reload (task 03).
func reloadTls(ctx basecontext.ApiContext, listener *restapi.HttpListener, response *models.ConfigReloadResponse, dryRun bool) {
	var status tlsprovider.Status
	var reloadErr error
	swapped := false
	if listener.CertReloader() == nil {
		reloadErr = fmt.Errorf("TLS is not enabled: no certificate source to reload")
	} else if dryRun {
		info, err := listener.CertReloader().Check(ctx)
		if err != nil {
			reloadErr = err
		} else {
			status = tlsprovider.Status{
				Source: info.Source, Subject: info.Subject, Issuer: info.Issuer,
				Serial: info.Serial, NotBefore: info.NotBefore, NotAfter: info.NotAfter,
			}
		}
	} else {
		swapped, reloadErr = listener.ReloadCertificate(ctx)
		status = listener.CertReloader().Status()
	}

	if reloadErr != nil {
		// The previous certificate keeps serving; the response stays 200
		// with the reason in "errors" — that is the contract (G5).
		response.Errors = append(response.Errors, reloadErr.Error())
	} else if swapped {
		response.Applied = append(response.Applied, models.AppliedKey{Key: "tls.certificate", Tier: "1"})
	}
	response.Tls = tlsStatusToModel(status)
}

// reloadConfig applies the config-file half of a reload (task 05). The
// report carries keys and tiers only — never values — so the response and
// logs cannot leak secrets from the diff. The return value says whether any
// Tier 2 key changed (the caller then runs the soft restart).
func reloadConfig(ctx basecontext.ApiContext, response *models.ConfigReloadResponse, dryRun bool) bool {
	report, err := config.GetFileReloader().Reload(ctx, dryRun)
	if err != nil {
		// The old configuration keeps serving; report like the TLS path.
		response.Errors = append(response.Errors, err.Error())
		return false
	}
	if report == nil {
		return false
	}

	for _, applied := range report.Applied {
		response.Applied = append(response.Applied, models.AppliedKey{Key: applied.Key, Tier: tierToResponse(applied.Tier)})
	}
	for _, needsRestart := range report.NeedsProcessRestart {
		response.NeedsProcessRestart = append(response.NeedsProcessRestart,
			models.NeedsProcessRestart{Key: needsRestart.Key, Reason: needsRestart.Reason})
	}
	response.Errors = append(response.Errors, report.Errors...)

	return !dryRun && report.Changed && len(report.SoftRestarted) > 0
}

func tierToResponse(tier config.ReloadTier) string {
	switch tier {
	case config.TierHot:
		return "1"
	case config.TierSoftRestart:
		return "2"
	default:
		return "3"
	}
}
