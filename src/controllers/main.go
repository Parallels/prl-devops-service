package controllers

import (
	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
)

func RegisterV1Handlers(ctx basecontext.ApiContext) error {
	version := "v1"
	registerAuthorizationHandlers(ctx, version)
	registerUsersHandlers(ctx, version)
	registerApiKeysHandlers(ctx, version)
	registerClaimsHandlers(ctx, version)
	registerRolesHandlers(ctx, version)
	if config.Get().IsCatalogManager() {
		registerCatalogManagerHandlers(ctx, version)
	}
	registerJobsHandlers(ctx, version)

	if config.Get().IsHost() {
		registerCacheHandlers(ctx, version)
		// Host-only orchestrator push channel (POST /settings/apply).
		registerHostSettingsHandlers(ctx, version)
	}
	if config.Get().IsCatalog() {
		registerCatalogManifestHandlers(ctx, version)

		// Serving the catalog directory over HTTP is its own opt-in, separate from
		// running the catalog module at all. Both halves have to be there: the
		// switch, and a directory the operator actually named. Enabled with an
		// unusable path says so once, loudly, and registers nothing — the
		// alternative is endpoints that 404 everything and leave an operator
		// guessing whether the feature is on.
		if cfg := config.Get(); cfg.CatalogLocalHTTPRoot() != "" {
			RegisterCatalogLocalHttpHandlers(ctx, version)
		} else if cfg.CatalogLocalHTTPEnabled() {
			ctx.LogErrorf("%s is enabled but %s is not a usable absolute directory: the local catalog endpoints are not registered",
				constants.CatalogLocalHTTPEnabledEnvVar, constants.CatalogLocalPathEnvVar)
		}
	}
	if config.Get().IsModuleEnabled(constants.HOST_MODE) {
		registerPackerTemplatesHandlers(ctx, version)
		registerVirtualMachinesHandlers(ctx, version)
	}
	registerConfigHandlers(ctx, version)
	registerUserConfigsHandlers(ctx, version)
	if config.Get().IsOrchestrator() {
		registerOrchestratorHostsHandlers(ctx, version)
		registerOrchestratorMachineCheckHandlers(ctx, version)
		// Self console (definitions + values) — identical paths on hosts,
		// where "self" means the local layer instead.
		registerSettingsHandlers(ctx, version)
		// Privileged console for configuring OTHER nodes.
		registerOrchestratorSettingsHandlers(ctx, version)
	} else if config.Get().IsHost() || config.Get().IsCatalog() {
		// Host running as a service (directly-connected UI) or a catalog node:
		// self console, no privileged routes — only the orchestrator manages
		// other nodes. The settings service starts on every node, so a
		// catalog-only node has a local layer to read and edit too.
		registerSettingsHandlers(ctx, version)
	}
	registerSshHandlers(ctx, version)
	registerPerformanceHandlers(ctx, version)
	if config.Get().IsReverseProxyEnabled() {
		registerReverseProxyHandlers(ctx, version)
	}
	registerEventHandlers(ctx, version)

	return nil
}

// RegisterV2Handlers registers the resource-style v2 API. v1 keeps its exact
// behaviour and stays the default version (see startup/api.go): a v2 route
// lives under /api/v2/..., and Controller.Serve also gives it the bare
// /api/... alias, which is collision-free because v2 only adds paths v1
// never registered.
func RegisterV2Handlers(ctx basecontext.ApiContext) error {
	version := "v2"
	if config.Get().IsModuleEnabled(constants.HOST_MODE) {
		registerVirtualMachineDevicesV2Handlers(ctx, version)
	}
	if config.Get().IsOrchestrator() {
		// Orchestrator mirrors (/v2/orchestrator/...) forward to the host's
		// v2 route and return its answer unchanged.
		registerOrchestratorDevicesV2Handlers(ctx, version)
	}

	return nil
}
