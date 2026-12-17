// Package pdenv boots the real Parallels Desktop host service
// (serviceprovider/parallelsdesktop) on top of the fake prlctl CLI, so the
// service can be tested end to end against a CLI that behaves like the real
// one: argv in, JSON out, exit codes, and a monitor-events stream.
//
// Unlike the unit tests in the service package, nothing here is mocked at the
// Go level. helpers.Command, processlauncher, the event tailer, the debounce
// worker and the IP worker all run for real; only prlctl and prlsrvctl are
// substituted, by prepending a sandbox directory to PATH (see fakeprlctl).
//
// # Booting one service per test
//
// ParallelsService is a process-wide singleton whose New() spawns background
// goroutines and one `prlctl monitor-events` child per account. Boot therefore
// stops the previous instance before creating the next one, and tests must not
// run in parallel: PATH, USER and the singleton are process-global.
package pdenv

import (
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/controllers"
	"github.com/Parallels/prl-devops-service/data"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/restapi"
	bruteforceguard "github.com/Parallels/prl-devops-service/security/brute_force_guard"
	"github.com/Parallels/prl-devops-service/security/jwt"
	"github.com/Parallels/prl-devops-service/security/password"
	"github.com/Parallels/prl-devops-service/serviceprovider"
	eventemitter "github.com/Parallels/prl-devops-service/serviceprovider/eventEmitter"
	"github.com/Parallels/prl-devops-service/serviceprovider/interfaces"
	"github.com/Parallels/prl-devops-service/serviceprovider/parallelsdesktop"
	"github.com/Parallels/prl-devops-service/serviceprovider/system"
	"github.com/Parallels/prl-devops-service/startup/seeds"

	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/gorilla/mux"
)

// Credentials for the seeded admin account, matching integration_test so the
// two suites can share fixtures and login helpers.
const (
	AdminEmail     = "root@localhost"
	AdminPassword  = "RootPass1!Admin"
	testHMACSecret = "pdenv-test-hmac-secret-long-enough-32chars"

	// ghostUser names an account that exists on no machine, for boots that
	// need the service to find no Parallels user at all.
	ghostUser = "pdenv-no-such-user"
)

// live is the service started by the most recent Boot. ParallelsService is a
// process singleton with background goroutines and PTY children, and the
// package gives no way to reach the previous instance, so pdenv tracks it.
var live *parallelsdesktop.ParallelsService

// Env is one booted host service wired to one fake CLI installation.
type Env struct {
	t *testing.T

	Ctx      basecontext.ApiContext
	Service  *parallelsdesktop.ParallelsService
	System   *system.SystemService
	Provider *serviceprovider.ServiceProvider
	DB       *data.JsonDatabase

	// Server is non-nil only when Boot was given WithAPI.
	Server *httptest.Server

	// listener is the v1 router, kept for route assertions and diagnostics.
	listener *restapi.HttpListener

	// Dir is the sandbox holding the shims; State/Calls/Events are the files
	// the fake reads and appends to.
	Dir        string
	StatePath  string
	CallsPath  string
	EventsPath string

	// Login is the OS account the service believes it is running as.
	Login string
	// Root reports whether the service was booted pretending to be root.
	Root bool

	// token caches the admin JWT for this boot.
	token       string
	dirsToClean []string
}

type settings struct {
	modules      []string
	state        *fakeprlctl.State
	api          bool
	logs         bool
	root         bool
	listeners    bool
	cacheRefresh bool
	cli          bool
	noUsers      bool
	extraEnv     map[string]string
	login        string
}

// Option tunes a boot. Options are applied in order.
type Option func(*settings)

// WithModules overrides ENABLED_MODULES. The default is host+api, which is
// what makes ParallelsService.New start its workers at all.
func WithModules(modules ...string) Option {
	return func(s *settings) { s.modules = modules }
}

// WithState seeds the fake with a specific inventory instead of the default.
func WithState(state *fakeprlctl.State) Option {
	return func(s *settings) { s.state = state }
}

// WithAPI also serves the v1 REST API (and therefore the /ws endpoints) over
// an httptest server.
func WithAPI() Option {
	return func(s *settings) { s.api = true }
}

// WithLogs keeps the service's own log output on. It is off by default
// because the fake makes the service very chatty.
func WithLogs() Option {
	return func(s *settings) { s.logs = true }
}

// AsRoot makes the service believe it runs as root, which switches on the
// sudo -u <account> path and the per-account fan-out. It is a test-time
// reassignment of helpers.GetCurrentSystemUser, not a real privilege change.
func AsRoot() Option {
	return func(s *settings) { s.root = true }
}

