package controllers_test

// These tests drive the local catalog endpoints from outside: a real HTTP request, a
// real API key, a real directory. The behaviour worth protecting here is what an
// attacker or a misconfigured host sees — which routes exist at all, what an
// unauthenticated or unassigned caller gets, and whether a refused upload left
// anything behind — none of which can be observed by calling a function.

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/catalogtest"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/controllers"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/restapi"

	str "github.com/stretchr/testify/require"
)

const testPackBody = "a machine image is a bag of bytes with a checksum attached"

func testCtx() basecontext.ApiContext {
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	return ctx
}

func seedMachine(t *testing.T, harness *catalogtest.Harness) catalogtest.Manifest {
	t.Helper()

	return harness.Seed(catalogtest.Manifest{Pack: []byte(testPackBody)})
}

func checksumOf(content []byte) string {
	sum := md5.Sum(content)

	return hex.EncodeToString(sum[:])
}

// The user's requirement was that the endpoints are not there when the feature is
// off, which is not the same observable as a 404: a route that answers 404 is still
// a route, and it still tells someone probing the port that this node has a catalog.
func TestLocalCatalogRoutesFollowTheSwitch(t *testing.T) {
	tests := []struct {
		name     string
		enabled  string
		path     string
		expected int
	}{
		{name: "off", enabled: "false", path: "/tmp/catalog", expected: 0},
		{name: "on with a directory", enabled: "true", path: "/tmp/catalog", expected: 6},
		{name: "on with no directory", enabled: "true", path: "", expected: 0},
		{name: "on with a relative directory", enabled: "true", path: "catalog", expected: 0},
		{name: "on with the filesystem root", enabled: "true", path: "/", expected: 0},
		{name: "on with a value that is not a bool", enabled: "maybe", path: "/tmp/catalog", expected: 0},
	}

	for _, entry := range tests {
		t.Run(entry.name, func(t *testing.T) {
			t.Setenv(constants.ENABLED_MODULES_ENV_VAR, "api,catalog")
			t.Setenv(constants.CatalogLocalHTTPEnabledEnvVar, entry.enabled)
			t.Setenv(constants.CatalogLocalPathEnvVar, entry.path)
			t.Setenv(constants.API_PREFIX_ENV_VAR, constants.DEFAULT_API_PREFIX)

			ctx := testCtx()
			config.New(ctx)

			listener := restapi.NewHttpListener()
			controllers.RegisterCatalogLocalHttpHandlers(ctx, "v1")

			routes := mountedLocalCatalogRoutes(listener)
			str.Len(t, routes, entry.expected, "the routes are the feature; either all of them are mounted or none is")

			// The gate is part of the contract: reads answer to the pull claim,
			// writes to the push claim. A route mounted with the wrong one is a route
			// that lets the wrong people in.
			for _, route := range routes {
				if route.method == string(restapi.PUT) {
					str.Equal(t, constants.PUSH_CATALOG_MANIFEST_CLAIM, route.claim, route.path)
				} else {
					str.Equal(t, constants.PULL_CATALOG_MANIFEST_CLAIM, route.claim, route.path)
				}
			}
		})
	}
}

type mountedRoute struct {
	method string
	path   string
	claim  string
}

func mountedLocalCatalogRoutes(listener *restapi.HttpListener) []mountedRoute {
	routes := []mountedRoute{}

	for _, controller := range listener.Controllers {
		if !strings.Contains(controller.Path(), "/catalog/local/") {
			continue
		}

		claim := ""
		if len(controller.RequiredClaims) > 0 {
			claim = controller.RequiredClaims[0]
		}

		routes = append(routes, mountedRoute{method: string(controller.Method), path: controller.Path(), claim: claim})
	}

	return routes
}

func TestLocalCatalogServesWhatTheCatalogHas(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})
	machine := seedMachine(t, harness)

	response, body := harness.Get(harness.PackURL())

	str.Equal(t, http.StatusOK, response.StatusCode)
	str.Equal(t, testPackBody, string(body))
	str.NotEqual(t, "application/json", response.Header.Get("Content-Type"),
		"a machine image served as JSON is a corrupted download nobody notices until import")
	str.Equal(t, "application/octet-stream", response.Header.Get("Content-Type"))
	str.Equal(t, checksumOf([]byte(testPackBody)), response.Header.Get(constants.CatalogLocalHTTPChecksumHeader))
	str.Equal(t, "bytes", response.Header.Get("Accept-Ranges"))
	str.Contains(t, response.Header.Get("Content-Disposition"), filepath.Base(machine.PackName()))

	metadataResponse, metadata := harness.Get(harness.MetadataURL())
	str.Equal(t, http.StatusOK, metadataResponse.StatusCode)
	str.Contains(t, string(metadata), "compressed_checksum")
	str.Equal(t, checksumOf(metadata), metadataResponse.Header.Get(constants.CatalogLocalHTTPChecksumHeader),
		"the pull provider refuses any artifact served without a checksum, the sidecar included")
}

