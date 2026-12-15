package controllers

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/Parallels/prl-devops-service/constants"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/mappers"
	"github.com/Parallels/prl-devops-service/models"
)

// isInternalClient reports whether the request carries the header the service's own internal
// HTTP client sets on requests it makes on the service's behalf. A request with it may see the
// clear value of a stored catalog manager credential in the response; anything else gets the
// masked shape, which is what a browser or third-party client sees. The header is opt-in and
// only ever names the caller, never the credential.
func isInternalClient(r *http.Request) bool {
	if r == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get(constants.INTERNAL_API_CLIENT)), "true")
}

// internalCatalogManagerResponse is ToCatalogManagerResponse with the credential values opened
// with this node's own key, for requesters that asked with the internal header. The clear values
// are returned exactly once, in the single GET response for this manager; the list response keeps
// the masked shape regardless of the header, because one call returning every credential of every
// manager would turn the list endpoint into a credential dump.
//
// It never returns a value it could not open. A credential this node cannot decrypt is reported
// as an error, never as ciphertext, never as a mask: a mask in the internal response would look
// exactly like a real credential to a caller that reads it as one.
func internalCatalogManagerResponse(mgr *data_models.CatalogManager) (*models.CatalogManager, error) {
	resp := mappers.ToCatalogManagerResponse(mgr)
	if resp == nil {
		return nil, nil
	}
	if mgr.Username != "" {
		resp.Username = mgr.Username
	}
	password, apiKey, err := decryptCatalogManagerCredentials(*mgr)
	if err != nil {
		return nil, fmt.Errorf("opening catalog manager %s credentials: %w", resp.ID, err)
	}
	if mgr.Password != "" {
		resp.Password = password
	}
	if mgr.ApiKey != "" {
		resp.ApiKey = apiKey
	}
	return resp, nil
}