// WithoutBackgroundWorkers stops the event tailer and the debounce worker.
// Use it for tests that assert on exact call counts, where a background
// `prlctl list` would otherwise race with the assertion.
func WithoutBackgroundWorkers() Option {
	return func(s *settings) { s.listeners = false }
}

// WithCacheRefresh enables the periodic cache refresh (off by default so that
// no test can be perturbed by a 5-minute timer firing).
func WithCacheRefresh() Option {
	return func(s *settings) { s.cacheRefresh = true }
}

// WithoutParallelsUsers boots as an account that does not exist on this
// machine, so the service finds nobody to listen for and starts no event
// monitor at all. That silent configuration has its own behaviour to pin.
func WithoutParallelsUsers() Option {
	return func(s *settings) { s.noUsers = true }
}

// WithoutCli removes the prlctl and prlsrvctl shims after installing them, so
// the service boots as if Parallels Desktop were not installed at all. That
// degraded start is a real production state (a Mac without the app, or before
// the installer has run) and it has its own behaviour to pin down.
func WithoutCli() Option {
	return func(s *settings) { s.cli = false }
}

// WithEnv sets an extra environment variable for the duration of the test.
func WithEnv(key, value string) Option {
	return func(s *settings) {
		if s.extraEnv == nil {
			s.extraEnv = map[string]string{}
		}
		s.extraEnv[key] = value
	}
}

// WithLogin pins the OS account the service runs as. It must be an account
// the platform reports (see pickUser); an unknown name makes the service see
// no users at all, and Boot fails instead of silently booting an inert one.
func WithLogin(name string) Option {
	return func(s *settings) { s.login = name }
}

// emitter is created once per test binary: eventemitter guards its singleton
// with a sync.Once that cannot be reset from outside the package, so a second
// Initialize would reuse a shutdown hub.
var emitter struct {
	once sync.Once
	err  error
}

