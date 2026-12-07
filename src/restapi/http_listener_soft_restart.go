package restapi

// Soft restart (task 06, Tier 2 of the live-reload feature).
//
// The two http.Servers started by Start() serve through a swappable handler
// over listeners the listener itself owns (Serve(lis), never
// ListenAndServe): Tier 2 changes — API_PREFIX, CORS, module set, TLS
// enablement, ports — take effect by building a fresh router + module
// services, publishing the new handler atomically, and draining only the
// handles whose port actually changed shape. A client mid-request never
// sees a refused connection: rebinds listen on the new port before the old
// one is drained, and reused ports are never touched at all.
//
// The router rebuild and module refresh are injected hooks (SetSoftRestart-
// Hooks, wired by startup): restapi cannot import controllers/startup
// (cycle), and tests drive SoftRestart with fakes.

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
)

// configView is the slice of config the soft restart consults — an
// interface so tests can drive port/TLS decisions without the world.
type configView interface {
	ApiPort() string
	TlsPort() string
	TlsEnabled() bool
	ShouldDisableHttpWhenTls() bool
}

// swappableHandler is the stable http.Handler the servers reference; a
// soft restart stores a new handler and every subsequent request lands on
// it. Requests already in flight keep running on the handler they started
// with (http.Server does not re-read Handler mid-request either).
type swappableHandler struct {
	current atomic.Pointer[http.Handler]
}

func (h *swappableHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if handler := h.current.Load(); handler != nil {
		(*handler).ServeHTTP(w, r)
		return
	}
	http.Error(w, "service starting", http.StatusServiceUnavailable)
}

// keepAliveListener owns the socket the servers run on. The keep-alive
// guarantee comes from the soft restart NEVER shutting down a reused handle
// (the port is only drained when it changes shape or at final exit); this
// wrapper exists so a close is always explicit, exactly once, and safe to
// call twice. Close must unblock Accept (net/http's Shutdown waits for the
// Serve loops to return, which requires the listener close to complete), so
// it delegates to Release rather than being a no-op.
type keepAliveListener struct {
	net.Listener
	released atomic.Bool
}

func (l *keepAliveListener) Close() error {
	return l.Release()
}

func (l *keepAliveListener) Release() error {
	if l.released.CompareAndSwap(false, true) {
		return l.Listener.Close()
	}

	return nil
}

// serveHandle pairs a server with the listener it owns.
type serveHandle struct {
	server   *http.Server
	listener *keepAliveListener
	kind     string // "http" | "https"
	port     string
}

// SoftRestartOutcome describes what a soft restart changed.
type SoftRestartOutcome struct {
	Swapped          bool
	PortsRebound     []string
	ModulesRestarted []string
}

// SetSoftRestartHooks wires the router rebuild (returns a CORS-wrapped
// handler built from the current module set) and the module refresh
// (idempotently starts/stops module services, returns the modules touched).
func (l *HttpListener) SetSoftRestartHooks(
	rebuilder func(basecontext.ApiContext) (http.Handler, error),
	refresher func(basecontext.ApiContext) []string,
) {
	l.softMu.Lock()
	defer l.softMu.Unlock()
	l.routerRebuilder = rebuilder
	l.moduleRefresher = refresher
}

