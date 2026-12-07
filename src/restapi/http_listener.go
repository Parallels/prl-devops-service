package restapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/common"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/drain"
	"github.com/Parallels/prl-devops-service/security/tlsprovider"

	_ "github.com/Parallels/prl-devops-service/docs"
	log "github.com/cjlapao/common-go-logger"
	"github.com/cjlapao/common-go/configuration"
	"github.com/cjlapao/common-go/helper/http_helper"
	"github.com/cjlapao/common-go/helper/reflect_helper"
	"github.com/gorilla/handlers"
	"github.com/gorilla/mux"
)

func defaultCORSAllowedHeaders() []string {
	return []string{
		"X-Requested-With",
		"Accept",
		"Authorization",
		"Content-Type",
		"Content-Length",
		"Accept-Encoding",
		"X-CSRF-Token",
		"Origin",
		"Access-Control-Request-Method",
		"Access-Control-Request-Headers",
		"X-Source-Id",
	}
}

func defaultCORSAllowedMethods() []string {
	return []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
}

func splitAndTrimCommaSeparated(value string) []string {
	if value == "" {
		return []string{}
	}

	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		result = append(result, trimmed)
	}

	return result
}

func mergeNormalizedValues(defaults []string, configured string, normalize func(string) string) []string {
	result := make([]string, 0, len(defaults))
	seen := make(map[string]bool)

	appendValue := func(value string) {
		normalized := normalize(strings.TrimSpace(value))
		if normalized == "" || seen[normalized] {
			return
		}

		seen[normalized] = true
		result = append(result, normalized)
	}

	for _, value := range defaults {
		appendValue(value)
	}

	for _, value := range splitAndTrimCommaSeparated(configured) {
		appendValue(value)
	}

	return result
}

func buildCORSHandler(cfg *config.Config, handler http.Handler) http.Handler {
	headers := defaultCORSAllowedHeaders()
	if configuredHeaders := cfg.GetKey(constants.CORS_ALLOWED_HEADERS_ENV_VAR); configuredHeaders != "" {
		if strings.TrimSpace(configuredHeaders) != "*" {
			headers = mergeNormalizedValues(defaultCORSAllowedHeaders(), configuredHeaders, http.CanonicalHeaderKey)
		}
	}

	methods := defaultCORSAllowedMethods()
	if configuredMethods := cfg.GetKey(constants.CORS_ALLOWED_METHODS_ENV_VAR); configuredMethods != "" {
		if strings.TrimSpace(configuredMethods) != "*" {
			methods = mergeNormalizedValues(defaultCORSAllowedMethods(), configuredMethods, strings.ToUpper)
		}
	}

	origins := []string{"*"}
	if configuredOrigins := cfg.GetKey(constants.CORS_ALLOWED_ORIGINS_ENV_VAR); configuredOrigins != "" {
		trimmedOrigins := splitAndTrimCommaSeparated(configuredOrigins)
		if len(trimmedOrigins) > 0 {
			origins = trimmedOrigins
		}
	}

	return handlers.CORS(
		handlers.AllowedOrigins(origins),
		handlers.AllowedHeaders(headers),
		handlers.AllowedMethods(methods),
	)(handler)
}

type HttpControllerMethod string

const (
	GET     HttpControllerMethod = "GET"
	POST    HttpControllerMethod = "POST"
	PUT     HttpControllerMethod = "PUT"
	DELETE  HttpControllerMethod = "DELETE"
	PATCH   HttpControllerMethod = "PATCH"
	OPTIONS HttpControllerMethod = "OPTIONS"
	HEAD    HttpControllerMethod = "HEAD"
)

type HttpVersion struct {
	Version string
	Path    string
	Default bool
}

