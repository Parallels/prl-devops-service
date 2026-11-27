package catalogtest

// The machine under test: a catalog manifest row plus the two artifacts the node holds
// for it. A test describes the machine it wants and this turns that description into a
// row and bytes on disk, each harness owning a machine no other harness can collide with.

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/helpers"
)

func (h *Harness) own(manifest Manifest) Manifest {
	if manifest.CatalogID == "" {
		manifest.CatalogID = h.CatalogID
	}

	if manifest.Version == "" {
		manifest.Version = h.Version
	}

	if manifest.Architecture == "" {
		manifest.Architecture = h.Architecture
	}

	return manifest
}

// URL builds a URL under this node's API prefix and version.
//
// The parts are joined deliberately rather than by string concatenation: a "//"
// sneaks in that way, and a router that cleans paths answers that with a 301 — which
// a client follows by reissuing the request as a GET. A PUT that arrives as a GET is
// the kind of bug no assertion in a test catches unless the URL is built once, here.

type Manifest struct {
	CatalogID    string
	Version      string
	Architecture string
	Folder       string
	PackFile     string
	MetadataFile string
	Pack         []byte
	Metadata     []byte
}

// PackName is the file name the naming rule produces for the pack.
func (m Manifest) PackName() string {
	return artifactName(m.CatalogID, m.Architecture, m.Version, ".pdpack")
}

// MetadataName is the file name the naming rule produces for the sidecar.
func (m Manifest) MetadataName() string {
	return artifactName(m.CatalogID, m.Architecture, m.Version, ".meta")
}

// PackChecksum is the checksum the catalog publishes for the pack, which is the one
// a host must verify against.
func (m Manifest) PackChecksum() string {
	return Checksum(m.Pack)
}

// Seed plants a machine: the files under the served root, and the manifest row that
// points at them. The layout is the one the push flow produces, because the point of
// these tests is that pull finds what push left.
func (h *Harness) Seed(manifest Manifest) Manifest {
	h.t.Helper()

	manifest = h.own(manifest)

	if manifest.CatalogID == "" || manifest.Version == "" || manifest.Architecture == "" {
		h.t.Fatal("a manifest needs its full identity")
	}

	manifest.Folder = h.storedFolder(manifest.CatalogID)
	manifest.PackFile = manifest.PackName()
	manifest.MetadataFile = manifest.MetadataName()

	if manifest.Metadata == nil {
		manifest.Metadata = []byte(fmt.Sprintf(`{"compressed_checksum":"%s","compressed_size":%d}`,
			Checksum(manifest.Pack), len(manifest.Pack)))
	}

	if err := os.MkdirAll(manifest.Folder, 0750); err != nil {
		h.t.Fatalf("create catalog folder: %v", err)
	}

	if err := os.WriteFile(filepath.Join(manifest.Folder, manifest.PackFile), manifest.Pack, 0640); err != nil {
		h.t.Fatalf("write pack: %v", err)
	}

	if err := os.WriteFile(filepath.Join(manifest.Folder, manifest.MetadataFile), manifest.Metadata, 0640); err != nil {
		h.t.Fatalf("write metadata: %v", err)
	}

	row := &data_models.CatalogManifest{
		CatalogId:    manifest.CatalogID,
		Version:      manifest.Version,
		Architecture: manifest.Architecture,
		Name:         helpers.NormalizeString(fmt.Sprintf("%s-%s-%s", manifest.CatalogID, manifest.Architecture, manifest.Version)),
		Path:         manifest.Folder,
		PackFile:     manifest.PackFile,
		MetadataFile: manifest.MetadataFile,
		Size:         int64(len(manifest.Pack)),
		PackSize:     int64(len(manifest.Pack)),
		Type:         "pvm",
		Tags:         []string{"latest"},
	}

	if _, err := h.db.CreateCatalogManifest(h.dbCtx, *row); err != nil {
		h.t.Fatalf("seed catalog manifest: %v", err)
	}

	return manifest
}

// Mutate changes the stored row, which is how a test asks what happens when the
// catalog's index disagrees with its disk.
func (h *Harness) Mutate(manifest Manifest, change func(*data_models.CatalogManifest)) {
	h.t.Helper()

	manifest = h.own(manifest)

	row, err := h.db.GetCatalogManifestsByCatalogIdVersionAndArch(h.dbCtx, manifest.CatalogID, manifest.Version, manifest.Architecture)
	if err != nil {
		h.t.Fatalf("load seeded manifest: %v", err)
	}

	change(row)

	if _, err := h.db.UpdateCatalogManifest(h.dbCtx, *row); err != nil {
		h.t.Fatalf("update seeded manifest: %v", err)
	}
}

