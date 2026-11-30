package localhttp

// The provider is the half of this feature that a host actually runs, so these tests
// are about what the host sends: which URL, which headers, and nothing at all before
// anyone has told it which machine it is talking about.

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/common"
	"github.com/Parallels/prl-devops-service/constants"

	str "github.com/stretchr/testify/require"
)

const (
	testCatalog      = "ubuntu-2204"
	testVersion      = "1.0.0"
	testArchitecture = "amd64"
	testPackFile     = "ubuntu-2204-amd64-1.0.0.pdpack"
	testMetaFile     = "ubuntu-2204-amd64-1.0.0.meta"
	testKey          = "catalog-key:s3cr3t"
)

// fakeNode is the catalog node as a test sees it: what it was asked for, and the bytes
// it was told to serve.
type fakeNode struct {
	server *httptest.Server

	mutex      sync.Mutex
	requests   []*http.Request
	bodies     []string
	pack       []byte
	meta       []byte
	checksum   string
	noHash     bool
	status     int
	statusBody string
}

func newFakeNode(t *testing.T) *fakeNode {
	node := &fakeNode{}

	node.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		node.mutex.Lock()
		defer node.mutex.Unlock()

		body := ""
		if r.Body != nil {
			content, _ := io.ReadAll(r.Body)
			body = string(content)
		}

		node.requests = append(node.requests, r)
		node.bodies = append(node.bodies, body)

		if node.status != 0 {
			http.Error(w, node.statusBody, node.status)

			return
		}

		route := routeOf(r.URL.Path)
		switch route {
		case constants.CatalogLocalHTTPMetadataRoute:
			node.write(w, r, node.meta, "unpublished-meta")
		default:
			hash := "pack-checksum"
			if node.checksum != "" {
				hash = node.checksum
			}

			node.write(w, r, node.pack, hash)
		}
	}))

	t.Cleanup(node.server.Close)

	return node
}

func (n *fakeNode) write(w http.ResponseWriter, r *http.Request, content []byte, checksum string) {
	if !n.noHash && checksum != "" {
		w.Header().Set(constants.CatalogLocalHTTPChecksumHeader, checksum)
	}

	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(content)))

	if r.Method == http.MethodHead {
		return
	}

	w.Write(content)
}

func (n *fakeNode) count() int {
	n.mutex.Lock()
	defer n.mutex.Unlock()

	return len(n.requests)
}

func (n *fakeNode) last(t *testing.T) *http.Request {
	t.Helper()

	n.mutex.Lock()
	defer n.mutex.Unlock()

	str.NotEmpty(t, n.requests, "the provider made no request at all")

	return n.requests[len(n.requests)-1]
}

func (n *fakeNode) lastBody(t *testing.T) string {
	t.Helper()

	n.mutex.Lock()
	defer n.mutex.Unlock()

	str.NotEmpty(t, n.bodies)

	return n.bodies[len(n.bodies)-1]
}

func routeOf(path string) string {
	segments := strings.Split(strings.Trim(path, "/"), "/")

	return segments[len(segments)-1]
}

// providerFor returns a checked provider pointed at the fake node. The identity is left
// unset on purpose: setting it is a separate act with its own assertions.
func providerFor(t *testing.T, node *fakeNode) *HttpProvider {
	t.Helper()

	provider := NewLocalHttpProvider()

	ok, err := provider.Check(testCtx(), fmt.Sprintf("provider=%s;host=%s@%s", constants.LocalStorageProviderType, testKey, strings.TrimPrefix(node.server.URL, "http://")))
	str.NoError(t, err)
	str.True(t, ok, "a connection that names a host is this provider's")

	return provider
}

func testCtx() basecontext.ApiContext {
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	return ctx
}