// HttpListener HttpListener structure
type HttpListener struct {
	ServerName          string
	ServerVersion       string
	Router              *mux.Router
	Logger              *log.LoggerService
	Options             *HttpListenerOptions
	Configuration       *configuration.ConfigurationService
	ControllersHandlers []ControllerHandler
	Controllers         []*Controller
	DefaultAdapters     []Adapter
	Servers             []*http.Server
	Versions            []HttpVersion
	shutdownRequest     chan bool
	shutdownRequested   uint32
	needsRestart        bool
	// certProvider/certHolder back certificate hot reload (task 02/03).
	certProvider tlsprovider.CertificateProvider
	certHolder   *tlsprovider.Holder
	certReloader *tlsprovider.Reloader
	sighupStop   func()
	// Soft restart (task 06): the servers serve through l.served over
	// listener-owned sockets; hooks are wired by startup.
	served          *swappableHandler
	serveHandles    []*serveHandle
	serveDone       chan bool
	softMu          sync.Mutex
	routerRebuilder func(basecontext.ApiContext) (http.Handler, error)
	moduleRefresher func(basecontext.ApiContext) []string
}

// CertHolder exposes the live certificate holder (atomic swap on reload).
// It is nil when TLS is not configured.
func (l *HttpListener) CertHolder() *tlsprovider.Holder {
	return l.certHolder
}

// CertProvider exposes the configured certificate provider for the reload
// triggers; nil when TLS is not configured.
func (l *HttpListener) CertProvider() tlsprovider.CertificateProvider {
	return l.certProvider
}

// CertReloader exposes the certificate reloader (timer + SIGHUP +
// POST /config/tools/reload); nil when TLS is not configured.
func (l *HttpListener) CertReloader() *tlsprovider.Reloader {
	return l.certReloader
}

// ReloadCertificate re-reads the certificate source and swaps the holder
// atomically when a new valid certificate is found. The previous
// certificate keeps serving on any failure.
func (l *HttpListener) ReloadCertificate(ctx basecontext.ApiContext) (bool, error) {
	if l.certReloader == nil {
		return false, fmt.Errorf("TLS is not enabled: no certificate source to reload")
	}
	return l.certReloader.Reload(ctx)
}

// startCertificateProvider builds the provider for the configured source
// (env|file|keychain), loads the first certificate and returns the holder
// the tls.Config reads on every handshake. An error is fatal for the HTTPS
// server only (the caller keeps the HTTP-only fallback) and must be loud:
// it names the source and what to fix.
func (l *HttpListener) startCertificateProvider() (*tlsprovider.Holder, error) {
	cfg := config.Get()
	source := cfg.TlsCertificateSource()

	provider, err := tlsprovider.New(tlsprovider.ProviderConfig{
		Source: source,
		EnvCertificate: func() string {
			if value := cfg.TlsCertificate(); value != "" {
				return value
			}
			return l.Options.TLSCertificate
		},
		EnvPrivateKey: func() string {
			if value := cfg.TlsPrivateKey(); value != "" {
				return value
			}
			return l.Options.TLSPrivateKey
		},
		CertificateFile:  cfg.TlsCertificateFile,
		PrivateKeyFile:   cfg.TlsPrivateKeyFile,
		KeychainPath:     cfg.TlsKeychain,
		KeychainLabel:    cfg.TlsKeychainIdentityLabel,
		KeychainSHA1:     cfg.TlsKeychainIdentitySHA1,
		KeychainIssuerCN: cfg.TlsKeychainIssuerCN,
	})
	if err != nil {
		return nil, err
	}

	cert, info, err := provider.Load(basecontext.NewBaseContext())
	if err != nil {
		return nil, fmt.Errorf("TLS source '%s': %w", source, err)
	}

	if err := tlsprovider.Validate(cert, nil, time.Now(), false); err != nil {
		return nil, fmt.Errorf("TLS source '%s': %w", source, err)
	}

	l.certProvider = provider
	l.certHolder = tlsprovider.NewHolder(cert, info)

	// Timer + change-detection poll (task 03). SIGHUP is wired in
	// http_listener_sighup.go and stops with the listener.
	l.certReloader = tlsprovider.NewReloader(provider, l.certHolder, cfg.TlsCertReloadInterval(),
		cfg.TlsCertificateFile, cfg.TlsPrivateKeyFile)
	l.certReloader.Start()
	if l.sighupStop == nil {
		l.sighupStop = startSighupReloader(l)
	}

	if info.Source != "" {
		l.Logger.Info("TLS certificate loaded from source '%s' (subject=%s, serial=%s, notAfter=%s)",
			info.Source, info.Subject, info.Serial, info.NotAfter.Format(time.RFC3339))
	}

	return l.certHolder, nil
}