// A host deciding whether to spend fifty gigabytes asks first how big the pack is.
// That question must not cost the transfer.
func TestLocalCatalogHeadAnswersWithoutTheBody(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})
	seedMachine(t, harness)

	response, body := harness.Do(http.MethodHead, harness.PackURL(), harness.APIKey(), nil, nil)

	str.Equal(t, http.StatusOK, response.StatusCode)
	str.Empty(t, body, "HEAD carries the shape of the answer, not the answer")
	str.Equal(t, checksumOf([]byte(testPackBody)), response.Header.Get(constants.CatalogLocalHTTPChecksumHeader))
	str.Equal(t, "bytes", response.Header.Get("Accept-Ranges"))
}

func TestLocalCatalogServesRanges(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})
	seedMachine(t, harness)

	response, body := harness.Do(http.MethodGet, harness.PackURL(), harness.APIKey(), nil,
		map[string]string{"Range": "bytes=0-3"})

	str.Equal(t, http.StatusPartialContent, response.StatusCode)
	str.Equal(t, "4", response.Header.Get("Content-Length"))
	str.Equal(t, fmt.Sprintf("bytes 0-3/%d", len(testPackBody)), response.Header.Get("Content-Range"))
	str.Equal(t, testPackBody[:4], string(body))
}

func TestLocalCatalogRefusesEveryoneWithoutAnAccount(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})
	seedMachine(t, harness)

	t.Run("no key at all", func(t *testing.T) {
		response, body := harness.Do(http.MethodGet, harness.PackURL(), "", nil, nil)
		str.Equal(t, http.StatusUnauthorized, response.StatusCode, "body: %s", string(body))
	})

	t.Run("a key that does not exist", func(t *testing.T) {
		response, body := harness.Do(http.MethodGet, harness.PackURL(), "no-key:no-secret", nil, nil)
		str.Equal(t, http.StatusUnauthorized, response.StatusCode, "body: %s", string(body))
	})

	t.Run("an account without the pull claim", func(t *testing.T) {
		response, body := harness.Do(http.MethodGet, harness.PackURL(), harness.UnclaimedAPIKey(), nil, nil)
		// The repository's authorization layer answers 401 to a missing claim on every
		// endpoint. Matching that here is deliberate: an endpoint with its own idea of
		// what a missing permission means is an endpoint people mis-integrate.
		str.Equal(t, http.StatusUnauthorized, response.StatusCode, "body: %s", string(body))
	})

	t.Run("a key bound to nobody", func(t *testing.T) {
		response, body := harness.Do(http.MethodGet, harness.PackURL(), harness.UnassignedAPIKey(), nil, nil)
		str.Equal(t, http.StatusForbidden, response.StatusCode, "body: %s", string(body))
		str.Contains(t, string(body), "account")
	})

	t.Run("an unknown machine is not distinguished from one outside the root", func(t *testing.T) {
		unknown, unknownBody := harness.Do(http.MethodGet,
			harness.ArtifactURL("does-not-exist", harness.Version, harness.Architecture, constants.CatalogLocalHTTPPackRoute),
			harness.APIKey(), nil, nil)

		harness.Mutate(catalogtest.Manifest{}, func(row *data_models.CatalogManifest) { row.Path = "/etc" })

		escaped, escapedBody := harness.Do(http.MethodGet, harness.PackURL(), harness.APIKey(), nil, nil)

		str.Equal(t, http.StatusNotFound, unknown.StatusCode)
		str.Equal(t, http.StatusNotFound, escaped.StatusCode)
		str.Equal(t, string(unknownBody), string(escapedBody),
			"the two answers have to be identical, or the endpoint is a directory listing")
	})
}

func TestLocalCatalogRefusesMachinesThatMustNotMove(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})
	machine := seedMachine(t, harness)

	harness.Taint(machine)

	tainted, taintedBody := harness.Get(harness.PackURL())
	str.Equal(t, http.StatusBadRequest, tainted.StatusCode, "body: %s", string(taintedBody))

	// The two refusals are different answers: a quarantined machine may be cleared, a
	// revoked one never moves again. Collapsing them would lose that.
	harness.UnTaint(machine)
	harness.Revoke(machine)

	revoked, revokedBody := harness.Get(harness.PackURL())
	str.Equal(t, http.StatusForbidden, revoked.StatusCode, "body: %s", string(revokedBody))

	// A revoked pack is refused on upload too: revocation is a statement that these
	// bytes must not move, not a statement about who may read them.
	response, body := harness.Put(harness.PackURL(), []byte("still the same bytes"), checksumOf([]byte("still the same bytes")))
	str.Equal(t, http.StatusForbidden, response.StatusCode, "body: %s", string(body))
}