func TestCheckDecidesByWhichHalfOfTheConnectionIsFilled(t *testing.T) {
	tests := []struct {
		name       string
		connection string
		expect     bool
	}{
		{name: "names a host", connection: "provider=local-storage;host=127.0.0.1:8080", expect: true},
		{name: "names a host with credentials", connection: "provider=local-storage;host=key:secret@127.0.0.1:8080", expect: true},
		{name: "names a directory instead", connection: "provider=local-storage;catalog_path=/var/packs", expect: false},
		{
			// A PDFile carries the catalog endpoint as a host whatever it meant, so both
			// halves can arrive together. The one that names a directory wins: whoever
			// wrote catalog_path= asked for a directory, not for a node.
			name:       "names a directory as well as a host",
			connection: "provider=local-storage;host=" + testKey + "@127.0.0.1:8080;catalog_path=/var/packs",
			expect:     false,
		},
		{name: "names nothing", connection: "provider=local-storage", expect: false},
		{name: "is somebody else's provider", connection: "provider=aws_s3_bucket;host=127.0.0.1:8080", expect: false},
		{name: "names a host with no host left", connection: "provider=local-storage;host=@", expect: false},
	}

	for _, entry := range tests {
		t.Run(entry.name, func(t *testing.T) {
			provider := NewLocalHttpProvider()

			ok, err := provider.Check(testCtx(), entry.connection)
			str.NoError(t, err)
			str.Equal(t, entry.expect, ok)
		})
	}
}

func TestCredentialsNeverReachTheUrl(t *testing.T) {
	node := newFakeNode(t)
	provider := providerFor(t, node)
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	exists, err := provider.FileExists(testCtx(), "whatever/the/row/says", testPackFile)
	str.NoError(t, err)
	str.True(t, exists)

	request := node.last(t)

	str.NotContains(t, request.URL.String(), "s3cr3t", "a credential in a URL is a credential in an access log")
	str.NotContains(t, request.URL.String(), testKey)
	str.Equal(t, base64.StdEncoding.EncodeToString([]byte(testKey)), request.Header.Get("X-Api-Key"))
}

// A key is handed out already encoded — creating one returns the value to use under
// "encoded" — and a connection may carry either that or the plain "key:secret". Both have
// to reach the node carrying exactly one encoding: a doubly encoded credential is answered
// as a malformed key, and nothing in the PDFile shows the operator why.
func TestACredentialCarriesExactlyOneEncoding(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(testKey))

	for _, entry := range []struct {
		name       string
		credential string
	}{
		{name: "the plain key and secret", credential: testKey},
		{name: "the value the API hands back", credential: encoded},
	} {
		t.Run(entry.name, func(t *testing.T) {
			node := newFakeNode(t)
			provider := NewLocalHttpProvider()

			ok, err := provider.Check(testCtx(), fmt.Sprintf("provider=%s;host=%s@%s",
				constants.LocalStorageProviderType, entry.credential, strings.TrimPrefix(node.server.URL, "http://")))
			str.NoError(t, err)
			str.True(t, ok)

			provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

			_, err = provider.FileExists(testCtx(), "whatever/the/row/says", testPackFile)
			str.NoError(t, err)

			str.Equal(t, encoded, node.last(t).Header.Get("X-Api-Key"),
				"the node must be given exactly one encoding of %q", entry.credential)
		})
	}
}

// The identity is the provider's only defence against a manifest row that names a
// directory it should not read. It is only a defence if the provider will not act
// without it.
func TestNothingIsAskedBeforeTheMachineIsNamed(t *testing.T) {
	node := newFakeNode(t)
	provider := providerFor(t, node)

	_, err := provider.FileExists(testCtx(), "any/path", testPackFile)
	str.Error(t, err)

	_, err = provider.FileChecksum(testCtx(), "any/path", testPackFile)
	str.Error(t, err)

	_, err = provider.PullFileToMemory(testCtx(), "any/path", testMetaFile)
	str.Error(t, err)

	str.Error(t, provider.PullFile(testCtx(), "any/path", testPackFile, t.TempDir()))
	str.Error(t, provider.PushFile(testCtx(), t.TempDir(), "any/path", testPackFile))

	str.Equal(t, 0, node.count(), "a provider that guesses which machine it is asked about will fetch the wrong one")
}