var (
	globalHttpListener *HttpListener
	shutdown           chan bool
	Initialized        chan bool = make(chan bool, 1)
	needsRestart       chan bool
)

func Get() *HttpListener {
	return globalHttpListener
}

func GetRestartChannel() chan bool {
	return needsRestart
}

// NewHttpListener  Creates a new controller
func NewHttpListener() *HttpListener {
	needsRestart = make(chan bool, 10)
	shutdown = make(chan bool, 1)

	if globalHttpListener != nil {
		// Signal the previous listener BEFORE detaching it — dereferencing
		// after the nil assignment panicked on every second call in-process
		// (second boot in tests; harmless in production only because boot
		// happens once per process).
		if len(globalHttpListener.Servers) > 0 {
			globalHttpListener.shutdownRequest <- true
		}
		globalHttpListener = nil
	}

	listener := buildListener()

	globalHttpListener = listener
	return globalHttpListener
}

// buildListener constructs a listener without touching the global; shared
// by NewHttpListener and the soft-restart rebuild path.
func buildListener() *HttpListener {
	listener := HttpListener{
		Router:   mux.NewRouter().StrictSlash(true),
		Servers:  make([]*http.Server, 0),
		Versions: make([]HttpVersion, 0),
	}

	listener.Router.NotFoundHandler = NotFoundController()

	// Buffered so a replacement NewHttpListener (or the HTTP /shutdown
	// handler) can signal a listener whose Start() loop is not reading —
	// e.g. a listener only ever constructed in tests — instead of blocking
	// the sender forever.
	listener.shutdownRequest = make(chan bool, 1)
	listener.Logger = common.Logger
	listener.Configuration = configuration.New().RegisterDefaults()

	listener.ControllersHandlers = make([]ControllerHandler, 0)
	listener.Controllers = make([]*Controller, 0)
	listener.DefaultAdapters = make([]Adapter, 0)

	listener.Options = listener.getDefaultConfiguration()

	// Appending the correlationId renewal
	listener.DefaultAdapters = append(listener.DefaultAdapters, RequestIdMiddlewareAdapter())

	return &listener
}

// NewSoftRestartListener builds a throwaway listener for the soft-restart
// router rebuild: controllers register on it, the resulting handler is
// published onto the live servers and this instance is discarded. It must
// not touch globalHttpListener — the running servers belong there.
func NewSoftRestartListener() *HttpListener {
	return buildListener()
}

// UseListenerForRegistration points the controller builder's global at temp
// for the duration of fn, then restores it. Controllers bind their listener
// at NewController() time, so registration must run under the temp global.
func UseListenerForRegistration(temp *HttpListener, fn func()) {
	saved := globalHttpListener
	globalHttpListener = temp
	defer func() {
		globalHttpListener = saved
	}()

	fn()
}

func GetHttpListener() *HttpListener {
	if globalHttpListener != nil {
		return globalHttpListener
	}

	return NewHttpListener()
}

func (l *HttpListener) GetApiPrefix() string {
	if l.Options.ApiPrefix == "" {
		return ""
	}

	return http_helper.JoinUrl(l.Options.ApiPrefix)
}

func (l *HttpListener) AddHealthCheck() *HttpListener {
	l.AddHandler(l.Probe(), http_helper.JoinUrl("health", "probe"), "GET")
	return l
}