// Boot installs a fake CLI, starts the real Parallels Desktop service against
// it, and returns an Env. The fake's environment and the service's background
// workers are torn down with t.Cleanup.
func Boot(t *testing.T, options ...Option) *Env {
	t.Helper()

	cfg := &settings{
		modules:   []string{constants.HOST_MODE, constants.API_MODE},
		listeners: true,
		cli:       true,
	}
	for _, option := range options {
		option(cfg)
	}
	// A failing background assertion is nearly impossible to diagnose without the
	// service's own log. PDENV_LOGS=1 turns it on for the whole run.
	if os.Getenv("PDENV_LOGS") == "1" {
		cfg.logs = true
	}

	// ── 1. Identity ─────────────────────────────────────────────────────────
	// USER has to be pinned before anything asks for the current user: both
	// helpers.GetCurrentSystemUser and system.GetCurrentUser cache the answer
	// for the life of the process.
	login := pickUser(t, cfg.login)
	if cfg.noUsers {
		// An account with no VMs and no Parallels install: the service still
		// boots, but finds nobody to listen for.
		login = ghostUser
	}
	t.Setenv("USER", login)
	t.Setenv("LOGNAME", login)

	if cfg.root {
		// helpers.GetCurrentSystemUser reports root, which is what turns on the
		// sudo -u path in helpers.Command.
		login = "root"
		t.Setenv("USER", login)
		t.Setenv("LOGNAME", login)
	}
	// The helper is a sync.OnceValues: it caches the first answer for the life
	// of the process, so every boot has to override the variable itself.
	// Setting USER alone would leave the second test in a binary wearing the
	// first test's identity.
	restoreUser := PinCurrentSystemUser(login)
	t.Cleanup(restoreUser)

	// ── 2. The fake CLI, on PATH, before the service looks for it ───────────
	dir, err := fakeprlctl.MkSandbox(sanitizeName(t.Name()))
	if err != nil {
		t.Fatal(err)
	}
	env := &Env{
		t:           t,
		Dir:         dir,
		StatePath:   fakeprlctl.StatePath(dir),
		CallsPath:   fakeprlctl.CallsPath(dir),
		EventsPath:  fakeprlctl.EventsPath(dir),
		Login:       login,
		Root:        cfg.root,
		dirsToClean: []string{dir},
	}
	t.Cleanup(func() {
		for _, toRemove := range env.dirsToClean {
			_ = os.RemoveAll(toRemove)
		}
	})

	if err := fakeprlctl.Install(dir, cfg.state); err != nil {
		t.Fatal(err)
	}
	if !cfg.noUsers && !cfg.root {
		// prlctl only ever reports the VMs of the account it runs as. The seeded
		// inventory is sample data belonging to sample accounts, so this boot has
		// to own it all or it comes up with an empty host; a state a test supplies
		// is taken at its word, and only the records that name no owner are
		// handed to the booting account.
		seeded := cfg.state == nil
		if err := fakeprlctl.WithState(env.StatePath, true, func(state *fakeprlctl.State) error {
			for i := range state.VMs {
				if seeded || state.VMs[i].VM.User == "" {
					state.VMs[i].VM.User = login
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("pdenv: cannot hand the inventory to %s: %v", login, err)
		}
	}
	// Real VMs are directories with a config.pvs; the service stats those paths
	// before it even reaches prlctl, so the inventory has to exist on disk as
	// well as in the fake's JSON. The bundles are relocated into the sandbox, so
	// no test ever reads or writes a real Parallels folder.
	if err := fakeprlctl.MaterialiseHomes(env.StatePath, dir); err != nil {
		t.Fatalf("pdenv: cannot materialise the VM bundles: %v", err)
	}
	// Installing Parallels registers the account that installed it, and the
	// service asks that registry where a user's machines live (GetUserHome, and
	// through it the disk figure of the capacity snapshot). The suite boots under
	// whatever account the machine has, so that account has to be registered too.
	if err := fakeprlctl.EnsureParallelsUser(env.StatePath, login, filepath.Join(dir, "Parallels")); err != nil {
		t.Fatalf("pdenv: cannot register %s with the hypervisor: %v", login, err)
	}
	binPath, err := os.Executable()
	if err != nil {
		t.Fatalf("pdenv: cannot resolve the test binary that backs the fake CLI: %v", err)
	}
	fakeEnv, err := fakeprlctl.Env(dir, binPath)
	if err != nil {
		t.Fatal(err)
	}
	// The sudo shim normally sets this per call. DevOps runs prlctl as the
	// current user directly when it is not root, so the fake needs to be told
	// who that is: it filters both the inventory and the event stream by it,
	// exactly as a real prlctl only ever sees one account's VMs.
	fakeEnv = append(fakeEnv, fakeprlctl.EnvUser+"="+login)
	restoreFakeEnv := fakeprlctl.Apply(dir, fakeEnv)
	t.Cleanup(restoreFakeEnv)

	if !cfg.cli {
		// A machine without Parallels: the binaries are simply not there. This
		// has to happen before the service is constructed, because New() is
		// what probes for them.
		for _, name := range []string{"prlctl", "prlsrvctl"} {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatalf("pdenv: cannot hide the %s shim: %v", name, err)
			}
		}
	}

	// ── 3. Configuration ────────────────────────────────────────────────────
	t.Setenv(constants.ENABLED_MODULES_ENV_VAR, strings.Join(cfg.modules, ","))
	// The auto refresh is a 5-minute ticker; leaving it on would let a timer
	// fire in the middle of an unrelated assertion.
	if !cfg.cacheRefresh {
		t.Setenv(constants.DISABLE_VM_CACHE_REFRESH_ENV_VAR, "true")
	}
	t.Setenv("JWT_HMACS_SECRET", testHMACSecret)
	t.Setenv("ROOT_PASSWORD", AdminPassword)
	t.Setenv("SECURITY_PASSWORD_MIN_PASSWORD_LENGTH", "6")
	t.Setenv("SECURITY_PASSWORD_REQUIRE_UPPERCASE", "false")
	t.Setenv("SECURITY_PASSWORD_REQUIRE_LOWERCASE", "false")
	t.Setenv("SECURITY_PASSWORD_REQUIRE_NUMBER", "false")
	t.Setenv("SECURITY_PASSWORD_REQUIRE_SPECIAL_CHAR", "false")
	for key, value := range cfg.extraEnv {
		t.Setenv(key, value)
	}

	data.ResetForTesting()
	ctx := basecontext.NewBaseContext()
	if !cfg.logs {
		ctx.DisableLog()
	}
	env.Ctx = ctx

	config.New(ctx)
	password.New(ctx)
	jwt.New(ctx)
	bruteforceguard.New(ctx)

	// ── 4. Database ─────────────────────────────────────────────────────────
	dbDir, err := fakeprlctl.MkSandbox("db-" + sanitizeName(t.Name()))
	if err != nil {
		t.Fatal(err)
	}
	env.dirsToClean = append(env.dirsToClean, dbDir)
	dbFile := filepath.Join(dbDir, "data.json")

	provider := serviceprovider.NewMockProvider()
	provider.System = system.New(ctx)
	provider.HardwareId = "pdenv-hardware-id"

	db := data.NewJsonDatabase(ctx, dbFile)
	provider.JsonDatabase = db
	if err := db.Connect(ctx); err != nil {
		t.Fatalf("pdenv: cannot open the test database: %v", err)
	}
	env.DB = db
	env.System = provider.System

	if err := seeds.SeedDefaultClaims(); err != nil {
		t.Fatalf("pdenv: seed claims: %v", err)
	}
	if err := seeds.SeedDefaultRoles(); err != nil {
		t.Fatalf("pdenv: seed roles: %v", err)
	}
	if err := seeds.SeedDefaultRoleClaims(); err != nil {
		t.Fatalf("pdenv: seed role claims: %v", err)
	}
	if err := seeds.SeedDefaultUsers(); err != nil {
		t.Fatalf("pdenv: seed users: %v", err)
	}

	// ── 5. The service under test ───────────────────────────────────────────
	// New() replaces the process singleton, so the previous instance has to be
	// stopped first: two live instances would race for the shared events
	// channel and leave monitor children behind.
	if live != nil {
		live.StopListeners()
		live = nil
	}
	service := parallelsdesktop.New(ctx)
	service.SetDependencies([]interfaces.Service{provider.System})
	service.SetDatabaseService(db)
	provider.ParallelsDesktopService = service
	provider.CurrentSystemUser = login
	provider.RunningUser = login
	if !cfg.listeners {
		service.StopListeners()
	}
	live = service
	env.Service = service

	t.Cleanup(func() {
		service.StopListeners()
		if live == service {
			live = nil
		}
		data.ResetForTesting()
	})

	// ── 6. Event emitter (once per process) ─────────────────────────────────
	emitter.once.Do(func() {
		instance := eventemitter.NewEventEmitter(ctx)
		if diag := instance.Initialize(); diag != nil && diag.HasErrors() {
			emitter.err = errors.New(diag.GetSummary())
		}
	})
	if emitter.err != nil {
		t.Fatalf("pdenv: cannot start the event emitter: %v", emitter.err)
	}

	// ── 7. Sanity: the fake really is the CLI being used ─────────────────────
	if cfg.cli {
		if got := service.FindPath(); got != filepath.Join(dir, "prlctl") {
			t.Fatalf("pdenv: the service resolved prlctl to %q, want the sandbox shim %q", got, filepath.Join(dir, "prlctl"))
		}
		info, err := service.GetInfo()
		if err != nil {
			t.Fatalf("pdenv: prlsrvctl info failed through the shim: %v", err)
		}
		provider.HardwareInfo = info
		if !service.Installed() {
			t.Fatal("pdenv: the service does not consider Parallels Desktop installed")
		}
	}

	// ── 8. Optional HTTP surface ────────────────────────────────────────────
	if cfg.api {
		env.Server = serveAPI(t, env, ctx)
	}

	return env
}

// serveAPI mounts the v1 controllers on a throwaway listener.
func serveAPI(t *testing.T, e *Env, ctx basecontext.ApiContext) *httptest.Server {
	t.Helper()

	listener := restapi.NewHttpListener()
	listener.WithVersion("v1", "/v1", true)
	if err := controllers.RegisterV1Handlers(ctx); err != nil {
		t.Fatalf("pdenv: register v1 handlers: %v", err)
	}
	for _, controller := range listener.Controllers {
		if err := controller.Serve(); err != nil {
			t.Fatalf("pdenv: serve controller: %v", err)
		}
	}
	e.listener = listener
	server := httptest.NewServer(listener.Router)
	t.Cleanup(server.Close)
	return server
}

// Routes lists every registered method+path, for failures that are really
// "that endpoint is not mounted in this module set".
func (e *Env) Routes(t *testing.T) []string {
	t.Helper()
	if e.listener == nil {
		t.Fatal("pdenv: this boot has no HTTP server, pass pdenv.WithAPI()")
	}
	routes := []string{}
	err := e.listener.Router.Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
		methods, err := route.GetMethods()
		if err != nil {
			methods = []string{"*"}
		}
		sort.Strings(methods)
		tpl, err := route.GetPathTemplate()
		if err != nil {
			// Some routes (the swagger UI, for instance) match on something
			// other than a path template; they are not interesting here.
			return nil
		}
		routes = append(routes, strings.Join(methods, ",")+" "+tpl)
		return nil
	})
	if err != nil {
		t.Fatalf("pdenv: walking the routes: %v", err)
	}
	sort.Strings(routes)
	return routes
}