func TestTheUrlIsTheEndpointsOwnShape(t *testing.T) {
	node := newFakeNode(t)
	provider := providerFor(t, node)
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	_, err := provider.FileExists(testCtx(), "/etc/catalog", testPackFile)
	str.NoError(t, err)

	path := node.last(t).URL.Path

	str.Equal(t, "/api/v1/catalog/local/ubuntu-2204/1.0.0/amd64/pack", path)
	str.NotContains(t, path, "etc", "the row's path is not this provider's business")

	segments := strings.Split(strings.Trim(path, "/"), "/")
	str.Len(t, segments, 8)
	str.Equal(t, constants.CatalogLocalHTTPPackRoute, segments[7])

	_, err = provider.FileExists(testCtx(), "", testMetaFile)
	str.NoError(t, err)

	str.Equal(t, "/api/v1/catalog/local/ubuntu-2204/1.0.0/amd64/metadata", node.last(t).URL.Path)
}

func TestUnsafeFileNamesAreRefused(t *testing.T) {
	node := newFakeNode(t)
	provider := providerFor(t, node)
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	for _, name := range []string{"../../etc/passwd", "../pack.pdpack", "", "a/..b", "sub/dir.pdpack"} {
		_, err := provider.FileChecksum(testCtx(), "ignored", name)
		str.Error(t, err, name)
	}

	str.Equal(t, 0, node.count())
}

func TestFileChecksumFallsBackLoudlyWhenTheNodeSaysNothing(t *testing.T) {
	node := newFakeNode(t)
	node.noHash = true

	provider := providerFor(t, node)
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	checksum, err := provider.FileChecksum(testCtx(), "", testPackFile)
	str.NoError(t, err)
	str.Contains(t, checksum, "unpublished-", "a value invented by a download must not look like a published checksum")

	node.noHash = false
	node.checksum = "published-checksum"

	checksum, err = provider.FileChecksum(testCtx(), "", testPackFile)
	str.NoError(t, err)
	str.Equal(t, "published-checksum", checksum)
}

func TestPullFileRefusesBytesThatDoNotMatch(t *testing.T) {
	node := newFakeNode(t)
	node.pack = []byte("bytes the node is serving")
	node.checksum = "not-the-checksum-of-those-bytes"

	provider := providerFor(t, node)
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	destination := t.TempDir()

	err := provider.PullFile(testCtx(), "", testPackFile, destination)
	str.Error(t, err)

	_, statErr := os.Stat(filepath.Join(destination, testPackFile))
	str.True(t, os.IsNotExist(statErr), "a refused download must not leave a file that looks like a machine")

	_, partErr := os.Stat(filepath.Join(destination, testPackFile+".part"))
	str.True(t, os.IsNotExist(partErr), "and not a scratch file either")
}

func TestPullFileKeepsWhatItCanVerify(t *testing.T) {
	node := newFakeNode(t)
	node.pack = []byte("bytes the node is serving")
	node.checksum = checksumOf(node.pack)

	provider := providerFor(t, node)
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	destination := t.TempDir()

	str.NoError(t, provider.PullFile(testCtx(), "", testPackFile, destination))

	content, err := os.ReadFile(filepath.Join(destination, testPackFile))
	str.NoError(t, err)
	str.Equal(t, string(node.pack), string(content))

	info, err := os.Stat(filepath.Join(destination, testPackFile))
	str.NoError(t, err)
	str.EqualValues(t, 0640, info.Mode().Perm())
}

// The endpoints always set the checksum header. A response without it did not come
// from them, and downloading a machine image from something that is not the catalog
// node is how a host ends up importing something it did not choose.
func TestPullFileRefusesAnUnvouchedDownload(t *testing.T) {
	node := newFakeNode(t)
	node.pack = []byte("bytes")
	node.noHash = true

	provider := providerFor(t, node)
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	str.Error(t, provider.PullFile(testCtx(), "", testPackFile, t.TempDir()))
}

