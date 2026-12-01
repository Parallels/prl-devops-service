package localhttp

// HTTP provider: catalog machines that live behind another node's catalog endpoints.
//
// It is the twin of providers/local — same provider name, same connection shape, one
// difference that matters: the bytes are not on this disk, so they arrive over the
// endpoints this repository serves under /catalog/local. That makes it the transport
// with which the serving code can be tested end to end, which is the reason the
// feature exists.
//
// Two rules shape everything below. The first is that a manifest row's Path is not
// allowed to choose which directory on a remote machine gets read: artifacts are
// addressed by the identity the catalog hands the provider, never by the path in the
// row. The second is that credentials go in the X-Api-Key header and nowhere else, so
// they never end up in a URL, an access log, or an error message.

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/common"
	"github.com/Parallels/prl-devops-service/catalog/models"
	"github.com/Parallels/prl-devops-service/constants"

	"github.com/cjlapao/common-go/helper/http_helper"
)

const providerName = constants.LocalStorageProviderType

// displayName is what the provider reports about itself, and it is deliberately not
// providerName.
//
// CatalogManifestService.AddRemoteService keeps one provider per name, so a second
// provider calling itself local-storage would simply never be registered — the
// directory transport would keep the name and the HTTP transport would silently not
// exist. The connection string still says provider=local-storage, because that is what
// the operator writes and what the node calls itself; only the identity the service
// deduplicates on has to differ.
const displayName = constants.LocalStorageProviderType + "-http"

const (
	// catalogPathVariable is the directory provider's key. Its presence in a connection
	// is how that provider is told apart from this one — see namesDirectory.
	catalogPathVariable = "catalog_path"

	// apiVersion has to agree with the version the listener registers in
	// startup/api.go. It is a literal here because a provider that reached into the
	// config singleton could not be constructed by a test that is not the whole node.
	apiVersion = "v1"

	// responseHeaderTimeout catches a node that accepts the connection and then says
	// nothing. It is deliberately not a whole-request timeout: a pack is tens of
	// gigabytes and the body is allowed to take as long as it takes.
	responseHeaderTimeout = 90 * time.Second

	// maxMemoryFetch bounds PullFileToMemory. Metadata is a small JSON sidecar; a
	// pack asked for this way is a mistake worth refusing rather than a request to
	// read an image into RAM.
	maxMemoryFetch int64 = 0.5 * 1024 * 1024

	fileMode os.FileMode = 0640

	// directoryMode matches what the node itself creates: a catalog directory is not
	// world-writable, because whoever can write it can decide what every host pulls.
	directoryMode os.FileMode = 0750

	// errorBodySnippet bounds how much of an unexpected body goes into an error, and
	// so into logs and into the event stream.
	errorBodySnippet = 512
)

// HttpProviderConfig is the parsed connection. BaseURL never contains credentials and
// ApiKey is never printed: both are true of SafeString and of every error below.
type HttpProviderConfig struct {
	BaseURL string
	ApiKey  string
}

// HttpProvider is one instance per job, like the other providers: JobId and the
// current action are per-operation state on a value that lives in the service's
// provider list, so they are guarded.
type HttpProvider struct {
	Config HttpProviderConfig

	client *http.Client

	stateMutex    sync.RWMutex
	JobId         string
	currentAction string

	identityMutex sync.RWMutex
	catalogID     string
	version       string
	architecture  string
}

func NewLocalHttpProvider() *HttpProvider {
	// A copy of the default transport rather than the default one: the pool settings
	// and proxy handling that the rest of the node relies on are kept, and
	// transparent gzip is turned off. A gzipped body would change the bytes the
	// checksum was taken over, which is the one thing this provider promises.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true

	return &HttpProvider{
		// No client Timeout: the header timeout on the transport is what catches a
		// dead node, and a fifty gigabyte pack must be allowed to finish.
		client: &http.Client{Transport: transport},
	}
}

func (s *HttpProvider) Name() string {
	return displayName
}

// CanStream is false. Streaming would mean the node writing the pack hands the bytes
// straight to their final consumer; here the bytes cross a network and are verified
// against a checksum, and a verified file cannot be handed onwards while it is still
// being read.
func (s *HttpProvider) CanStream() bool {
	return false
}

func (s *HttpProvider) SetJobId(jobId string) {
	s.stateMutex.Lock()
	defer s.stateMutex.Unlock()

	s.JobId = jobId
}

func (s *HttpProvider) SetCurrentAction(action string) {
	s.stateMutex.Lock()
	defer s.stateMutex.Unlock()

	s.currentAction = action
}