// URL returns an absolute URL against the API server.
//
// The listener mounts everything under the configured API prefix ("/api" by
// default) as well as under the version path, so the prefix has to come from
// the listener rather than be assumed.
func (e *Env) URL(path string) string {
	e.t.Helper()
	if e.Server == nil {
		e.t.Fatal("pdenv: this boot has no HTTP server, pass pdenv.WithAPI()")
	}
	return e.Server.URL + e.listener.Options.ApiPrefix + "/v1" + path
}

// WSURL returns the websocket endpoint for the given path.
func (e *Env) WSURL(path string) string {
	e.t.Helper()
	url := e.URL(path)
	if strings.HasPrefix(url, "http://") {
		return "ws://" + strings.TrimPrefix(url, "http://")
	}
	return url
}

// PinCurrentSystemUser reassigns the package-level helper the whole service
// uses to learn who it is running as. helpers declares it as an exported
// sync.OnceValues variable precisely so it can be swapped; production never
// does, tests need it to exercise the root-only code paths without privileges.
func PinCurrentSystemUser(name string) (restore func()) {
	previous := helpers.GetCurrentSystemUser
	helpers.GetCurrentSystemUser = func() (string, error) { return name, nil }
	return func() { helpers.GetCurrentSystemUser = previous }
}

// pickUser chooses the account the service should believe it runs as.
//
// The constraint comes from getFilteredUsers: a non-root service only listens
// for events and lists VMs for the account it is running as, and that account
// has to appear in the platform's user list (on Linux, an entry of
// /etc/passwd whose home directory exists). A name that is not in there makes
// the service boot with no users at all, which quietly disables most of what
// these tests cover, so an unknown name is fatal rather than skipped.
func pickUser(t *testing.T, requested string) string {
	t.Helper()

	available := systemUsers(t)
	if len(available) == 0 {
		t.Skip("pdenv: no account in /etc/passwd has an existing home directory; these tests need to run as a regular user")
	}
	byName := map[string]bool{}
	for _, name := range available {
		byName[name] = true
	}

	if requested != "" {
		if !byName[requested] {
			t.Fatalf("pdenv: account %q is not usable (not in %s); pick one of them or run as a regular user", requested, strings.Join(available, ", "))
		}
		return requested
	}

	// On macOS the runner's own account is the right answer: it owns the VMs
	// and is what the real prlctl would report.
	if current := os.Getenv("USER"); current != "" && byName[current] {
		return current
	}
	for _, preferred := range []string{"node", "carlos", "ubuntu", "runner", "developer"} {
		if byName[preferred] {
			return preferred
		}
	}
	for _, name := range available {
		if name != "root" {
			return name
		}
	}
	t.Fatalf("pdenv: only root is available (%s); these tests must not run as root", strings.Join(available, ", "))
	return ""
}

