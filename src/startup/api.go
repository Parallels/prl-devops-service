package startup

import (
	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/common"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/controllers"
	"github.com/Parallels/prl-devops-service/restapi"
)

var listener *restapi.HttpListener

func InitApi() *restapi.HttpListener {
	ctx := basecontext.NewRootBaseContext()
	listener = restapi.GetHttpListener()
	cfg := config.Get()
	listener.Options.ApiPrefix = cfg.ApiPrefix()
	listener.Options.HttpPort = cfg.ApiPort()
	listener.WithVersion("Version 1", "v1", true)
	// v1 stays the default version: Controller.Serve registers v1 handlers under
	// the bare prefix too, so only /api/v2/... is added by this version.
	listener.WithVersion("Version 2", "v2", false)

	if cfg.TlsEnabled() {
		// Startup validation: unknown sources and keychain on a non-darwin
		// host fail here with an explicit message, never at first handshake
		// and never as a silent fallback.
		if valid, msg := cfg.ValidateTlsConfiguration(); !valid {
			common.Logger.Error("TLS configuration invalid: %s. HTTPS server will not start (HTTP-only mode)", msg)
		} else {
			listener.Options.EnableTLS = true
			listener.Options.TLSCertificate = cfg.TlsCertificate()
			listener.Options.TLSPrivateKey = cfg.TlsPrivateKey()
			listener.Options.TLSPort = cfg.TlsPort()

			// Check if HTTP should be disabled when TLS is enabled
			listener.Options.DisableHttpWhenTls = cfg.ShouldDisableHttpWhenTls()

			if listener.Options.DisableHttpWhenTls {
				common.Logger.Info("HTTPS-only mode enabled: HTTP traffic will be rejected")
			}
		}
	}

	listener.AddSwagger()
	listener.AddJsonContent().AddLogger().AddHealthCheck()
	listener.WithPublicUserRegistration()
	_ = controllers.RegisterV1Handlers(ctx)
	_ = controllers.RegisterV2Handlers(ctx)

	// Task 06: soft-restart hooks (router rebuild + module refresh), with
	// the module baseline remembered for the first diff.
	wireSoftRestart(ctx, listener)

	return listener
}

func ResetApi() {
	listener.WaitAndShutdown()
}
