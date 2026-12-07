package catalogtest

// The node a catalog test talks to: a real listener with the local catalog routes
// mounted, on a real database in a temp directory, with keys that are really seeded.
// Nothing here is a stand-in for a piece of the system under test — the point of the
// harness is that a test cannot accidentally pass by talking to a mock.

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/controllers"
	"github.com/Parallels/prl-devops-service/data"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/Parallels/prl-devops-service/security/password"
	"github.com/Parallels/prl-devops-service/serviceprovider"
)

type Options struct {
	// Enabled is the feature switch. Nil means on.
	Enabled *bool
	// Root is CATALOG_LOCAL_PATH. Empty means a fresh temporary directory.
	Root string
	// MaxUploadMB is CATALOG_LOCAL_MAX_UPLOAD_MB. Zero is the default; a negative
	// value is the operator switching uploads off.
	MaxUploadMB int
}

// Harness is a catalog node with the local endpoints mounted, plus the two API keys
// that make the difference between an authorized request and an authenticated
// stranger.
type Harness struct {
	t      *testing.T
	root   string
	db     *data.JsonDatabase
	dbCtx  basecontext.ApiContext
	server *httptest.Server

	// CatalogID, Version and Architecture are the machine this harness owns. They
	// are unique per harness on purpose: the JSON engine keeps one set of records for
	// the whole process, so a second test that seeded the same triple would be
	// reading the first one's row — same name, different directory, and a revoked
	// machine in one test silently revoking it in the next.
	CatalogID    string
	Version      string
	Architecture string

	assigned   string
	unassigned string
}

// New boots a catalog node for one test. Every piece is the production piece — the
// config singleton, the controller registration, the middleware chain — because the
// behaviour under test is mostly about the pieces in between the handler and the
// disk.
func New(t *testing.T, options Options) *Harness {
	t.Helper()

	root := options.Root
	if root == "" {
		root = t.TempDir()
	}

	enabled := true
	if options.Enabled != nil {
		enabled = *options.Enabled
	}

	maxUploadMB := options.MaxUploadMB
	if maxUploadMB == 0 {
		maxUploadMB = constants.DefaultCatalogLocalMaxUploadMB
	} else if maxUploadMB < 0 {
		maxUploadMB = 0
	}

	t.Setenv(constants.ENABLED_MODULES_ENV_VAR, "api,catalog")
	t.Setenv(constants.CatalogLocalHTTPEnabledEnvVar, strconv.FormatBool(enabled))
	t.Setenv(constants.CatalogLocalPathEnvVar, root)
	t.Setenv(constants.CatalogLocalMaxUploadMBEnvVar, strconv.Itoa(maxUploadMB))
	// Without a prefix the router registers at the root and every assertion about a
	// URL silently stops matching the real deployment's URLs.
	t.Setenv(constants.API_PREFIX_ENV_VAR, constants.DEFAULT_API_PREFIX)

	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	config.New(ctx)
	// API key secrets are hashed with the password service; without it, seeding a
	// key would store a plaintext secret and validation would never match.
	password.New(ctx)

	dbFile := filepath.Join(t.TempDir(), "catalog-test-db.json")

	db := data.NewJsonDatabase(ctx, dbFile)
	if err := db.Connect(ctx); err != nil {
		t.Fatalf("connect test database: %v", err)
	}

	dbCtx := basecontext.NewRootBaseContext()
	dbCtx.DisableLog()

	provider := serviceprovider.NewMockProvider()
	provider.JsonDatabase = db

	listener := restapi.NewHttpListener()
	// The prefix and the version table are what make a mounted route reachable at
	// the URL a real deployment answers on; skip them and the tests would talk to a
	// router that only exists here.
	listener.Options.ApiPrefix = config.Get().ApiPrefix()
	listener.WithVersion("Version 1", "v1", true)
	// JsonContent is the middleware that stamps application/json on every response.
	// Mounting it is what makes "a pack is not served as JSON" a real assertion
	// instead of a tautology.
	listener.AddJsonContent()
	controllers.RegisterCatalogLocalHttpHandlers(ctx, "v1")

	for _, controller := range listener.Controllers {
		if err := controller.Serve(); err != nil {
			t.Fatalf("mount controller %s: %v", controller.Path(), err)
		}
	}

	server := httptest.NewServer(listener.Router)

	harness := &Harness{
		t:            t,
		root:         root,
		db:           db,
		dbCtx:        dbCtx,
		server:       server,
		CatalogID:    "catalog-" + helpers.GenerateId(),
		Version:      "1.0.0",
		Architecture: "amd64",
	}

	harness.assigned = harness.seedKey("assigned", testUserName,
		constants.PULL_CATALOG_MANIFEST_CLAIM, constants.PUSH_CATALOG_MANIFEST_CLAIM)
	harness.unassigned = harness.seedKey("unassigned", "")

	t.Cleanup(server.Close)

	return harness
}

