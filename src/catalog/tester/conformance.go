package tester

// A conformance run for storage providers, deliberately shaped like a contract rather
// than a script: the caller provides a checked provider and artifacts that already
// exist, and this says what any provider owes whoever is pulling them.
//
// The existing TestProvider in this package is a live exercise of a real remote — it
// pushes, pulls and deletes, and needs credentials and a bucket. This is the other
// half: the promises that hold for a provider regardless of what is behind it, so a
// new transport can be checked against the same list as the old ones, and so the list
// itself is somewhere a reader can find.

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/common"
	"github.com/Parallels/prl-devops-service/catalog/interfaces"
)

// Reporter is what testing.T has to satisfy to drive a contract. It is this narrow so
// the package stays importable by code that is not a test binary.
type Reporter interface {
	Helper()
	Errorf(format string, args ...interface{})
	Fatalf(format string, args ...interface{})
}

// Contract is one provider and the machine it is expected to serve.
type Contract struct {
	// Provider is already checked against its connection.
	Provider interfaces.RemoteStorageService

	// CatalogID, Version and Architecture are the machine. They are stated here and
	// handed to the provider by RunContract, because a contract that derived them from
	// Path would be asking the provider to trust the very field it is testing.
	CatalogID    string
	Version      string
	Architecture string

	// Path is what the manifest row claims the folder is, and it is the honest value:
	// the contract itself asks the provider about the same machine with a hostile path
	// later on, so that the transport that ignores the row and the one that obeys it can
	// be told apart. A caller that passed a hostile path here would be testing the
	// provider's obedience to a value it should never have needed.
	Path string

	// Folder is a directory the contract may write into, created and cleaned by the
	// caller.
	Folder string

	PackFile     string
	MetadataFile string

	// Payload and Checksum are the bytes the provider is expected to hand back and the
	// checksum it is expected to publish for them. An empty Checksum means the node
	// publishes none, and the contract then only checks that an answer came back.
	Payload  []byte
	Checksum string

	// RefusesDeletes records that this transport leaves deletion to the catalog, so the
	// contract asks for the refusal instead of the deletion.
	RefusesDeletes bool
}