// AddBootstrapRoutes registers the homepage and shutdown endpoints. Shared
// by Start() and the soft-restart router rebuild (task 06).
func (l *HttpListener) AddBootstrapRoutes() *HttpListener {
	l.Router.HandleFunc(l.GetApiPrefix()+"/", defaultHomepageController)
	l.Router.HandleFunc(l.GetApiPrefix()+"/shutdown", l.ShutdownHandler)
	return l
}

func (l *HttpListener) AddLogger() *HttpListener {
	l.DefaultAdapters = append(l.DefaultAdapters, LoggerMiddlewareAdapter(l.Options.LogHealthChecks))
	return l
}

func (l *HttpListener) AddJsonContent() *HttpListener {
	l.DefaultAdapters = append(l.DefaultAdapters, JsonContentMiddlewareAdapter())
	return l
}

func (l *HttpListener) AddDefaultHomepage() *HttpListener {
	return l
}

func (l *HttpListener) WithPublicUserRegistration() *HttpListener {
	l.Options.PublicRegistration = true
	return l
}

func (l *HttpListener) WithVersion(version string, path string, isDefault bool) {
	for i, v := range l.Versions {
		if v.Version == version {
			l.Versions[i].Path = path
			l.Versions[i].Default = isDefault
			return
		}
	}

	l.Versions = append(l.Versions, HttpVersion{
		Version: version,
		Path:    path,
		Default: isDefault,
	})
}

func (l *HttpListener) GetFullPathPrefix() string {
	defaultVersionPath := ""
	for _, v := range l.Versions {
		if v.Default {
			defaultVersionPath = v.Path
			break
		}
	}

	if defaultVersionPath == "" && len(l.Versions) > 0 {
		defaultVersionPath = l.Versions[len(l.Versions)-1].Path
	}

	return http_helper.JoinUrl(l.Options.ApiPrefix, defaultVersionPath)
}

func (l *HttpListener) AddHandler(c ControllerHandler, path string, methods ...string) {
	l.ControllersHandlers = append(l.ControllersHandlers, c)
	var subRouter *mux.Router
	if len(methods) > 0 {
		subRouter = l.Router.Methods(methods...).Subrouter()
	} else {
		subRouter = l.Router.Methods("GET").Subrouter()
	}

	adapters := make([]Adapter, 0)
	adapters = append(adapters, l.DefaultAdapters...)

	if l.GetApiPrefix() != "" && !strings.HasPrefix(path, l.Options.ApiPrefix) {
		path = http_helper.JoinUrl(l.GetApiPrefix(), path)
	}
	subRouter.HandleFunc(path, Adapt(
		http.HandlerFunc(c),
		adapters...).ServeHTTP)
}

func (l *HttpListener) AddAuthorizedHandler(c ControllerHandler, path string, methods ...string) {
	l.AddAuthorizedHandlerWithRolesAndClaims(
		c,
		path,
		[]string{},
		[]string{},
		ComparisonOperationAnd,
		ComparisonOperationAnd,
		methods...)
}

func (l *HttpListener) AddAuthorizedHandlerWithRoles(c ControllerHandler, path string, roles []string, methods ...string) {
	l.AddAuthorizedHandlerWithRolesAndClaims(
		c,
		path,
		roles,
		[]string{},
		ComparisonOperationAnd,
		ComparisonOperationAnd,
		methods...)
}

func (l *HttpListener) AddAuthorizedHandlerWithClaims(c ControllerHandler, path string, claims []string, methods ...string) {
	l.AddAuthorizedHandlerWithRolesAndClaims(
		c,
		path,
		[]string{},
		claims,
		ComparisonOperationAnd,
		ComparisonOperationAnd,
		methods...)
}