// Root is the directory this node serves. Tests inspect it directly: what is on disk
// is the feature's actual output.
func (h *Harness) Root() string {
	return h.root
}

// Machine is the identity this harness owns.
func (h *Harness) Machine() Manifest {
	return Manifest{CatalogID: h.CatalogID, Version: h.Version, Architecture: h.Architecture}
}

// PackURL is the endpoint that serves this machine's pack.
func (h *Harness) PackURL() string {
	return h.ArtifactURL(h.CatalogID, h.Version, h.Architecture, constants.CatalogLocalHTTPPackRoute)
}

// MetadataURL is the endpoint that serves this machine's sidecar.
func (h *Harness) MetadataURL() string {
	return h.ArtifactURL(h.CatalogID, h.Version, h.Architecture, constants.CatalogLocalHTTPMetadataRoute)
}

// own fills in whatever identity a Manifest left out, so a test can name the pack and
// nothing else and still be talking about this harness's machine.

func (h *Harness) URL(parts ...string) string {
	segments := []string{strings.Trim(constants.DEFAULT_API_PREFIX, "/"), "v1"}

	for _, part := range parts {
		if trimmed := strings.Trim(part, "/"); trimmed != "" {
			segments = append(segments, trimmed)
		}
	}

	return strings.TrimSuffix(h.server.URL, "/") + "/" + strings.Join(segments, "/")
}

// ArtifactURL is the URL of one artifact of one machine.
func (h *Harness) ArtifactURL(catalogID, version, architecture, route string) string {
	return h.URL("catalog", "local", catalogID, version, architecture, route)
}

// Connection is a provider connection string of the kind a host stores: the same
// provider type as a local folder, addressed over HTTP, with the credentials riding
// as userinfo so they never appear in a path or a query.

func (h *Harness) Server() *httptest.Server {
	return h.server
}

// Get downloads an artifact with an assigned key.
func (h *Harness) Get(url string) (*http.Response, []byte) {
	h.t.Helper()

	return h.Do(http.MethodGet, url, h.assigned, nil, nil)
}

// Head asks about an artifact with an assigned key.
func (h *Harness) Head(url string) *http.Response {
	h.t.Helper()

	response, _ := h.Do(http.MethodHead, url, h.assigned, nil, nil)

	return response
}

// Put uploads bytes as an artifact. The checksum is what the sender claims; the
// node computes its own and the two have to agree.
func (h *Harness) Put(url string, body []byte, checksum string) (*http.Response, []byte) {
	h.t.Helper()

	return h.PutWithKey(url, body, checksum, h.assigned)
}

// PutWithKey uploads with a specific key, which is how a test reaches the answers
// that only another identity can produce.
func (h *Harness) PutWithKey(url string, body []byte, checksum, key string) (*http.Response, []byte) {
	h.t.Helper()

	headers := map[string]string{
		"Content-Type":                           "application/octet-stream",
		constants.CatalogLocalHTTPChecksumHeader: checksum,
	}

	return h.Do(http.MethodPut, url, key, bytes.NewReader(body), headers)
}

// PutReader uploads through a caller-supplied reader. A reader that is not a
// bytes.Reader leaves the request without a Content-Length, which is how a test
// reaches the answer for a chunked body.
func (h *Harness) PutReader(url string, body io.Reader, checksum, key string) (*http.Response, []byte) {
	h.t.Helper()

	headers := map[string]string{"Content-Type": "application/octet-stream"}

	if checksum != "" {
		headers[constants.CatalogLocalHTTPChecksumHeader] = checksum
	}

	return h.Do(http.MethodPut, url, key, body, headers)
}

// Do is the one request path every helper goes through, so no test can accidentally
// talk to the node without a key. The key is the credential as an operator writes it in
// a connection string; this is where it becomes the header the node validates.
func (h *Harness) Do(method, url, key string, body io.Reader, headers map[string]string) (*http.Response, []byte) {
	h.t.Helper()

	request, err := http.NewRequest(method, url, body)
	if err != nil {
		h.t.Fatalf("build %s %s: %v", method, url, err)
	}

	if key != "" {
		request.Header.Set("X-Api-Key", encodeKey(key))
	}

	for name, value := range headers {
		request.Header.Set(name, value)
	}

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, url, err)
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)
	if err != nil {
		h.t.Fatalf("read body of %s %s: %v", method, url, err)
	}

	return response, content
}

// Manifest is a machine planted in the catalog: the row the catalog API would have
// created, and the two files that row names.