func TestLocalCatalogUpload(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})
	machine := seedMachine(t, harness)

	t.Run("publishes verified bytes", func(t *testing.T) {
		payload := []byte("a rebuilt machine")

		response, body := harness.Put(harness.PackURL(), payload, checksumOf(payload))
		str.Equal(t, http.StatusOK, response.StatusCode, "body: %s", string(body))
		str.Equal(t, checksumOf(payload), response.Header.Get(constants.CatalogLocalHTTPChecksumHeader))
		str.Equal(t, "a rebuilt machine", string(harness.StoredPack(machine)))

		info, err := os.Stat(filepath.Join(harness.Root(), helpers.NormalizeString(harness.CatalogID), machine.PackName()))
		str.NoError(t, err)
		str.EqualValues(t, 0640, info.Mode().Perm())

		for _, name := range harness.FilesUnderRoot() {
			str.NotContains(t, name, ".part", "an upload that finished leaves no scratch behind")
		}
	})

	t.Run("refuses bytes that do not match their checksum", func(t *testing.T) {
		before := harness.StoredPack(machine)

		response, body := harness.Put(harness.PackURL(), []byte("tampered"), checksumOf([]byte("what was meant")))
		str.Equal(t, http.StatusUnprocessableEntity, response.StatusCode, "body: %s", string(body))
		str.Equal(t, string(before), string(harness.StoredPack(machine)), "a refused upload must not be half applied")

		for _, name := range harness.FilesUnderRoot() {
			str.NotContains(t, name, ".part")
		}
	})

	t.Run("refuses an upload with no checksum", func(t *testing.T) {
		response, _ := harness.Put(harness.PackURL(), []byte("bytes"), "")
		str.Equal(t, http.StatusBadRequest, response.StatusCode)
	})

	t.Run("refuses a chunked body", func(t *testing.T) {
		response, body := harness.PutReader(harness.PackURL(), &streamReader{content: "no length declared"},
			checksumOf([]byte("no length declared")), harness.APIKey())
		// Without a declared length the node cannot refuse an oversized upload before
		// reading it, and reading it is the thing being refused.
		str.Equal(t, http.StatusLengthRequired, response.StatusCode, "body: %s", string(body))
	})

	t.Run("refuses a machine with no manifest", func(t *testing.T) {
		response, body := harness.Put(
			harness.ArtifactURL("never-registered", harness.Version, harness.Architecture, constants.CatalogLocalHTTPPackRoute),
			[]byte("orphan bytes"), checksumOf([]byte("orphan bytes")))
		str.Equal(t, http.StatusConflict, response.StatusCode, "body: %s", string(body))
	})

	t.Run("refuses a key bound to nobody", func(t *testing.T) {
		before := harness.StoredPack(machine)
		payload := []byte("bytes from a stranger")

		response, body := harness.PutWithKey(harness.PackURL(), payload, checksumOf(payload), harness.UnassignedAPIKey())
		str.Equal(t, http.StatusForbidden, response.StatusCode, "body: %s", string(body))
		str.Equal(t, string(before), string(harness.StoredPack(machine)))
	})
}

func TestLocalUploadSizeCap(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{MaxUploadMB: 1})
	machine := seedMachine(t, harness)
	before := harness.StoredPack(machine)

	oversized := make([]byte, 2*1024*1024)
	response, body := harness.Put(harness.PackURL(), oversized, checksumOf(oversized))
	str.Equal(t, http.StatusRequestEntityTooLarge, response.StatusCode, "body: %s", string(body))
	str.Equal(t, string(before), string(harness.StoredPack(machine)))
}

func TestLocalUploadRefusesWhenTheCapIsZero(t *testing.T) {
	// An operator who set the cap to zero meant it: the endpoints stay up for reads,
	// and no upload is accepted.
	harness := catalogtest.New(t, catalogtest.Options{MaxUploadMB: -1})
	seedMachine(t, harness)

	payload := []byte("tiny")
	response, body := harness.Put(harness.PackURL(), payload, checksumOf(payload))
	str.Equal(t, http.StatusRequestEntityTooLarge, response.StatusCode, "body: %s", string(body))
}

func TestLocalCatalogMetadataUploadIsNotVerifiedAgainstItself(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})
	seedMachine(t, harness)

	sidecar := []byte(`{"compressed_checksum":"` + strings.Repeat("a", 32) + `","compressed_size":7}`)

	response, body := harness.Put(harness.MetadataURL(), sidecar, checksumOf(sidecar))
	str.Equal(t, http.StatusOK, response.StatusCode, "body: %s", string(body))
	str.Empty(t, response.Header.Get(constants.CatalogLocalHTTPChecksumHeader),
		"a sidecar's own checksum is not the checksum anyone will verify")
}

// streamReader is a body the HTTP stack cannot measure, which is what makes the
// request chunked. A bytes.Reader would have quietly set Content-Length and the test
// would have proven nothing.
type streamReader struct {
	content string
	done    bool
}

func (s *streamReader) Read(buffer []byte) (int, error) {
	if s.done {
		return 0, io.EOF
	}

	s.done = true

	return copy(buffer, s.content), nil
}