// SoftRestart applies Tier 2 changes without closing the port. Any error
// before the swap leaves the previous router serving.
func (l *HttpListener) SoftRestart(ctx basecontext.ApiContext) (*SoftRestartOutcome, error) {
	l.softMu.Lock()
	defer l.softMu.Unlock()

	if l.routerRebuilder == nil {
		return nil, fmt.Errorf("soft restart is not wired (startup did not register a router rebuilder)")
	}
	if l.served == nil {
		return nil, fmt.Errorf("the listener is not serving yet; nothing to restart")
	}

	// 1. Build the new router first: a failure here is the veto point and
	//    the old handler keeps serving untouched.
	newHandler, err := l.routerRebuilder(ctx)
	if err != nil {
		return nil, fmt.Errorf("soft restart aborted, previous configuration keeps serving: %w", err)
	}

	cfg := config.Get()
	outcome := &SoftRestartOutcome{}

	// Enabling TLS via config: the holder must exist before the HTTPS port
	// is planned. A failure here is not fatal — HTTPS stays down, logged.
	if cfg.TlsEnabled() && l.certHolder == nil {
		if _, certErr := l.startCertificateProvider(); certErr != nil {
			l.Logger.Error("soft restart: enabling TLS failed, HTTPS will not serve: %v", certErr.Error())
		}
	}

	// 2. Bring new ports up BEFORE anything old is drained, so a changed
	//    port is never refused (listen-then-retire, never retire-then-listen).
	added, stale, prepareErr := l.planPortRebinds(cfg)
	if prepareErr != nil {
		return nil, fmt.Errorf("soft restart aborted, previous configuration keeps serving: %w", prepareErr)
	}
	for _, pending := range added {
		if err := l.startServeHandle(pending.kind, pending.port, pending.tlsConfig); err != nil {
			// Roll back handles started during this restart; the untouched
			// originals plus the still-published old handler keep serving.
			l.rollbackAddedHandles(added)
			return nil, fmt.Errorf("soft restart aborted binding :%s, previous configuration keeps serving: %w", pending.port, err)
		}
		outcome.PortsRebound = append(outcome.PortsRebound, pending.kind+":"+pending.port)
	}

	// 3. Module services move first (new ones up before routes expose them).
	if l.moduleRefresher != nil {
		outcome.ModulesRestarted = l.moduleRefresher(ctx)
	}

	// 4. The swap: one atomic store publishes the new router.
	l.served.current.Store(&newHandler)
	outcome.Swapped = true

	// 5. Drain what is gone: ports that changed shape (not reused ones).
	for _, handle := range stale {
		l.retireHandle(handle)
	}

	l.refreshOptions(cfg)

	return outcome, nil
}

type pendingHandle struct {
	kind      string
	port      string
	tlsConfig *tls.Config
}

// planPortRebinds diffs the desired server set (from config) against the
// live handles: reused ports stay untouched, new ports are started first,
// vanished ports are drained after the swap.
func (l *HttpListener) planPortRebinds(cfg configView) (added []pendingHandle, stale []*serveHandle, err error) {
	wantHttp := cfg.ApiPort()
	httpDisabled := cfg.ShouldDisableHttpWhenTls() && l.tlsServing()
	wantTls := ""
	if cfg.TlsEnabled() && l.certHolder != nil {
		wantTls = cfg.TlsPort()
	}

	live := map[string]*serveHandle{}
	for _, handle := range l.serveHandles {
		live[handle.kind+":"+handle.port] = handle
	}

	desired := map[string]bool{}
	if !httpDisabled && wantHttp != "" {
		desired["http:"+wantHttp] = true
		if _, found := live["http:"+wantHttp]; !found {
			added = append(added, pendingHandle{kind: "http", port: wantHttp})
		}
	}
	if wantTls != "" {
		desired["https:"+wantTls] = true
		if _, found := live["https:"+wantTls]; !found {
			added = append(added, pendingHandle{kind: "https", port: wantTls, tlsConfig: l.tlsServerConfig()})
		}
	}

	for key, handle := range live {
		if !desired[key] {
			stale = append(stale, handle)
		}
	}

	return added, stale, nil
}

func (l *HttpListener) startServeHandle(kind, port string, tlsConfig *tls.Config) error {
	address := ":" + port
	networkListener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	handleListener := &keepAliveListener{Listener: networkListener}

	var handler http.Handler = l.served
	server := &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: time.Duration(30) * time.Second,
		ReadTimeout:       time.Duration(5) * time.Hour,
		WriteTimeout:      time.Duration(5) * time.Hour,
		IdleTimeout:       time.Duration(60) * time.Second,
	}
	if kind == "https" {
		if tlsConfig == nil {
			networkListener.Close()
			return fmt.Errorf("no TLS configuration available for the HTTPS server")
		}
		server.TLSConfig = tlsConfig.Clone()
	}

	handle := &serveHandle{server: server, listener: handleListener, kind: kind, port: port}
	l.serveHandles = append(l.serveHandles, handle)
	l.Servers = append(l.Servers, server)

	go func() {
		var serveErr error
		if kind == "https" {
			serveErr = server.ServeTLS(handleListener, "", "")
		} else {
			serveErr = server.Serve(handleListener)
		}
		if serveErr != nil {
			l.Logger.Error("There was an error shutting down the %s server: %v", kind, serveErr.Error())
		}
		l.notifyServedDone()
	}()

	return nil
}

