package mappers

import (
	"fmt"

	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/security"
	"github.com/Parallels/prl-devops-service/security/credentialkey"
)

// ToCatalogManagerResponse never returns a credential. A stored username, password or API key is shown as a
// mask so a client can tell one is set; the real values only ever leave the service toward the catalog
// manager they belong to (controllers.getCatalogManagerAuthorizer), never in an API response.
func ToCatalogManagerResponse(mgr *data_models.CatalogManager) *models.CatalogManager {
	if mgr == nil {
		return nil
	}

	res := &models.CatalogManager{
		ID:                   mgr.ID,
		Name:                 mgr.Name,
		URL:                  mgr.URL,
		Internal:             mgr.Internal,
		Active:               mgr.Active,
		AuthenticationMethod: mgr.AuthenticationMethod,
		Global:               mgr.Global,
		RequiredClaims:       mgr.RequiredClaims,
		OwnerID:              mgr.OwnerID,
		CreatedAt:            mgr.CreatedAt,
		UpdatedAt:            mgr.UpdatedAt,
	}

	if mgr.Username != "" {
		res.Username = "********"
	}
	if mgr.Password != "" {
		res.Password = "********"
	}
	if mgr.ApiKey != "" {
		res.ApiKey = "********"
	}

	return res
}

func ToCatalogManagerResponseList(mgrs []data_models.CatalogManager) []models.CatalogManager {
	res := make([]models.CatalogManager, 0, len(mgrs))
	for _, m := range mgrs {
		res = append(res, *ToCatalogManagerResponse(&m))
	}
	return res
}

// sealCatalogManagerSecret encrypts one credential for storage. An empty input is not a credential.
// With a key, any encryption failure is an error: a credential is never silently dropped or downgraded.
// Without a key it is stored as given, as earlier versions did.
func sealCatalogManagerSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	key := credentialkey.Key()
	if key == "" {
		return plain, nil // no ENCRYPTION_PRIVATE_KEY: stored unencrypted, as before
	}
	sealed, err := security.EncryptStringToText(key, plain)
	if err != nil {
		return "", fmt.Errorf("encrypting catalog manager credential: %w", err)
	}
	return sealed, nil
}

func FromCatalogManagerRequest(req *models.CatalogManagerRequest) (*data_models.CatalogManager, error) {
	if req == nil {
		return nil, nil
	}

	res := &data_models.CatalogManager{
		ID:                   helpers.GenerateId(),
		Name:                 req.Name,
		URL:                  req.URL,
		Internal:             req.Internal,
		Active:               req.Active,
		AuthenticationMethod: req.AuthenticationMethod,
		Username:             req.Username,
		Global:               req.Global,
		RequiredClaims:       req.RequiredClaims,
	}

	var err error
	if res.Password, err = sealCatalogManagerSecret(req.Password); err != nil {
		return nil, err
	}
	if res.ApiKey, err = sealCatalogManagerSecret(req.ApiKey); err != nil {
		return nil, err
	}

	return res, nil
}

// UpdateCatalogManagerFromRequest applies req to mgr. Credentials are only replaced when the request carries
// them (a normal update must not wipe them); when it does, they are stored encrypted or the update fails and
// mgr keeps its previous credentials.
func UpdateCatalogManagerFromRequest(mgr *data_models.CatalogManager, req *models.CatalogManagerRequest) error {
	if mgr == nil || req == nil {
		return nil
	}

	password, err := sealCatalogManagerSecret(req.Password)
	if err != nil {
		return err
	}
	apiKey, err := sealCatalogManagerSecret(req.ApiKey)
	if err != nil {
		return err
	}

	mgr.Name = req.Name
	mgr.URL = req.URL
	mgr.Internal = req.Internal
	mgr.Active = req.Active
	mgr.AuthenticationMethod = req.AuthenticationMethod
	mgr.Username = req.Username
	mgr.Global = req.Global
	mgr.RequiredClaims = req.RequiredClaims
	if password != "" {
		mgr.Password = password
	}
	if apiKey != "" {
		mgr.ApiKey = apiKey
	}

	return nil
}
