package tests

// The point of the local transport self-test is that it needs nothing: no bucket, no
// credentials, no operator configuration, no second process. That is exactly the property
// worth having a test for, because the moment it quietly starts needing something it stops
// being the check that runs on every developer's laptop.

import (
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
)

func TestLocalCatalogProvidersSelfTest(t *testing.T) {
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	if err := TestLocalCatalogProviders(ctx); err != nil {
		t.Fatalf("the local catalog transports must pass their contract with nothing configured: %v", err)
	}
}
