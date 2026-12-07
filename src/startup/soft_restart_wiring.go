package startup

// Soft-restart wiring (task 06). restapi owns the mechanics (swappable
// handler, keep-alive sockets, drain) but cannot import controllers or the
// module services (cycle), so startup injects the two hooks here: rebuild
// the router from the current module set, and start/stop the module
// services whose membership changed.

import (
	"net/http"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/controllers"
	"github.com/Parallels/prl-devops-service/orchestrator"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/Parallels/prl-devops-service/reverse_proxy"
)

// wireSoftRestart attaches the rebuild/refresh hooks to a listener. Called
// from InitApi after the first registration pass.
func wireSoftRestart(ctx basecontext.ApiContext, listener *restapi.HttpListener) {
	listener.SetSoftRestartHooks(
		func(rebuildCtx basecontext.ApiContext) (http.Handler, error) {
			return rebuildRouterHandler(rebuildCtx)
		},
		func(refreshCtx basecontext.ApiContext) []string {
			return refreshModuleServices(refreshCtx)
		},
	)

	rememberModules()
}

// rebuildRouterHandler registers every route of the current module set on a
// throwaway listener and returns its CORS-wrapped handler. A registration
// failure is returned, never swallowed: SoftRestart treats it as the veto
// and keeps the previous router serving.
func rebuildRouterHandler(ctx basecontext.ApiContext) (http.Handler, error) {
	cfg := config.Get()

	temp := restapi.NewSoftRestartListener()
	temp.Options.ApiPrefix = cfg.ApiPrefix()

	var registerErr error
	restapi.UseListenerForRegistration(temp, func() {
		temp.WithVersion("Version 1", "v1", true)
		temp.WithVersion("Version 2", "v2", false)
		temp.AddSwagger()
		temp.AddJsonContent().AddLogger().AddHealthCheck()
		temp.AddBootstrapRoutes()
		temp.WithPublicUserRegistration()

		if err := controllers.RegisterV1Handlers(ctx); err != nil {
			registerErr = err
			return
		}
		if err := controllers.RegisterV2Handlers(ctx); err != nil {
			registerErr = err
			return
		}
		for _, controller := range temp.Controllers {
			if err := controller.Serve(); err != nil {
				registerErr = err
				return
			}
		}
	})
	if registerErr != nil {
		return nil, registerErr
	}

	return temp.RouterHandler(cfg), nil
}

// moduleSnapshot is the module set the services were last aligned to; the
// diff against it decides what a soft restart starts and stops.
var moduleSnapshot = map[string]bool{}

func rememberModules() {
	moduleSnapshot = enabledModuleSet(config.Get())
}

func enabledModuleSet(cfg *config.Config) map[string]bool {
	set := map[string]bool{}
	for _, module := range cfg.GetEnabledModules() {
		set[module] = true
	}

	return set
}

// refreshModuleServices starts module background services that were enabled
// and stops the ones that were disabled, returning the module names it
// touched. Services are idempotent on Start/Stop (guards inside), so a
// double call is a no-op rather than a second goroutine herd.
func refreshModuleServices(ctx basecontext.ApiContext) []string {
	cfg := config.Get()
	current := enabledModuleSet(cfg)
	restarted := []string{}

	// Orchestrator background service.
	if current[constants.ORCHESTRATOR_MODE] && !moduleSnapshot[constants.ORCHESTRATOR_MODE] {
		service := orchestrator.NewOrchestratorService(ctx)
		go service.Start(false)
		restarted = append(restarted, constants.ORCHESTRATOR_MODE)
	}
	if !current[constants.ORCHESTRATOR_MODE] && moduleSnapshot[constants.ORCHESTRATOR_MODE] {
		orchestrator.NewOrchestratorService(ctx).Stop()
		restarted = append(restarted, constants.ORCHESTRATOR_MODE)
	}

	// Reverse proxy front service.
	if current[constants.REVERSE_PROXY_MODE] && !moduleSnapshot[constants.REVERSE_PROXY_MODE] {
		service := reverse_proxy.New(ctx)
		go func() {
			if err := service.Start(); err != nil {
				ctx.LogErrorf("Error starting reverse proxy service: %v", err)
			}
		}()
		restarted = append(restarted, constants.REVERSE_PROXY_MODE)
	}
	if !current[constants.REVERSE_PROXY_MODE] && moduleSnapshot[constants.REVERSE_PROXY_MODE] {
		if err := reverse_proxy.Get(ctx).Stop(); err != nil {
			ctx.LogErrorf("Error stopping reverse proxy service: %v", err)
		}
		restarted = append(restarted, constants.REVERSE_PROXY_MODE)
	}

	moduleSnapshot = current

	return restarted
}
