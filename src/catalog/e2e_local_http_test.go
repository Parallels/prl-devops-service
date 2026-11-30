package catalog_test

// End to end over the two transports the catalog uses for the same bytes: the directory
// a node reads from disk, and the endpoints another node reads them from. Both must
// answer a pull the same way, because the host pulling cannot tell which one it got and
// neither of them is allowed to be the one that quietly returns different bytes.
//
// This is the test the feature was built to make possible: before these endpoints, the
// only way to exercise a pull over HTTP was against somebody's object store.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog"
	"github.com/Parallels/prl-devops-service/catalog/catalogtest"
	"github.com/Parallels/prl-devops-service/catalog/common"
	"github.com/Parallels/prl-devops-service/catalog/interfaces"
	"github.com/Parallels/prl-devops-service/catalog/providers/localhttp"
	"github.com/Parallels/prl-devops-service/catalog/tester"

	str "github.com/stretchr/testify/require"
)

const (
	e2ePackBytes   = "a pack is a compressed machine and a checksum is the only promise about it"
	e2eHostilePath = "../../../../../../etc"
)

func e2eCtx() basecontext.ApiContext {
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	return ctx
}

// providerFor asks the production service which provider owns this connection, rather
// than picking one here: which of the two local-storage providers answers for a
// connection is part of what is being tested.
func providerFor(t *testing.T, connection string) interfaces.RemoteStorageService {
	t.Helper()

	provider, err := catalog.NewManifestService(e2eCtx()).GetProviderFromConnection(connection)
	str.NoError(t, err)
	str.NotNil(t, provider)

	return provider
}

// TestBothTransportsHonourTheCatalogContract is the point of the whole feature: the
// same machine, the same bytes, the same answers, whether the bytes came off this disk
// or off a network.
func TestBothTransportsHonourTheCatalogContract(t *testing.T) {
	root := t.TempDir()

	harness := catalogtest.New(t, catalogtest.Options{Root: root})
	machine := harness.Seed(catalogtest.Manifest{Pack: []byte(e2ePackBytes)})

	transports := []struct {
		name       string
		connection string
	}{
		{name: "directory", connection: "provider=local-storage;catalog_path=" + harness.Root()},
		{name: "http", connection: harness.Connection()},
	}

	for _, transport := range transports {
		t.Run(transport.name, func(t *testing.T) {
			provider := providerFor(t, transport.connection)

			contract := tester.Contract{
				Provider:       provider,
				CatalogID:      machine.CatalogID,
				Version:        machine.Version,
				Architecture:   machine.Architecture,
				Path:           machine.Folder,
				Folder:         t.TempDir(),
				PackFile:       machine.PackFile,
				MetadataFile:   machine.MetadataFile,
				Payload:        []byte(e2ePackBytes),
				Checksum:       machine.PackChecksum(),
				RefusesDeletes: strings.Contains(transport.name, "http"),
			}

			tester.RunContract(t, e2eCtx(), contract)
		})
	}
}

// The reason the checksum exists. A pack that arrived whole-but-for-a-few-bytes is not
// a slightly wrong machine: it is a machine that fails during boot, or worse, imports
// and then fails to start, with the catalog blamed for it.
func TestHttpTransportRefusesCorruptedBytes(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})
	machine := harness.Seed(catalogtest.Manifest{Pack: []byte(e2ePackBytes)})

	// Corrupt what is stored, leaving the sidecar's checksum intact — which is exactly
	// what a bit rot, a bad restore, or an operator editing the folder produces.
	stored := harness.StoredPackPath(machine)
	str.NoError(t, os.WriteFile(stored, []byte("the same length but different bytes!!!"), 0640))

	provider := providerFor(t, harness.Connection())
	common.SetCatalogIdentity(provider, machine.CatalogID, machine.Version, machine.Architecture)

	destination := t.TempDir()

	err := provider.PullFile(e2eCtx(), machine.Folder, machine.PackFile, destination)
	str.Error(t, err, "bytes that do not match the published checksum must never be handed to a host")
	str.Contains(t, strings.ToLower(err.Error()), "checksum")

	entries, readErr := os.ReadDir(destination)
	str.NoError(t, readErr)

	for _, entry := range entries {
		str.NotContains(t, entry.Name(), ".part", "a refused download leaves nothing that looks like a machine")
	}

	_, statErr := os.Stat(filepath.Join(destination, machine.PackFile))
	str.True(t, os.IsNotExist(statErr))
}

