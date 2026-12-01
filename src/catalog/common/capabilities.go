package common

// Optional capabilities that a storage provider may implement.
//
// The provider set is a slice of interfaces.RemoteStorageService, and the catalog
// service holds that slice. Adding a method to the interface would mean touching the
// five existing providers, each with its own credentials and quirks, to answer a
// question that only one of them can meaningfully answer. So the question is asked by
// assertion instead: a provider that knows more about itself says so, and callers ask
// politely and carry on when the answer does not come.

// CatalogIdentityAware is implemented by providers that cannot locate an artifact from
// a path alone.
//
// A path is whatever a manifest row says it is, and a provider that talks to another
// machine should not be able to be told by that row which directory on the remote
// disk to reach into. Those providers address artifacts by the triple that identifies
// the machine — catalog id, version, architecture — and the catalog tells them that
// triple once, here, before the first request.
type CatalogIdentityAware interface {
	SetCatalogIdentity(catalogID, version, architecture string)
}

// UploadOrderAware is implemented by providers whose upload cannot be the first thing
// that exists for a machine.
//
// A directory provider is happy to receive the bytes and have the row catch up; the
// HTTP endpoints answer 409 to bytes that arrive for a machine nobody registered,
// because an unregistered artifact is invisible to the catalog and undeletable. Push
// asks this before it writes anything and registers the manifest first when told to.
type UploadOrderAware interface {
	UploadRequiresManifestFirst() bool
}

// SetCatalogIdentity hands the machine's identity to a provider that wants it. It
// returns whether the provider accepted it, so a caller can log the difference
// without knowing which provider it is holding.
func SetCatalogIdentity(storage interface{}, catalogID, version, architecture string) bool {
	if storage == nil {
		return false
	}

	aware, ok := storage.(CatalogIdentityAware)
	if !ok {
		return false
	}

	aware.SetCatalogIdentity(catalogID, version, architecture)

	return true
}

// RequiresManifestFirst reports whether a provider refuses bytes for a machine it has
// no row for. Providers that do not say otherwise are treated as the tolerant kind
// they have always been.
func RequiresManifestFirst(storage interface{}) bool {
	if storage == nil {
		return false
	}

	aware, ok := storage.(UploadOrderAware)
	if !ok {
		return false
	}

	return aware.UploadRequiresManifestFirst()
}