// retireHandle drains in-flight requests then releases the socket.
func (l *HttpListener) retireHandle(handle *serveHandle) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := handle.server.Shutdown(ctx); err != nil {
		l.Logger.Error("Shutdown request error during soft restart: %v", err.Error())
	}
	_ = handle.listener.Release()

	l.Servers = removeServer(l.Servers, handle.server)
	l.serveHandles = removeServeHandle(l.serveHandles, handle)
}

func (l *HttpListener) rollbackAddedHandles(added []pendingHandle) {
	// Only handles actually appended (startServeHandle succeeded) are in
	// serveHandles; walk from the tail and drop that many entries.
	for i := 0; i < len(l.serveHandles); i++ {
		handle := l.serveHandles[i]
		for _, pending := range added {
			if handle.kind == pending.kind && handle.port == pending.port {
				_ = handle.listener.Release()
				l.Servers = removeServer(l.Servers, handle.server)
				l.serveHandles = append(l.serveHandles[:i], l.serveHandles[i+1:]...)
				i--
				break
			}
		}
	}
}

// releaseServeHandles performs the real socket close for every handle —
// the final-exit counterpart to keepAliveListener's no-op Close.
func (l *HttpListener) releaseServeHandles() {
	for _, handle := range l.serveHandles {
		_ = handle.listener.Release()
	}
}

func removeServer(servers []*http.Server, target *http.Server) []*http.Server {
	filtered := servers[:0]
	for _, server := range servers {
		if server != target {
			filtered = append(filtered, server)
		}
	}

	return filtered
}

func removeServeHandle(handles []*serveHandle, target *serveHandle) []*serveHandle {
	filtered := handles[:0]
	for _, handle := range handles {
		if handle != target {
			filtered = append(filtered, handle)
		}
	}

	return filtered
}

// --- listener plumbing used by Start() and SoftRestart() -------------------

// tlsServing reports whether an HTTPS server is expected to be up (holder
// loaded); Start() and SoftRestart() share this view.
func (l *HttpListener) tlsServing() bool {
	return l.certHolder != nil
}

// tlsServerConfig builds the tls.Config for an HTTPS server. GetCertificate
// reads the holder on every handshake, so certificate hot reload (task 03)
// works without touching the server.
func (l *HttpListener) tlsServerConfig() *tls.Config {
	if l.certHolder == nil {
		return nil
	}

	// Server side only (assigned to http.Server.TLSConfig). InsecureSkipVerify is a client-side
	// option that crypto/tls ignores on a server, and no ClientAuth is requested, so no peer
	// verification happens either way; it used to be set here and only triggered CodeQL's
	// go/disabled-certificate-check.
	return &tls.Config{
		GetCertificate: l.certHolder.GetCertificate,
		MinVersion:     tls.VersionTLS12,
	}
}

// publishHandler installs the initial (or replacement) served handler.
func (l *HttpListener) publishHandler(handler http.Handler) {
	if l.served == nil {
		l.served = &swappableHandler{}
	}
	l.served.current.Store(&handler)
}

// RouterHandler wraps the router with CORS when enabled — the same decision
// Start() makes, re-evaluated per soft restart. Exported for the startup
// rebuilder.
func (l *HttpListener) RouterHandler(cfg *config.Config) http.Handler {
	if cfg.IsCorsEnabled() {
		return buildCORSHandler(cfg, l.Router)
	}

	return l.Router
}

// ensureServed creates the swappable handler shell before servers start so
// they can reference it from construction.
func (l *HttpListener) ensureServed() {
	if l.served == nil {
		l.served = &swappableHandler{}
	}
}

// notifyServedDone mirrors Start()'s done-channel protocol for handles
// created after boot; never blocks (the process-exit consumer only takes
// one token).
func (l *HttpListener) notifyServedDone() {
	done := l.serveDone
	if done == nil {
		return
	}
	select {
	case done <- true:
	default:
	}
}

// refreshOptions keeps Options aligned with the config after a soft
// restart (they are what InitApi originally wrote).
func (l *HttpListener) refreshOptions(cfg configView) {
	l.Options.HttpPort = cfg.ApiPort()
	l.Options.TLSPort = cfg.TlsPort()
	l.Options.EnableTLS = cfg.TlsEnabled()
	l.Options.DisableHttpWhenTls = cfg.ShouldDisableHttpWhenTls()
}