func TestUploadThroughTheProviderRoundTrips(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})
	machine := harness.Seed(catalogtest.Manifest{Pack: []byte("the original machine")})

	staging := t.TempDir()

	payload := []byte("a rebuilt machine, pushed the way a host pushes one")
	sidecar := []byte(`{"compressed_checksum":"` + catalogtest.Checksum(payload) + `","compressed_size":` + fmt.Sprintf("%d", len(payload)) + `}`)

	str.NoError(t, os.WriteFile(filepath.Join(staging, machine.PackFile), payload, 0640))
	str.NoError(t, os.WriteFile(filepath.Join(staging, machine.MetadataFile), sidecar, 0640))

	provider := providerFor(t, harness.Connection())

	// The identity before the upload, as Push does: without it the provider cannot name
	// the machine, and naming it is what makes the node write where the catalog can find
	// the bytes again.
	str.True(t, common.SetCatalogIdentity(provider, machine.CatalogID, machine.Version, machine.Architecture))

	// Both files, as the push flow sends them: the checksum a pull is verified against is
	// the one the sidecar publishes, so a pack pushed without its sidecar would be
	// served under the old promise.
	str.NoError(t, provider.PushFile(e2eCtx(), staging, machine.Folder, machine.PackFile))
	str.NoError(t, provider.PushFile(e2eCtx(), staging, machine.Folder, machine.MetadataFile))

	str.Equal(t, string(payload), string(harness.StoredPack(machine)))

	// And back down again, through the same provider, verified against what the node now
	// publishes: the round trip is only proven if the bytes come home.
	destination := t.TempDir()
	str.NoError(t, provider.PullFile(e2eCtx(), machine.Folder, machine.PackFile, destination))

	content, err := os.ReadFile(filepath.Join(destination, machine.PackFile))
	str.NoError(t, err)
	str.Equal(t, string(payload), string(content))
}

// The endpoints are the feature. An operator who did not turn it on has to be able to
// prove it from outside, which means the routes have to be absent rather than refusing.
func TestHttpServingIsAbsentWhenDisabled(t *testing.T) {
	root := t.TempDir()

	disabled := false
	harness := catalogtest.New(t, catalogtest.Options{Enabled: &disabled, Root: root})
	machine := harness.Seed(catalogtest.Manifest{Pack: []byte(e2ePackBytes)})

	response, body := harness.Get(harness.PackURL())
	str.Equal(t, 404, response.StatusCode, "body: %s", string(body))

	// The connection is still the right shape, and the provider still refuses to use it,
	// so a host configured for a node that does not serve gets an error rather than a
	// silent empty machine.
	provider := providerFor(t, harness.Connection())
	common.SetCatalogIdentity(provider, machine.CatalogID, machine.Version, machine.Architecture)

	str.Error(t, provider.PullFile(e2eCtx(), machine.Folder, machine.PackFile, t.TempDir()))
}

func TestHttpServingRefusesAKeyBoundToNobody(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})
	machine := harness.Seed(catalogtest.Manifest{Pack: []byte(e2ePackBytes)})

	provider := providerFor(t, harness.UnassignedConnection())
	common.SetCatalogIdentity(provider, machine.CatalogID, machine.Version, machine.Architecture)

	err := provider.PullFile(e2eCtx(), machine.Folder, machine.PackFile, t.TempDir())
	str.Error(t, err, "a key that belongs to nobody must not be able to download a machine")
}

// The directory provider and the HTTP provider share a provider name. What tells them
// apart is which half of the connection the operator filled in, and the order they are
// asked in decides whether a connection naming a host is ever answered for by the disk.
func TestTheDiskProviderDoesNotAnswerForAHost(t *testing.T) {
	harness := catalogtest.New(t, catalogtest.Options{})

	provider := providerFor(t, harness.Connection())
	str.Equal(t, localhttp.NewLocalHttpProvider().Name(), provider.Name())

	_, ok := provider.(*localhttp.HttpProvider)
	str.True(t, ok, "a connection that names a host is the http transport, not the directory one")

	disk := providerFor(t, "provider=local-storage;catalog_path="+harness.Root())
	str.NotEqual(t, disk.Name(), provider.Name(), "the catalog service keeps one provider per name: two transports sharing a name means one of them never gets registered")
	_, isHttp := disk.(*localhttp.HttpProvider)
	str.False(t, isHttp, "a connection that names a directory must not be taken over the network")

	// Both halves at once is not hypothetical: a PDFile carries the catalog endpoint as a
	// host whatever it meant, so an operator who asked for a directory still arrives with
	// a host attached. The directory is what was asked for.
	either := providerFor(t, harness.Connection()+";catalog_path="+harness.Root())
	_, isHttp = either.(*localhttp.HttpProvider)
	str.False(t, isHttp, "a connection that names a directory is the directory provider's, host or no host")
}