func (s *HttpProvider) GetProviderMeta(ctx basecontext.ApiContext) map[string]string {
	return map[string]string{
		common.PROVIDER_VAR_NAME: providerName,
		"endpoint":               s.Config.BaseURL,
	}
}

// GetProviderRootPath is empty on purpose. The node's directory is not this provider's
// business, and a provider that reports a root invites callers to build paths under
// it — which is exactly the thing the identity replaces.
func (s *HttpProvider) GetProviderRootPath(ctx basecontext.ApiContext) string {
	return ""
}

// SetCatalogIdentity is the whole of how this provider knows what to ask the node for.
// Until it has been called, no request is made.
func (s *HttpProvider) SetCatalogIdentity(catalogID, version, architecture string) {
	s.identityMutex.Lock()
	defer s.identityMutex.Unlock()

	s.catalogID = strings.TrimSpace(catalogID)
	s.version = strings.TrimSpace(version)
	s.architecture = strings.TrimSpace(architecture)
}

// UploadRequiresManifestFirst is true: the endpoints answer 409 to bytes for a machine
// with no row, because an unregistered artifact cannot be listed, pulled or deleted.
func (s *HttpProvider) UploadRequiresManifestFirst() bool {
	return true
}

func (s *HttpProvider) Check(ctx basecontext.ApiContext, connection string) (bool, error) {
	provider := &models.CatalogManifestProvider{}
	if err := provider.Parse(connection); err != nil {
		return false, err
	}

	// The same provider name as the directory provider: what separates them is which
	// half of the connection the operator filled in. An empty host is the directory
	// provider's, and saying so here is what stops both of them claiming it.
	if !strings.EqualFold(strings.TrimSpace(provider.Type), providerName) || strings.TrimSpace(provider.Host) == "" {
		return false, nil
	}

	// A connection that also names a directory is the directory provider's even though
	// it carries a host, and this has to be said out loud: a PDFile puts the catalog
	// endpoint in the host whatever it meant, so a host is not evidence that anybody
	// asked for a node. Whoever wrote catalog_path= asked for a directory.
	if namesDirectory(provider) {
		return false, nil
	}

	baseURL, apiKey, err := endpoint(provider)
	if err != nil {
		ctx.LogWarnf("%s connection is not usable: %v", providerName, err)

		return false, nil
	}

	s.Config = HttpProviderConfig{BaseURL: baseURL, ApiKey: apiKey}

	return true, nil
}

// endpoint splits a connection into where to ask and who to ask as.
//
// Credentials are taken out of the host rather than left in it: a URL with a password
// in it is a URL that gets logged, and this one would be logged by the HTTP stack
// itself. The connection parser has already done that taking-apart and parked the
// credentials in Username, which is where they are read from; the split below is for a
// provider value that was filled in by hand.
func endpoint(provider *models.CatalogManifestProvider) (string, string, error) {
	host := strings.TrimSpace(provider.Host)
	apiKey := strings.TrimSpace(provider.ApiKey)

	if credentials := strings.TrimSpace(provider.Username); credentials != "" {
		if apiKey != "" && apiKey != credentials {
			return "", "", fmt.Errorf("connection carries credentials in two places, and only one of them can be sent")
		}

		apiKey = credentials

		if password := strings.TrimSpace(provider.Password); password != "" && !strings.Contains(apiKey, ":") {
			apiKey = apiKey + ":" + password
		}
	}

	if index := strings.LastIndex(host, "@"); index >= 0 {
		host = host[index+1:]
	}

	host = strings.TrimSuffix(host, "/")
	if host == "" {
		return "", "", fmt.Errorf("connection names no host to download from")
	}

	if !strings.Contains(host, "://") {
		if provider.Port != "" && !strings.Contains(host, ":") {
			host = host + ":" + strings.TrimSpace(provider.Port)
		}

		host = "http://" + host
	}

	if !strings.HasPrefix(host, "http://") && !strings.HasPrefix(host, "https://") {
		return "", "", fmt.Errorf("host is not an http endpoint")
	}

	return host, apiKey, nil
}

// namesDirectory reports whether the connection names a directory on disk. Parse parks
// anything it does not recognise in Meta, which is where this looks: the key is the
// operator's text, so it is compared the way an operator writes it rather than the way it
// happened to be typed.
func namesDirectory(provider *models.CatalogManifestProvider) bool {
	for key := range provider.Meta {
		if strings.EqualFold(strings.TrimSpace(key), catalogPathVariable) {
			return true
		}
	}

	return false
}