// AddAuthorizedHandlerWithExtraAdapters is like AddAuthorizedHandlerWithRolesAndClaims but
// inserts extraAdapters into the chain just before EndAuthorizationMiddlewareAdapter.
// Use this to add per-endpoint auth extensions (e.g. enrollment-token support).
func (l *HttpListener) AddAuthorizedHandlerWithExtraAdapters(
	c ControllerHandler,
	path string,
	roles []string,
	claims []string,
	roleComparisonOperation ComparisonOperation,
	claimComparisonOperation ComparisonOperation,
	extraAdapters []Adapter,
	methods ...string) {
	l.ControllersHandlers = append(l.ControllersHandlers, c)
	var subRouter *mux.Router
	if len(methods) > 0 {
		subRouter = l.Router.Methods(methods...).Subrouter()
	} else {
		subRouter = l.Router.Methods("GET").Subrouter()
	}
	adapters := make([]Adapter, 0)
	adapters = append(adapters, l.DefaultAdapters...)
	adapters = append(adapters,
		AddAuthorizationContextMiddlewareAdapter(),
		TokenAuthorizationMiddlewareAdapter(roles, claims, roleComparisonOperation, claimComparisonOperation),
		ApiKeyAuthorizationMiddlewareAdapter(roles, claims, roleComparisonOperation, claimComparisonOperation),
		XClaimsMiddlewareAdapter())
	adapters = append(adapters, extraAdapters...)
	adapters = append(adapters, EndAuthorizationMiddlewareAdapter())

	if l.GetApiPrefix() != "" && !strings.HasPrefix(path, l.Options.ApiPrefix) {
		path = http_helper.JoinUrl(l.GetApiPrefix(), path)
	}

	subRouter.HandleFunc(path,
		Adapt(
			http.HandlerFunc(c),
			adapters...).ServeHTTP)
}

func (l *HttpListener) AddAuthorizedHandlerWithRolesAndClaims(
	c ControllerHandler,
	path string,
	roles []string,
	claims []string,
	roleComparisonOperation ComparisonOperation,
	claimComparisonOperation ComparisonOperation,
	methods ...string) {
	l.ControllersHandlers = append(l.ControllersHandlers, c)
	var subRouter *mux.Router
	if len(methods) > 0 {
		subRouter = l.Router.Methods(methods...).Subrouter()
	} else {
		subRouter = l.Router.Methods("GET").Subrouter()
	}
	adapters := make([]Adapter, 0)
	adapters = append(adapters, l.DefaultAdapters...)
	adapters = append(adapters,
		AddAuthorizationContextMiddlewareAdapter(),
		TokenAuthorizationMiddlewareAdapter(roles, claims, roleComparisonOperation, claimComparisonOperation),
		ApiKeyAuthorizationMiddlewareAdapter(roles, claims, roleComparisonOperation, claimComparisonOperation),
		XClaimsMiddlewareAdapter(),
		EndAuthorizationMiddlewareAdapter())

	if l.GetApiPrefix() != "" && !strings.HasPrefix(path, l.Options.ApiPrefix) {
		path = http_helper.JoinUrl(l.Options.ApiPrefix, path)
	}

	subRouter.HandleFunc(path,
		Adapt(
			http.HandlerFunc(c),
			adapters...).ServeHTTP)
}

