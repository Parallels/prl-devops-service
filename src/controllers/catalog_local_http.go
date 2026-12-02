package controllers

// Local catalog over HTTP: the catalog node keeps machine packs in one directory
// (CATALOG_LOCAL_PATH) and lets hosts pull and push them the way they would from a
// bucket. These handlers are deliberately thin — every decision about whether a set
// of bytes may be served or stored lives in catalog/localcatalog, where it can be
// tested without an HTTP server and cannot be bypassed by another endpoint.
//
// The routes are registered only when the operator switched the feature on and named
// a directory (controllers/main.go). Absent is the whole point: an endpoint that is
// always present and always answers "no" is still an endpoint.

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/localcatalog"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/restapi"
	"github.com/Parallels/prl-devops-service/serviceprovider"

	"github.com/gorilla/mux"
)

// catalogLocalRouteBase sits under /catalog but carries a `local` segment of its own,
// so no catalog identity can ever shadow these routes or be shadowed by them.
const catalogLocalRouteBase = "/catalog/local"

// RegisterCatalogLocalHttpHandlers mounts the artifact routes. It repeats the gate
// that controllers/main.go applies, because mounting is the moment where a mistake
// becomes an exposed endpoint: the check has to be in the place that does it.
func RegisterCatalogLocalHttpHandlers(ctx basecontext.ApiContext, version string) {
	cfg := config.Get()
	if cfg == nil || !cfg.IsCatalog() {
		return
	}

	root := cfg.CatalogLocalHTTPRoot()
	if root == "" {
		return
	}

	ctx.LogInfof("Registering version %s local catalog handlers serving %s (reads need %s, writes need %s)",
		version, root, constants.PULL_CATALOG_MANIFEST_CLAIM, constants.PUSH_CATALOG_MANIFEST_CLAIM)

	artifacts := []struct {
		route    string
		download restapi.ControllerHandler
		upload   restapi.ControllerHandler
	}{
		{
			route:    catalogLocalRouteBase + "/{catalogId}/{version}/{architecture}/" + constants.CatalogLocalHTTPPackRoute,
			download: DownloadLocalCatalogPackHandler(),
			upload:   UploadLocalCatalogPackHandler(),
		},
		{
			route:    catalogLocalRouteBase + "/{catalogId}/{version}/{architecture}/" + constants.CatalogLocalHTTPMetadataRoute,
			download: DownloadLocalCatalogMetadataHandler(),
			upload:   UploadLocalCatalogMetadataHandler(),
		},
	}

	for _, entry := range artifacts {
		restapi.NewController().
			WithMethod(restapi.GET).
			WithVersion(version).
			WithPath(entry.route).
			WithRequiredClaim(constants.PULL_CATALOG_MANIFEST_CLAIM).
			WithHandler(entry.download).
			Register()

		// HEAD is registered explicitly: a host deciding whether to download a pack
		// first asks how big it is and what checksum it carries, and that must not
		// cost the transfer it is trying to avoid.
		restapi.NewController().
			WithMethod(restapi.HEAD).
			WithVersion(version).
			WithPath(entry.route).
			WithRequiredClaim(constants.PULL_CATALOG_MANIFEST_CLAIM).
			WithHandler(entry.download).
			Register()

		restapi.NewController().
			WithMethod(restapi.PUT).
			WithVersion(version).
			WithPath(entry.route).
			WithRequiredClaim(constants.PUSH_CATALOG_MANIFEST_CLAIM).
			WithHandler(entry.upload).
			Register()
	}
}

// DownloadLocalCatalogPackHandler streams a machine pack.
//
//	@Summary		Downloads a catalog machine pack
//	@Description	Streams the pack of a catalog machine stored in this node's local catalog directory.
//	@Description	The identity comes from the URL; the file is derived from it, never supplied by the caller.
//	@Tags			Catalogs
//	@Produce		octet-stream
//	@Param			catalogId		path		string	true	"Catalog ID"
//	@Param			version			path		string	true	"Version"
//	@Param			architecture	path		string	true	"Architecture"
//	@Success		200				{file}		binary
//	@Success		206				{file}		binary
//	@Failure		400				{object}	models.ApiErrorResponse
//	@Failure		401				{object}	models.OAuthErrorResponse
//	@Failure		403				{object}	models.ApiErrorResponse
//	@Failure		404				{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v1/catalog/local/{catalogId}/{version}/{architecture}/pack [get]
func DownloadLocalCatalogPackHandler() restapi.ControllerHandler {
	return serveLocalCatalogArtifact(localcatalog.ArtifactPack)
}