// RunContract asks one provider for everything a pull needs it to answer, and reports
// every difference rather than stopping at the first: a transport that fails three of
// these has three bugs, not one bug and three mysteries.
func RunContract(t Reporter, ctx basecontext.ApiContext, contract Contract) {
	t.Helper()

	provider := contract.Provider
	if provider == nil {
		t.Fatalf("the contract has no provider to run")
	}

	name := provider.Name()

	// Set here as well as by the caller: a provider must not be able to pass the
	// contract by having been configured in the right order earlier. The answer says
	// whether this provider is one that addresses artifacts by identity at all.
	addressesByIdentity := common.SetCatalogIdentity(provider, contract.CatalogID, contract.Version, contract.Architecture)

	if exists, err := provider.FileExists(ctx, contract.Path, contract.PackFile); err != nil {
		t.Errorf("%s: FileExists failed for the pack it is serving: %v", name, err)
	} else if !exists {
		t.Errorf("%s: FileExists answered false for a pack that is there", name)
	}

	size, err := provider.FileSize(ctx, contract.Path, contract.PackFile)
	if err != nil {
		t.Errorf("%s: FileSize failed: %v", name, err)
	} else if size != int64(len(contract.Payload)) {
		t.Errorf("%s: FileSize said %d bytes, the artifact is %d", name, size, len(contract.Payload))
	}

	checksum, err := provider.FileChecksum(ctx, contract.Path, contract.PackFile)
	if err != nil {
		t.Errorf("%s: FileChecksum failed: %v", name, err)
	} else if contract.Checksum != "" && !strings.EqualFold(checksum, contract.Checksum) {
		t.Errorf("%s: FileChecksum said %q, the artifact is published as %q", name, checksum, contract.Checksum)
	}

	// No check here asks about a file name in isolation. For an identity-addressed
	// transport the name selects which of the machine's two artifacts is meant; whether
	// the machine exists at all is a property of the triple, and that is checked below.
	// Asking a transport to answer for a name it does not use would only teach it to
	// lie.

	destination := filepath.Join(contract.Folder, "pull")
	if err := os.MkdirAll(destination, 0750); err != nil {
		t.Fatalf("%s: cannot prepare the pull directory: %v", name, err)
	}

	if err := provider.PullFile(ctx, contract.Path, contract.PackFile, destination); err != nil {
		t.Errorf("%s: PullFile failed: %v", name, err)
	} else {
		content, readErr := os.ReadFile(filepath.Join(destination, contract.PackFile))
		if readErr != nil {
			t.Errorf("%s: PullFile reported success but no file is there: %v", name, readErr)
		} else if string(content) != string(contract.Payload) {
			t.Errorf("%s: PullFile handed back %d bytes, expected the %d the catalog holds", name, len(content), len(contract.Payload))
		}

		// A scratch file left behind means a host importing a half-written machine on
		// its next boot, which is the failure this transport exists to prevent.
		entries, _ := os.ReadDir(destination)
		for _, entry := range entries {
			if strings.Contains(entry.Name(), ".part") {
				t.Errorf("%s: PullFile left %q behind", name, entry.Name())
			}
		}
	}

	sidecar, err := provider.PullFileToMemory(ctx, contract.Path, contract.MetadataFile)
	if err != nil {
		t.Errorf("%s: PullFileToMemory of the sidecar failed: %v", name, err)
	} else if len(sidecar) == 0 {
		t.Errorf("%s: the sidecar came back empty", name)
	}

	// The property the others rest on, and only for the transports that can have it: a
	// machine the catalog never registered is not served. A host must not fetch an
	// unregistered folder by guessing its name, and an unregistered folder is exactly
	// what a failed push leaves behind. The directory provider answers for files and
	// knows nothing of rows; its own tests hold it to the root instead.
	if addressesByIdentity {
		common.SetCatalogIdentity(provider, contract.CatalogID+"-never-registered", contract.Version, contract.Architecture)

		if exists, err := provider.FileExists(ctx, contract.Path, contract.PackFile); err == nil && exists {
			t.Errorf("%s: served a pack for a machine the catalog has no row for", name)
		}

		if err := provider.PullFile(ctx, contract.Path, contract.PackFile, filepath.Join(contract.Folder, "orphan")); err == nil {
			t.Errorf("%s: pulled bytes for a machine the catalog has no row for", name)
		}

		common.SetCatalogIdentity(provider, contract.CatalogID, contract.Version, contract.Architecture)
	}

	// A contract never deletes the artifact it was handed: this is a seeded file that
	// belongs to the caller and to the row listing it. Removal is the catalog's act; what
	// the contract checks is that a transport which says deletion is not its business
	// really does refuse.
	if contract.RefusesDeletes {
		if err := provider.DeleteFile(ctx, contract.Path, contract.PackFile); err == nil {
			t.Errorf("%s: deleted bytes the catalog still lists; removal belongs to the catalog", name)
		}
	}

	// The last one, and the reason the identity exists. A provider that reaches another
	// machine must not let the row's path decide what gets served: the path is
	// operator-editable text, and a transport that obeyed it would hand whatever sits at
	// the end of "../.." to every host that pulled this catalog. Providers that answer
	// to an identity are held to this; the directory provider, which is confined to a
	// root instead, is held to that in its own tests.
	if addressesByIdentity {
		if escaped, err := provider.FileExists(ctx, "../../../../../../etc", contract.PackFile); err != nil {
			t.Errorf("%s: refused to answer while the row claimed the pack lived in /etc: %v", name, err)
		} else if !escaped {
			t.Errorf("%s: the row's path decided what got served; the pack is there whatever the row says", name)
		}

		if err := provider.PullFile(ctx, "/etc", contract.PackFile, filepath.Join(contract.Folder, "escaped")); err != nil {
			t.Errorf("%s: a hostile path in the row stopped the pull of a machine that exists: %v", name, err)
		} else {
			content, readErr := os.ReadFile(filepath.Join(contract.Folder, "escaped", contract.PackFile))
			if readErr != nil || string(content) != string(contract.Payload) {
				t.Errorf("%s: a hostile path in the row changed what was served", name)
			}
		}
	}
}