func (l *HttpListener) Start(serviceName string, serviceVersion string) {
	l.ServerName = serviceName
	l.ServerVersion = serviceVersion

	// Task 05: the config-file poller lives with the service lifecycle
	// (stopped on shutdown below); explicit reloads work even when its
	// timer is disabled via CONFIG_RELOAD_INTERVAL_SECONDS=0.
	config.StartFileReloader()

	cfg := config.Get()

	l.Logger.Notice("Starting %v Go Rest API %v", serviceName, serviceVersion)

	// Buffered: every serve goroutine gets exactly one token (boot handles
	// plus any added by a soft restart); Start() consumes one at shutdown.
	done := make(chan bool, 4)
	l.serveDone = done

	l.AddBootstrapRoutes()

	// Register routes before either listener starts, including in HTTPS-only mode.
	for _, controller := range l.Controllers {
		_ = controller.Serve()
	}

	// The servers serve through the swappable handler (task 06): a soft
	// restart publishes a new router here without touching the sockets.
	l.ensureServed()
	l.publishHandler(l.RouterHandler(cfg))

	// =====================================================
	// HTTPS/TLS SERVER SETUP (Start first)
	// =====================================================
	tlsStarted := false
	if l.Options.EnableTLS {
		holder, err := l.startCertificateProvider()
		if err == nil && holder != nil {
			if bindErr := l.startServeHandle("https", l.Options.TLSPort, l.tlsServerConfig()); bindErr != nil {
				l.Logger.Error("Failed to bind the HTTPS server on port %s: %v", l.Options.TLSPort, bindErr.Error())
			} else {
				l.Logger.Info("Api listening on https://::" + l.Options.TLSPort + l.GetApiPrefix())
				l.Logger.Success("✓ HTTPS server started successfully")
			}
			tlsStarted = true
		} else {
			failure := "no certificate loaded"
			if err != nil {
				failure = err.Error()
			}
			l.Logger.Error("Failed to start HTTPS server: %v", failure)
			l.Logger.Warn("Falling back to HTTP-only mode")
		}
	}

	// =====================================================
	// HTTP SERVER SETUP (Conditionally start)
	// =====================================================
	// Check if HTTP should be disabled when TLS is enabled
	if l.Options.DisableHttpWhenTls && tlsStarted {
		l.Logger.Info("HTTP server disabled (DISABLE_HTTP_WHEN_TLS=true and TLS is active)")
		l.Logger.Warn("All HTTP requests will fail. Ensure clients use HTTPS://::" + l.Options.TLSPort)
	} else {
		l.Logger.Info("Api listening on http://::" + l.Options.HttpPort + l.GetApiPrefix())

		if tlsStarted && !l.Options.DisableHttpWhenTls {
			l.Logger.Warn("⚠ HTTP server running alongside HTTPS. Consider setting DISABLE_HTTP_WHEN_TLS=true for production")
		} else if !tlsStarted {
			l.Logger.Info("Running in HTTP-only mode (TLS not configured)")
		}

		if bindErr := l.startServeHandle("http", l.Options.HttpPort, nil); bindErr != nil {
			l.Logger.Error("Failed to bind the HTTP server on port %s: %v", l.Options.HttpPort, bindErr.Error())
		} else {
			l.Logger.Success("✓ HTTP server started successfully")
		}
	}

	Initialized <- true
	l.WaitAndShutdown()

	// Stop the certificate poll timer and the SIGHUP subscription so no
	// goroutine outlives the listener (task 03: goroutine-leak free).
	if l.certReloader != nil {
		l.certReloader.Stop()
	}
	if l.sighupStop != nil {
		l.sighupStop()
	}
	config.StopFileReloader()

	<-done

	l.Logger.Info("Server shut down successfully...")
	shutdown <- true
	if !l.needsRestart {
		needsRestart <- false
	}
}

func (l *HttpListener) WaitAndShutdown() {
	irqSign := make(chan os.Signal, 1)
	signal.Notify(irqSign, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-irqSign:
		l.Logger.Info("Server shutdown requested (signal: %v)", sig.String())
		// SIGTERM is the upgrade entry point (task 07): entering drain mode
		// flips the probe to DRAINING so the load balancer and the
		// orchestrator stop admitting work before the socket goes down. If
		// drain was already begun through the endpoint, this is the planned
		// replacement — give running jobs their grace window first.
		alreadyDraining := drain.Begin("signal")
		l.waitForDrainedJobs(alreadyDraining)
	case sig := <-l.shutdownRequest:
		l.Logger.Info("Server shutdown requested (/shutdown: %v)", fmt.Sprintf("%v", sig))
	}

	l.Logger.Info("Stopping the server...")

	// Create shutdown context with 10 second timeout
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Create shutdown context with 10 second timeout
	for _, s := range l.Servers {
		err := s.Shutdown(ctx)
		if err != nil {
			l.Logger.Error("Shutdown request error: %v", err.Error())
		}
	}

	// Sockets are listener-owned (task 06): perform the real close once the
	// servers are drained — keepAliveListener.Close is a no-op by design.
	l.releaseServeHandles()
}

