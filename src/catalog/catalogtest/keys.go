package catalogtest

// Who is allowed to ask. An API key here is a real row pointing at a real account with
// real claims, because the behaviours worth testing — a key that belongs to nobody, a key
// whose account lacks the claim — are the ones a mock would paper over.

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/constants"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/helpers"
)

func (h *Harness) Connection() string {
	return h.connection(h.assigned)
}

// UnassignedConnection authenticates, but to nobody.
func (h *Harness) UnassignedConnection() string {
	return h.connection(h.unassigned)
}

// UnclaimedConnection belongs to an account that has no catalog claims. It is the
// difference between "the caller is a stranger" and "the caller is known and not
// allowed here", which the endpoints answer differently.
func (h *Harness) UnclaimedConnection() string {
	return h.connection(h.UnclaimedAPIKey())
}

// UnclaimedAPIKey is the key of an account with no catalog claims, for a test that
// sends the header itself rather than going through a provider.
func (h *Harness) UnclaimedAPIKey() string {
	h.t.Helper()

	return h.seedKey("unclaimed", "catalog-unclaimed-user")
}

// UnassignedAPIKey is a key that authenticates to nobody, for the same reason.
func (h *Harness) UnassignedAPIKey() string {
	return h.unassigned
}

func (h *Harness) connection(key string) string {
	return fmt.Sprintf("provider=%s;host=%s@%s", constants.LocalStorageProviderType, key, strings.TrimPrefix(h.server.URL, "http://"))
}

// APIKey is the raw header value for an assigned key, for tests that build their own
// requests.
func (h *Harness) APIKey() string {
	return h.assigned
}

// Server is the httptest server, for the rare test that needs its URL directly.

func (h *Harness) seedKey(prefix, account string, claims ...string) string {
	h.t.Helper()

	name := prefix + "-key-" + helpers.GenerateId()
	secret := helpers.GenerateId()

	if len(secret) > 40 {
		secret = secret[:40]
	}

	userID := ""

	if account != "" {
		userID = h.seedUser(account, claims...)
	}

	key := data_models.ApiKey{
		// The JSON engine refuses a key whose ID collides, and it does not mint one
		// on creation: two keys with an empty ID are the same key to it.
		ID:        name,
		Name:      name,
		Key:       name,
		Secret:    secret,
		UserID:    userID,
		Type:      "internal",
		ExpiresAt: time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339Nano),
	}

	created, err := h.db.CreateApiKey(h.dbCtx, key)
	if err != nil {
		h.t.Fatalf("seed api key: %v", err)
	}

	return created.Name + ":" + secret
}

// encodeKey is the one place a credential is encoded for the wire. A connection string
// and the harness's own helpers carry it as an operator would type it; the header the
// node validates is base64 of that. Doing the encoding in two places is how a key ends
// up encoded twice, which the node reports as a malformed key.
func encodeKey(credential string) string {
	return base64.StdEncoding.EncodeToString([]byte(credential))
}

const testUserName = "catalog-test-user"

// seedUser creates the account a key is bound to: a role carrying the named claims,
// and a user holding both the role and the claims, which is how a deployment that
// works ends up shaped.
func (h *Harness) seedUser(name string, claimNames ...string) string {
	h.t.Helper()

	claims := []data_models.Claim{}

	for _, claimName := range claimNames {
		if existing, err := h.db.GetClaim(h.dbCtx, claimName); err == nil && existing != nil {
			claims = append(claims, *existing)

			continue
		}

		claim, err := h.db.CreateClaim(h.dbCtx, data_models.Claim{
			Name:  claimName,
			Group: constants.ClaimGroupCatalog,
		})
		if err != nil {
			h.t.Fatalf("seed claim %s: %v", claimName, err)
		}

		claims = append(claims, *claim)
	}

	// A user created with no claims at all makes the engine load the deployment's
	// default claims, which this database has never seen. An account that holds a
	// claim and not the catalog ones is both well-formed and the honest version of
	// the question: it is not an account with nothing, it is an account that is not
	// allowed here.
	if len(claims) == 0 {
		claim, err := h.db.CreateClaim(h.dbCtx, data_models.Claim{
			Name:  "catalog-test-without-claims",
			Group: constants.ClaimGroupCatalog,
		})
		if err != nil {
			h.t.Fatalf("seed the unrelated claim: %v", err)
		}

		claims = append(claims, *claim)
	}

	roleName := helpers.NormalizeStringUpper(name + "-role")

	role, err := h.db.GetRole(h.dbCtx, roleName)
	if err != nil || role == nil {
		role, err = h.db.CreateRole(h.dbCtx, data_models.Role{
			Name:   roleName,
			Claims: claims,
		})
		if err != nil {
			h.t.Fatalf("seed role %s: %v", roleName, err)
		}
	}

	user, err := h.db.GetUser(h.dbCtx, name)
	if err == nil && user != nil {
		return user.ID
	}

	created, err := h.db.CreateUser(h.dbCtx, data_models.User{
		Username: name,
		Name:     name,
		Email:    name + "@example.invalid",
		Roles:    []data_models.Role{*role},
		Claims:   claims,
	})
	if err != nil {
		h.t.Fatalf("seed user %s: %v", name, err)
	}

	return created.ID
}