// DownloadLocalCatalogMetadataHandler streams a machine's metadata sidecar.
//
//	@Summary		Downloads a catalog machine metadata file
//	@Description	Streams the metadata JSON of a catalog machine stored in this node's local catalog directory.
//	@Tags			Catalogs
//	@Produce		octet-stream
//	@Param			catalogId		path		string	true	"Catalog ID"
//	@Param			version			path		string	true	"Version"
//	@Param			architecture	path		string	true	"Architecture"
//	@Success		200				{file}		binary
//	@Success		206				{file}		binary
//	@Failure		400				{object}	models.ApiErrorResponse
//	@Failure		401				{object}	models.OAuthErrorResponse
//	@Failure		403				{object}	models.ApiErrorResponse
//	@Failure		404				{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v1/catalog/local/{catalogId}/{version}/{architecture}/metadata [get]
func DownloadLocalCatalogMetadataHandler() restapi.ControllerHandler {
	return serveLocalCatalogArtifact(localcatalog.ArtifactMetadata)
}

// UploadLocalCatalogPackHandler publishes a machine pack.
//
//	@Summary		Uploads a catalog machine pack
//	@Description	Stores a machine pack in this node's local catalog directory. The manifest must be
//	@Description	registered first, and X-Package-Checksum must carry the MD5 of the bytes sent.
//	@Tags			Catalogs
//	@Accept			octet-stream
//	@Produce		json
//	@Param			catalogId			path		string	true	"Catalog ID"
//	@Param			version				path		string	true	"Version"
//	@Param			architecture		path		string	true	"Architecture"
//	@Param			X-Package-Checksum	header		string	true	"MD5 checksum of the uploaded bytes"
//	@Success		200					{object}	models.ApiCommonResponse
//	@Failure		400					{object}	models.ApiErrorResponse
//	@Failure		403					{object}	models.ApiErrorResponse
//	@Failure		409					{object}	models.ApiErrorResponse
//	@Failure		413					{object}	models.ApiErrorResponse
//	@Failure		422					{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v1/catalog/local/{catalogId}/{version}/{architecture}/pack [put]
func UploadLocalCatalogPackHandler() restapi.ControllerHandler {
	return storeLocalCatalogArtifact(localcatalog.ArtifactPack)
}

// UploadLocalCatalogMetadataHandler publishes a machine's metadata sidecar.
//
//	@Summary		Uploads a catalog machine metadata file
//	@Description	Stores the metadata JSON of a catalog machine in this node's local catalog directory.
//	@Tags			Catalogs
//	@Accept			octet-stream
//	@Produce		json
//	@Param			catalogId			path		string	true	"Catalog ID"
//	@Param			version				path		string	true	"Version"
//	@Param			architecture		path		string	true	"Architecture"
//	@Param			X-Package-Checksum	header		string	true	"MD5 checksum of the uploaded bytes"
//	@Success		200					{object}	models.ApiCommonResponse
//	@Failure		400					{object}	models.ApiErrorResponse
//	@Failure		403					{object}	models.ApiErrorResponse
//	@Failure		409					{object}	models.ApiErrorResponse
//	@Failure		413					{object}	models.ApiErrorResponse
//	@Failure		422					{object}	models.ApiErrorResponse
//	@Security		ApiKeyAuth
//	@Security		BearerAuth
//	@Router			/v1/catalog/local/{catalogId}/{version}/{architecture}/metadata [put]
func UploadLocalCatalogMetadataHandler() restapi.ControllerHandler {
	return storeLocalCatalogArtifact(localcatalog.ArtifactMetadata)
}