// waitForDrainedJobs is the upgrade grace period (task 07): when SIGTERM
// arrives while the node was already drained (the endpoint-driven upgrade
// flow), running jobs get up to DRAIN_TIMEOUT to finish before the servers
// close. A fresh SIGTERM (never drained) shuts down as before — ordinary
// stops must not grow a five-minute tail.
func (l *HttpListener) waitForDrainedJobs(extendGrace bool) {
	if !extendGrace {
		return
	}

	timeout := drain.EffectiveTimeout(config.Get().DrainTimeout())
	if timeout <= 0 {
		return
	}

	deadline := time.Now().Add(timeout)
	for {
		running := drain.RunningJobs()
		if running == 0 {
			return
		}
		if time.Now().After(deadline) {
			l.Logger.Warn("Drain timeout reached with %d job(s) still running; continuing shutdown", running)
			return
		}
		l.Logger.Info("Draining: %d job(s) still running, waiting (DRAIN_TIMEOUT %s)", running, timeout.String())
		time.Sleep(time.Second)
	}
}

func (l *HttpListener) Restart() {
	l.needsRestart = true
	l.Logger.Info("Restarting the server...")
	pid := os.Getpid()
	p, err := os.FindProcess(pid)
	if err != nil {
		l.Logger.Error("Error finding process: %v", err.Error())
	}
	err = p.Signal(syscall.SIGTERM)
	if err != nil {
		l.Logger.Error("Error sending signal: %v", err.Error())
	}

	<-shutdown
	globalHttpListener = nil
	needsRestart <- true
	l.Logger.Info("Server restarted successfully...")
}

// region Private Methods
func (l *HttpListener) getDefaultConfiguration() *HttpListenerOptions {
	// Task 06: read through the config package (single source of truth) —
	// a soft restart must see current values, not the ones cached when the
	// common-go ConfigurationService was created.
	cfg := config.Get()

	options := HttpListenerOptions{
		HttpPort:        cfg.ApiPort(),
		EnableTLS:       cfg.TlsEnabled(),
		TLSPort:         cfg.TlsPort(),
		TLSCertificate:  cfg.TlsCertificate(),
		TLSPrivateKey:   cfg.TlsPrivateKey(),
		LogHealthChecks: false,
	}

	if reflect_helper.IsNilOrEmpty(options.HttpPort) {
		options.HttpPort = "5000"
	}

	if reflect_helper.IsNilOrEmpty(options.TLSPort) {
		options.TLSPort = "5001"
	}

	if reflect_helper.IsNilOrEmpty(options.DatabaseName) {
		options.DatabaseName = "users"
	}

	apiPrefix := http_helper.JoinUrl(cfg.ApiPrefix())

	options.ApiPrefix = apiPrefix

	l.Options = &options

	return l.Options
}

func defaultHomepageController(w http.ResponseWriter, r *http.Request) {
	response := DefaultHomepage{
		Timestamp: fmt.Sprint(time.Now().Format(time.RFC850)),
	}

	_ = json.NewEncoder(w).Encode(response)
}

func (l *HttpListener) AddSwagger() *HttpListener {
	l.Logger.Info("Adding Swagger support")

	l.Router.HandleFunc("/swagger", SwaggerHandler(
		SwaggerDeepLinking(true),
		SwaggerDocExpansion("none"),
		SwaggerPersistAuthorization(true),
		SwaggerDomID("swagger-ui"),
	))

	l.Router.HandleFunc("/swagger/{.*}", SwaggerHandler(
		SwaggerDeepLinking(true),
		SwaggerDocExpansion("none"),
		SwaggerPersistAuthorization(true),
		SwaggerDomID("swagger-ui"),
	))

	return l
}

// endregion