// artifactURL is the only URL this provider builds. Note what is missing from it: the
// path a manifest row carries. A caller of these endpoints asks for a machine by its
// identity, and the node decides where those bytes live.
func (s *HttpProvider) artifactURL(fileName string) (string, error) {
	s.identityMutex.RLock()
	catalogID, version, architecture := s.catalogID, s.version, s.architecture
	s.identityMutex.RUnlock()

	if catalogID == "" || version == "" || architecture == "" {
		return "", fmt.Errorf("no catalog identity has been set for this %s provider; refusing to ask a node for bytes it cannot name", providerName)
	}

	if !common.IsSafeBasename(fileName) {
		return "", fmt.Errorf("%w: %q", common.ErrUnsafeName, fileName)
	}

	return s.Config.BaseURL + http_helper.JoinUrl(
		constants.DEFAULT_API_PREFIX,
		apiVersion,
		"catalog",
		"local",
		catalogID,
		version,
		architecture,
		artifactRoute(fileName),
	), nil
}

// artifactRoute is how a file name becomes one of the two things the endpoints serve.
// The name chooses the route; the node never takes a path from this side.
func artifactRoute(fileName string) string {
	if strings.HasSuffix(strings.ToLower(fileName), ".meta") {
		return constants.CatalogLocalHTTPMetadataRoute
	}

	return constants.CatalogLocalHTTPPackRoute
}

func (s *HttpProvider) newRequest(ctx basecontext.ApiContext, method, url string, body io.Reader, contentLength int64) (*http.Request, error) {
	if s.Config.BaseURL == "" {
		return nil, fmt.Errorf("no endpoint has been checked for this %s provider", providerName)
	}

	request, err := http.NewRequestWithContext(ctx.Context(), method, url, body)
	if err != nil {
		return nil, err
	}

	if contentLength > 0 {
		request.ContentLength = contentLength
	}

	// The credential travels in a header. A URL that carried it would appear in the
	// node's access log, in any proxy in between, and in the error text of a failed
	// request — all of which outlive the job that made it.
	if s.Config.ApiKey != "" {
		request.Header.Set("X-Api-Key", apiKeyHeader(s.Config.ApiKey))
	}

	return request, nil
}

// apiKeyHeader is the credential in the shape the node expects.
//
// The convention in this repo is that an API key value *is* the header value: the http
// client sets X-Api-Key verbatim from whatever a connection carried, and creating a key
// hands back an "encoded" field for exactly that use. So a credential that already
// decodes to "key:secret" goes out as it arrived. Encoding it a second time is what made
// a node answer "API key must be in format base64(key:secret)" to a perfectly good key.
//
// A credential that is not yet encoded — the plain "key:secret" a connection carries, or
// a username and password re-joined above — is encoded once here. The two are told apart
// by the colon: ":" is not in the base64 alphabet, so a value that survives decoding and
// contains one cannot be a raw key.
func apiKeyHeader(credential string) string {
	if decoded, err := base64.StdEncoding.DecodeString(credential); err == nil && strings.Contains(string(decoded), ":") {
		return credential
	}

	return base64.StdEncoding.EncodeToString([]byte(credential))
}

// answer reports what the node said, with enough of the body to act on and not enough
// to flood a log with.
func answer(response *http.Response) string {
	snippet, _ := io.ReadAll(io.LimitReader(response.Body, errorBodySnippet))

	message := fmt.Sprintf("the catalog node answered %d: %s", response.StatusCode, strings.TrimSpace(string(snippet)))
	if response.StatusCode == http.StatusUnauthorized {
		// The node takes one kind of credential, and the shape a PDFile carries is easy
		// to get wrong: an API key is not a user, and no amount of retrying makes one
		// of the other. Say which one these endpoints answer to.
		message += "; these endpoints authenticate with an API key of that node (the value the" +
			" API returns as \"encoded\" when the key is created), not with a username and password"
	}

	return message
}

// FileChecksum asks the node what it thinks the bytes are. The node publishes the
// checksum of a published artifact; anything else gets a value that is stable for what
// is stored and plainly says where it came from, because a checksum invented by a
// download is worse than one that is obviously not from the sidecar.
func (s *HttpProvider) jobId() string {
	s.stateMutex.RLock()
	defer s.stateMutex.RUnlock()

	return s.JobId
}

func (s *HttpProvider) currentActionName() string {
	s.stateMutex.RLock()
	defer s.stateMutex.RUnlock()

	return s.currentAction
}