// Taint quarantines a machine, which is the catalog's own way of saying these bytes
// failed inspection.
func (h *Harness) Taint(manifest Manifest) {
	h.t.Helper()

	manifest = h.own(manifest)

	if _, err := h.db.TaintCatalogManifestVersion(h.dbCtx, manifest.CatalogID, manifest.Version); err != nil {
		h.t.Fatalf("taint manifest: %v", err)
	}
}

// UnTaint lifts a quarantine so one test can show the difference between the two
// refusals.
func (h *Harness) UnTaint(manifest Manifest) {
	h.t.Helper()

	manifest = h.own(manifest)

	if _, err := h.db.UnTaintCatalogManifestVersion(h.dbCtx, manifest.CatalogID, manifest.Version); err != nil {
		h.t.Fatalf("untaint manifest: %v", err)
	}
}

// Revoke withdraws a machine. Revocation has no undo in the catalog, and the
// endpoints treat it as final.
func (h *Harness) Revoke(manifest Manifest) {
	h.t.Helper()

	manifest = h.own(manifest)

	if _, err := h.db.RevokeCatalogManifestVersion(h.dbCtx, manifest.CatalogID, manifest.Version); err != nil {
		h.t.Fatalf("revoke manifest: %v", err)
	}
}

// Row reads the stored row for a machine.
func (h *Harness) Row(catalogID, version, architecture string) (*data_models.CatalogManifest, error) {
	return h.db.GetCatalogManifestsByCatalogIdVersionAndArch(h.dbCtx, catalogID, version, architecture)
}

// StoredPack reads the pack that is actually on disk, so a test can assert that a
// refused upload changed nothing. The path is derived from the identity rather than
// carried by the caller: where a machine lives is a consequence of what it is called,
// and a test that could get that wrong would be testing its own bookkeeping.
// StoredPackPath is where a machine's pack actually sits under this node's root. A
// test corrupts a stored artifact by writing to this path: that is what a bad restore or
// an operator editing the folder looks like from the serving side.
func (h *Harness) StoredPackPath(manifest Manifest) string {
	manifest = h.own(manifest)

	return filepath.Join(h.storedFolder(manifest.CatalogID), manifest.PackName())
}

func (h *Harness) StoredPack(manifest Manifest) []byte {
	h.t.Helper()

	manifest = h.own(manifest)

	content, err := os.ReadFile(filepath.Join(h.storedFolder(manifest.CatalogID), manifest.PackName()))
	if err != nil {
		h.t.Fatalf("read stored pack: %v", err)
	}

	return content
}

// storedFolder is where the push flow puts a catalog's files.
func (h *Harness) storedFolder(catalogID string) string {
	return filepath.Join(h.root, helpers.NormalizeString(catalogID))
}

// FilesUnderRoot lists every file below the served root, relative to it. A refused
// upload must not add a single one of these.
func (h *Harness) FilesUnderRoot() []string {
	h.t.Helper()

	found := []string{}

	err := filepath.WalkDir(h.root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() {
			return nil
		}

		relative, relErr := filepath.Rel(h.root, path)
		if relErr != nil {
			return relErr
		}

		found = append(found, relative)

		return nil
	})
	if err != nil {
		h.t.Fatalf("walk catalog root: %v", err)
	}

	return found
}

// Checksum is the MD5 hex the catalog uses for packs.
func Checksum(content []byte) string {
	sum := md5.Sum(content)

	return hex.EncodeToString(sum[:])
}

// MetadataFor is the sidecar body for a pack, in the shape the catalog writes.
func MetadataFor(pack []byte) []byte {
	return []byte(fmt.Sprintf(`{"compressed_checksum":"%s","compressed_size":%d}`, Checksum(pack), len(pack)))
}

func artifactName(catalogID, architecture, version, extension string) string {
	return helpers.NormalizeString(fmt.Sprintf("%s-%s-%s",
		helpers.NormalizeString(catalogID), architecture, helpers.NormalizeString(version))) + extension
}

// seedKey creates an API key. With an account name it is the shape a real
// integration uses: a user, a role, and the claims the endpoints ask for. With no
// account it is the legacy shape — a key that authenticates and identifies nobody,
// which is exactly the case these endpoints refuse.
