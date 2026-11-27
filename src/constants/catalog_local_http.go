package constants

// Local catalog served over HTTP. A catalog node keeps machine images in one
// directory on its own disk and lets hosts pull and push them over HTTP, the way
// they would from a bucket — for a lab, an air-gapped network or CI, where there
// is no object store to point at.
//
// Getter shape: config/catalog_local_http.go. All three are read while the
// listener is building its routes, so all three are RequiresRestart in the
// settings catalog: a live process cannot gain or lose endpoints.

const (
	// CatalogLocalHTTPEnabledEnvVar is the whole feature's switch. Off — which is
	// the default — the routes are not registered at all, rather than registered
	// and refusing: an endpoint that always answers "no" is still an endpoint,
	// still enumerable, and still a thing that has to stay correct forever.
	CatalogLocalHTTPEnabledEnvVar = "CATALOG_LOCAL_HTTP_ENABLED"

	// CatalogLocalPathEnvVar is the one directory machine packs live in, and the
	// only one the endpoints serve from. The operator chooses it; a client's
	// connection string never does. No default — guessing "$(cwd)/catalog" is how
	// the previous local provider ended up serving a directory nobody intended.
	CatalogLocalPathEnvVar = "CATALOG_LOCAL_PATH"

	// CatalogLocalMaxUploadMBEnvVar bounds a single upload. The HTTP stack puts no
	// limit of its own on a request body, so this is the only bound there is.
	// Expressed in megabytes rather than bytes because the value an operator types
	// is a pack size, not a magnitude: a *_BYTES key invites a six-order mistake.
	CatalogLocalMaxUploadMBEnvVar = "CATALOG_LOCAL_MAX_UPLOAD_MB"
)

const (
	// DefaultCatalogLocalHTTPEnabled is off so that upgrading changes nothing
	// until an operator decides this node should serve images.
	DefaultCatalogLocalHTTPEnabled = false

	// DefaultCatalogLocalMaxUploadMB is 50 GiB: above the largest pack anyone
	// pushes today, below the size at which one request can fill a volume.
	DefaultCatalogLocalMaxUploadMB = 51200

	// MaxCatalogLocalMaxUploadMB is 1 TiB. Past that an operator means something
	// other than "accept uploads this large" — object storage does that.
	MaxCatalogLocalMaxUploadMB = 1024 * 1024
)

// Route segments and headers of the two artifact routes. They are constants
// because the client provider and the server must not be able to drift apart on
// what a URL and a checksum header are called.
const (
	CatalogLocalHTTPPackRoute     = "pack"
	CatalogLocalHTTPMetadataRoute = "metadata"

	CatalogLocalHTTPChecksumHeader = "X-Package-Checksum"
	CatalogLocalHTTPSizeHeader     = "X-Package-Size"

	// LocalStorageProviderType is the catalog provider family these endpoints
	// serve. Two providers share the family and the connection string says which
	// is meant: `catalog_path=` is the same-node filesystem provider, `host=` is
	// the HTTP one.
	LocalStorageProviderType = "local-storage"
)