func TestMemoryFetchIsBounded(t *testing.T) {
	node := newFakeNode(t)
	node.meta = []byte(strings.Repeat("x", int(maxMemoryFetch)+1))

	provider := providerFor(t, node)
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	_, err := provider.PullFileToMemory(testCtx(), "", testMetaFile)
	str.Error(t, err, "a metadata fetch that reads a pack into RAM is an out-of-memory kill waiting to happen")
}

func TestPushDeclaresTheChecksumBeforeTheBytes(t *testing.T) {
	node := newFakeNode(t)
	provider := providerFor(t, node)
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	source := t.TempDir()
	str.NoError(t, os.WriteFile(filepath.Join(source, testPackFile), []byte("pack bytes"), 0640))

	str.NoError(t, provider.PushFile(testCtx(), source, "ignored/path", testPackFile))

	request := node.last(t)
	str.Equal(t, http.MethodPut, request.Method)
	str.Equal(t, "/api/v1/catalog/local/ubuntu-2204/1.0.0/amd64/pack", request.URL.Path)
	str.Equal(t, checksumOf([]byte("pack bytes")), request.Header.Get(constants.CatalogLocalHTTPChecksumHeader))
	str.Equal(t, "pack bytes", node.lastBody(t))
	str.Equal(t, base64.StdEncoding.EncodeToString([]byte(testKey)), request.Header.Get("X-Api-Key"))
}

func TestPushReportsWhatTheNodeSaid(t *testing.T) {
	node := newFakeNode(t)
	node.status = http.StatusConflict
	node.statusBody = "catalog manifest must be registered before its artifacts can be uploaded"

	provider := providerFor(t, node)
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	source := t.TempDir()
	str.NoError(t, os.WriteFile(filepath.Join(source, testPackFile), []byte("pack bytes"), 0640))

	err := provider.PushFile(testCtx(), source, "", testPackFile)
	str.Error(t, err)
	str.Contains(t, err.Error(), "409", "a push that dies on a policy refusal has to say which one")
	str.Contains(t, err.Error(), "registered")
}

// Deletion is not a storage concern here: a machine is removed by the catalog, which
// takes the row with it. A provider that deleted the bytes alone would leave a
// catalog listing a machine nothing can serve.
func TestDeletionIsLeftToTheCatalog(t *testing.T) {
	provider := providerFor(t, newFakeNode(t))
	provider.SetCatalogIdentity(testCatalog, testVersion, testArchitecture)

	str.Error(t, provider.DeleteFile(testCtx(), "", testPackFile))
	str.Error(t, provider.DeleteFolder(testCtx(), "", "folder"))
	str.NoError(t, provider.CreateFolder(testCtx(), "", "folder"), "the node creates the folder when it accepts the upload")
	str.False(t, provider.CanStream())
	str.Equal(t, "", provider.GetProviderRootPath(testCtx()))
	str.Equal(t, displayName, provider.Name(), "the service keeps one provider per name, so a shared name would have kept the directory one and dropped this")

}

func TestUploadOrderIsDeclared(t *testing.T) {
	provider := providerFor(t, newFakeNode(t))

	str.True(t, provider.UploadRequiresManifestFirst())
}

func TestProviderMetaDoesNotCarryCredentials(t *testing.T) {
	provider := providerFor(t, newFakeNode(t))

	meta := provider.GetProviderMeta(testCtx())
	str.Equal(t, providerName, meta[common.PROVIDER_VAR_NAME])

	for _, value := range meta {
		str.NotContains(t, value, "s3cr3t")
	}
}

func checksumOf(content []byte) string {
	sum := md5.Sum(content)

	return hex.EncodeToString(sum[:])
}