// serveLocalCatalogArtifact resolves the identity, then hands the file to
// http.ServeContent, which owns Range requests, conditional requests and content
// length — reimplementing any of those here would be a new place to get them wrong.
func serveLocalCatalogArtifact(artifact localcatalog.Artifact) restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)

		if !catalogLocalHasPrincipal(ctx, w) {
			return
		}

		vars := mux.Vars(r)

		service, err := newLocalCatalogService(ctx)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromErrorWithCode(err, http.StatusInternalServerError))

			return
		}

		resolved, err := service.Resolve(ctx, vars["catalogId"], vars["version"], vars["architecture"], artifact)
		if err != nil {
			returnLocalCatalogError(ctx, w, err)

			return
		}

		file, err := os.Open(resolved.FullPath)
		if err != nil {
			// The file went away between the stat and the open. Same answer as
			// "not there", because that is what it is.
			ctx.LogWarnf("catalog artifact %s became unreadable: %v", resolved.FileName, err)
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "catalog artifact not found",
				Code:    http.StatusNotFound,
			})

			return
		}
		defer file.Close()

		// JsonContentMiddlewareAdapter stamps application/json on every response, so
		// the type of a machine image has to be stated here (the precedent is
		// controllers/config.go serving text/plain).
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(resolved.FileName)))
		w.Header().Set(constants.CatalogLocalHTTPSizeHeader, fmt.Sprintf("%d", resolved.Size))

		if resolved.Checksum != "" {
			w.Header().Set(constants.CatalogLocalHTTPChecksumHeader, resolved.Checksum)
		}

		// ServeContent sets Accept-Ranges, Last-Modified and Content-Length, and
		// answers 206 for a Range — all from the stat this handler already did, so a
		// HEAD costs nothing beyond a directory lookup.
		http.ServeContent(w, r, resolved.FileName, resolved.ModTime, file)
	}
}

// storeLocalCatalogArtifact publishes bytes for an identity that already has a
// manifest row. The verification and the atomic rename are the service's job; this
// handler's job is to bound the request before reading it and to translate refusals.
func storeLocalCatalogArtifact(artifact localcatalog.Artifact) restapi.ControllerHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		ctx := GetBaseContext(r)
		defer Recover(ctx, r, w)

		if !catalogLocalHasPrincipal(ctx, w) {
			return
		}

		vars := mux.Vars(r)

		cfg := config.Get()
		if cfg == nil {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "this node is not configured to store catalog machines",
				Code:    http.StatusServiceUnavailable,
			})

			return
		}

		limit := cfg.CatalogLocalMaxUploadBytes()

		// Content-Length is required: an unbounded body cannot be refused before it
		// is read, and the only bound the HTTP stack applies is one that already
		// consumed the bytes.
		if r.ContentLength <= 0 {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: "Content-Length is required; chunked uploads are not accepted",
				Code:    http.StatusLengthRequired,
			})

			return
		}

		if limit <= 0 || r.ContentLength > limit {
			ReturnApiError(ctx, w, models.ApiErrorResponse{
				Message: fmt.Sprintf("upload of %d bytes exceeds the %d byte limit", r.ContentLength, limit),
				Code:    http.StatusRequestEntityTooLarge,
			})

			return
		}

		service, err := newLocalCatalogService(ctx)
		if err != nil {
			ReturnApiError(ctx, w, models.NewFromErrorWithCode(err, http.StatusInternalServerError))

			return
		}

		// MaxBytesReader is the belt to the declared length's braces: a client that
		// declares 1 MB and sends 10 GB is stopped by the reader, not by goodwill.
		body := http.MaxBytesReader(w, r.Body, limit)

		// The temporary name is generated, never taken from the request: it is a
		// detail of this node's write protocol, not part of the caller's contract.
		resolved, err := service.Put(ctx, vars["catalogId"], vars["version"], vars["architecture"], artifact,
			body, r.Header.Get(constants.CatalogLocalHTTPChecksumHeader), r.ContentLength, ctx.GetRequestId())
		if err != nil {
			returnLocalCatalogError(ctx, w, err)

			return
		}

		w.Header().Set(constants.CatalogLocalHTTPSizeHeader, fmt.Sprintf("%d", resolved.Size))
		if resolved.Checksum != "" {
			w.Header().Set(constants.CatalogLocalHTTPChecksumHeader, resolved.Checksum)
		}

		ReturnApiCommonResponseWithCode(w, http.StatusOK)
	}
}