// systemUsers mirrors system.getLinuxSystemUsers/getMacSystemUsers closely
// enough to know which accounts the service will accept: on Linux the
// /etc/passwd entries whose home exists.
func systemUsers(t *testing.T) []string {
	t.Helper()

	if runtime.GOOS == "darwin" {
		out, err := exec.Command("id", "-un").Output()
		if err != nil {
			return nil
		}
		name := strings.TrimSpace(string(out))
		if home, err := os.UserHomeDir(); err != nil || name == "" || home == "" {
			return nil
		}
		if name == "root" {
			return nil
		}
		return []string{name}
	}

	raw, err := os.ReadFile("/etc/passwd")
	if err != nil {
		t.Fatalf("pdenv: cannot read /etc/passwd to pick an account: %v", err)
	}
	names := []string{}
	for _, line := range strings.Split(string(raw), "\n") {
		parts := strings.Split(strings.TrimSpace(line), ":")
		if len(parts) < 6 {
			continue
		}
		if _, err := os.Stat(parts[5]); err != nil {
			continue
		}
		names = append(names, parts[0])
	}
	return names
}

// sanitizeName makes a test name usable as a directory prefix.
//
// "prlctl" is rewritten because the service derives the prlsrvctl path from
// the prlctl path with a plain string replacement; a directory named that way
// would turn /…/prlctl-fake/prlctl into /…/prlsrvctl-fake/prlsrvctl.
func sanitizeName(name string) string {
	name = strings.NewReplacer("/", "-", "\\", "-", " ", "-", ":", "-", "prlctl", "cli").Replace(name)
	if len(name) > 40 {
		name = name[len(name)-40:]
	}
	return name
}