// newLocalCatalogService builds the authority for one request. The database handle is
// taken per request the way every other handler takes it, so registration never
// depends on the database already being connected.
func newLocalCatalogService(ctx basecontext.ApiContext) (*localcatalog.Service, error) {
	dbService, err := serviceprovider.GetDatabaseService(ctx)
	if err != nil {
		return nil, err
	}

	cfg := config.Get()
	if cfg == nil {
		return nil, fmt.Errorf("configuration is not available")
	}

	return localcatalog.New(dbService, cfg.CatalogLocalHTTPRoot(), cfg.CatalogLocalMaxUploadBytes())
}

// catalogLocalHasPrincipal enforces that the request belongs to an account.
//
// The claim check is not enough on its own: the API-key middleware validates claims
// only for keys that carry a user id, so a legacy key with no account attached would
// satisfy the claim requirement and move fifty gigabytes. What gates a machine image
// has to be an identity, not just a capability.
func catalogLocalHasPrincipal(ctx basecontext.ApiContext, w http.ResponseWriter) bool {
	authorizationContext := ctx.GetAuthorizationContext()
	if authorizationContext == nil || authorizationContext.User == nil {
		ReturnApiError(ctx, w, models.ApiErrorResponse{
			Message: "this request is not bound to an account, and catalog artifacts are only served to one",
			Code:    http.StatusForbidden,
		})

		return false
	}

	return true
}

// returnLocalCatalogError is the single place a local-catalog refusal becomes a
// status, so the endpoint's contract lives in one table rather than scattered through
// the handlers.
func returnLocalCatalogError(ctx basecontext.ApiContext, w http.ResponseWriter, err error) {
	status, message := localCatalogStatus(err)

	if status >= http.StatusInternalServerError {
		ctx.LogErrorf("local catalog request failed: %v", err)
	}

	ReturnApiError(ctx, w, models.ApiErrorResponse{
		Message: message,
		Code:    status,
	})
}

func localCatalogStatus(err error) (int, string) {
	// errors.Is, not a comparison: the service wraps these sentinels with the detail
	// an operator needs (which checksum arrived, how far over the cap), and an
	// equality switch would quietly turn every detailed refusal into a 500.
	switch {
	case errors.Is(err, localcatalog.ErrTainted):
		// Parity with /download, which answers 400 for a quarantined manifest.
		return http.StatusBadRequest, "catalog manifest is tainted"
	case errors.Is(err, localcatalog.ErrRevoked):
		return http.StatusForbidden, "catalog manifest is revoked"
	case errors.Is(err, localcatalog.ErrNotFound):
		// Also the answer when a row points outside the served directory: the
		// difference would say something about this node's filesystem.
		return http.StatusNotFound, "catalog artifact not found"
	case errors.Is(err, localcatalog.ErrInvalidIdentity), errors.Is(err, localcatalog.ErrChecksumMissing),
		errors.Is(err, localcatalog.ErrEmptyUpload):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, localcatalog.ErrNoManifest):
		// The manifest is registered by the catalog API, not by pushing bytes at a
		// folder: the row is what makes an artifact listable, pullable and deletable.
		return http.StatusConflict, "catalog manifest must be registered before its artifacts can be uploaded"
	case errors.Is(err, localcatalog.ErrNameMismatch):
		return http.StatusConflict, "catalog manifest file names do not match its identity"
	case errors.Is(err, localcatalog.ErrTooLarge):
		return http.StatusRequestEntityTooLarge, err.Error()
	case errors.Is(err, localcatalog.ErrChecksumMismatch):
		return http.StatusUnprocessableEntity, err.Error()
	case errors.Is(err, localcatalog.ErrNoSpace):
		return http.StatusInsufficientStorage, err.Error()
	case errors.Is(err, localcatalog.ErrNoRoot):
		return http.StatusServiceUnavailable, "this node is not configured to store catalog machines"
	default:
		return http.StatusInternalServerError, err.Error()
	}
}
