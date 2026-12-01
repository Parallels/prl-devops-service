// Package localcatalog is the filesystem authority behind the catalog's HTTP
// artifact endpoints. It answers two questions and nothing else: may these bytes
// be served, and may these bytes be written.
//
// It is a package rather than controller code because the answer has to be the
// same whichever door the request came in through, and because the rules are not
// the kind that survive being inlined into a handler: an identity taken from a URL
// has to be validated before the database is touched, a manifest row is not trusted
// to name a file it is allowed to read, and a path that looks contained is not
// contained until the symlinks under it have been followed.
package localcatalog

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/common"
	data_interfaces "github.com/Parallels/prl-devops-service/data/interfaces"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/helpers"
)

// Artifact is which half of a catalog entry a request is about. A machine is two
// files: the pack, which is the image, and the metadata sidecar, which is the JSON
// describing it.
type Artifact int

const (
	ArtifactPack Artifact = iota
	ArtifactMetadata
)

func (a Artifact) String() string {
	if a == ArtifactMetadata {
		return "metadata"
	}

	return "pack"
}

// Sentinel errors. Every rejection is distinct inside the package so the handler can
// answer 400, 403, 404, 409, 413, 422 or 507 as appropriate; what they must not be
// is distinguishable in the two cases where the difference would leak something
// (see ErrNotFound, which covers both "no such artifact" and "this row points
// outside the directory we serve").
var (
	// ErrNotFound: no such manifest, the file is absent, or the row's path leaves the
	// configured root. The last case is deliberately indistinguishable from the
	// others — an endpoint that answers "that exists but I will not show it" is an
	// oracle for the catalog node's directory layout.
	ErrNotFound = errors.New("catalog artifact not found")

	// ErrInvalidIdentity: the URL triple is not something a catalog identity can be.
	ErrInvalidIdentity = errors.New("invalid catalog identity")

	// ErrTainted: the artifact is quarantined.
	ErrTainted = errors.New("catalog manifest is tainted")

	// ErrRevoked: the artifact was withdrawn.
	ErrRevoked = errors.New("catalog manifest is revoked")

	// ErrNoManifest: an upload arrived for a triple with no row. Bytes before the row
	// would mean a file in the catalogue that the catalog does not know about.
	ErrNoManifest = errors.New("catalog manifest does not exist")

	// ErrNameMismatch: the row's file names have drifted from the naming rule that
	// derives them from its identity. Serving "whatever the row happens to say" would
	// let a corrupted row move reads and writes anywhere in the tree.
	ErrNameMismatch = errors.New("catalog manifest file names do not match its identity")

	// ErrChecksumMissing: an upload that declares no checksum cannot be verified, so
	// it cannot be published.
	ErrChecksumMissing = errors.New("upload declares no checksum")

	// ErrChecksumMismatch: the bytes that arrived are not the bytes the sender sent.
	ErrChecksumMismatch = errors.New("upload checksum does not match the bytes received")

	// ErrTooLarge: the body exceeds the operator's cap (or uploads are switched off).
	ErrTooLarge = errors.New("upload exceeds the configured size limit")

	// ErrEmptyUpload: an upload with no bytes, or with no declared length to plan
	// against. A pack is never empty, and a chunked body cannot be bounded before it
	// is read.
	ErrEmptyUpload = errors.New("upload carries no bytes")

	// ErrNoSpace: the volume cannot hold the upload.
	ErrNoSpace = errors.New("catalog volume has insufficient free space")

	// ErrNoRoot: the service was built without a directory to serve.
	ErrNoRoot = errors.New("catalog root is not configured")
)

// ManifestLookup is the slice of the database this package needs. Declared here so
// the authority over the catalog filesystem does not depend on the persistence
// package, and so a test can hand it a map.
type ManifestLookup interface {
	GetCatalogManifestsByCatalogIdVersionAndArch(ctx basecontext.ApiContext, catalogId string, version string, arch string) (*data_models.CatalogManifest, error)
}

// Resolved is what a request is allowed to know about an artifact: where to stream
// it from, and the metadata to put on the response.
type Resolved struct {
	Manifest     *data_models.CatalogManifest
	FullPath     string
	Size         int64
	Checksum     string
	ModTime      time.Time
	Artifact     Artifact
	FileName     string
	CatalogID    string
	Version      string
	Architecture string
}

// Service serves one directory: the operator's catalog root. Nothing here takes a
// directory from a request or from a connection string — whose disk this is is the
// operator's decision, made once in configuration.
type Service struct {
	lookup         ManifestLookup
	root           string
	maxUploadBytes int64

	// freeSpace reports megabytes free under a path, matching
	// helpers.GetFreeDiskSpace. Injectable so the disk guard can be driven to its
	// refusal without filling a volume.
	freeSpace func(string) (int64, error)
}

// New builds the authority for one root. The root is expected to be the cleaned
// absolute path config.CatalogLocalHTTPRoot produced; it is checked again here
// because every decision in this package is measured against it.
func New(lookup ManifestLookup, root string, maxUploadBytes int64) (*Service, error) {
	if lookup == nil {
		return nil, errors.New("localcatalog requires a manifest lookup")
	}

	if root == "" {
		return nil, ErrNoRoot
	}

	if !filepath.IsAbs(root) {
		return nil, ErrNoRoot
	}

	root = filepath.Clean(root)
	if filepath.Dir(root) == root {
		return nil, ErrNoRoot
	}

	return &Service{
		lookup:         lookup,
		root:           root,
		maxUploadBytes: maxUploadBytes,
		freeSpace:      helpers.GetFreeDiskSpace,
	}, nil
}

// Root is the directory this service serves, for the startup log line.
func (s *Service) Root() string {
	return s.root
}

// lookupManifest asks which row an identity means — the same call /download makes, so
// the two endpoints cannot disagree about what "ubuntu-2204 1.0.0 amd64" refers to.
//
// "There is no such row" becomes this package's own error; anything else is the
// database failing and is passed up unchanged, because answering 404 to a dead
// database would tell a client its manifest is missing when it is not.
func (s *Service) lookupManifest(ctx basecontext.ApiContext, catalogID, version, architecture string) (*data_models.CatalogManifest, error) {
	manifest, err := s.lookup.GetCatalogManifestsByCatalogIdVersionAndArch(ctx, catalogID, version, architecture)
	if errors.Is(err, data_interfaces.ErrCatalogManifestNotFound) || (err == nil && manifest == nil) {
		return nil, ErrNotFound
	}

	if err != nil {
		ctx.LogErrorf("catalog manifest lookup failed for %s/%s/%s: %v", catalogID, version, architecture, err)

		return nil, err
	}

	return manifest, nil
}

// Resolve turns a catalog identity into a file that may be served.
//
// The order is the security property: cheap rejections first, so a hostile URL costs
// a string comparison rather than a database query, and the row is only trusted for
// the identity it already matches.
func (s *Service) Resolve(ctx basecontext.ApiContext, catalogID, version, architecture string, artifact Artifact) (*Resolved, error) {
	catalogID, version, architecture, err := validateIdentity(catalogID, version, architecture)
	if err != nil {
		return nil, err
	}

	manifest, err := s.lookupManifest(ctx, catalogID, version, architecture)
	if err != nil {
		return nil, err
	}

	if manifest.Tainted {
		return nil, ErrTainted
	}

	if manifest.Revoked {
		return nil, ErrRevoked
	}

	fileName := expectedFileName(artifact, catalogID, architecture, version)
	if !common.IsSafeBasename(fileName) {
		return nil, ErrInvalidIdentity
	}

	if stored := storedFileName(artifact, manifest); stored != fileName {
		// The row and the naming rule disagree. Refusing is the only safe option:
		// taking the name from the row would let a damaged row name any file under
		// the root, including one belonging to another machine.
		ctx.LogWarnf("catalog manifest %s/%s/%s names %q, the naming rule says %q",
			catalogID, version, architecture, stored, fileName)

		return nil, ErrNameMismatch
	}

	fullPath, err := common.ResolveWithinRoot(s.root, manifest.Path, fileName)
	if err != nil {
		// Same answer as a missing file, for the reason stated on ErrNotFound. The
		// detail goes to the log, where the operator can see it without the endpoint
		// having to say it.
		ctx.LogWarnf("catalog artifact %s/%s/%s/%s resolves outside the configured root: %v",
			catalogID, version, architecture, artifact, err)

		return nil, ErrNotFound
	}

	info, err := os.Stat(fullPath)
	if err != nil {
		if !os.IsNotExist(err) {
			ctx.LogWarnf("catalog artifact %s is not readable: %v", fullPath, err)
		}

		return nil, ErrNotFound
	}

	if info.IsDir() {
		return nil, ErrNotFound
	}

	resolved := &Resolved{
		Manifest:     manifest,
		FullPath:     fullPath,
		Size:         info.Size(),
		ModTime:      info.ModTime(),
		Artifact:     artifact,
		FileName:     fileName,
		CatalogID:    manifest.CatalogId,
		Version:      manifest.Version,
		Architecture: manifest.Architecture,
	}

	// The pack's checksum is whatever the catalog published when the pack was pushed.
	// Reading it is a small JSON open, not a hash: a HEAD must never be an invitation
	// to read a fifty gigabyte image.
	if artifact == ArtifactPack {
		resolved.Checksum = s.publishedChecksum(ctx, manifest, catalogID, version, architecture)
	}

	// The sidecar is where the pack's published checksum lives, so nothing published can
	// vouch for the sidecar itself. A client that refuses unvouched bytes (the pull
	// provider does, for every artifact it downloads) would refuse every pull at its
	// first file. The sidecar is small and bounded, so the node vouches for the transfer
	// by hashing what it is about to send: this detects a corrupted download, it does
	// not authenticate the content, which is the pack checksum's job.
	if artifact == ArtifactMetadata {
		resolved.Checksum = sidecarTransferChecksum(fullPath, info.Size())
	}

	return resolved, nil
}

// sidecarTransferChecksum is the MD5 of a metadata sidecar as served, or "" when it is
// too large to be one or cannot be read, in which case no checksum is advertised and a
// strict client will refuse it rather than trust it.
func sidecarTransferChecksum(fullPath string, size int64) string {
	if size > maxSidecarBytes {
		return ""
	}

	file, err := os.Open(fullPath)
	if err != nil {
		return ""
	}
	defer file.Close()

	hash := md5.New()
	if _, err := io.Copy(hash, io.LimitReader(file, maxSidecarBytes+1)); err != nil {
		return ""
	}

	return hex.EncodeToString(hash.Sum(nil))
}

// sidecarChecksumFields is the part of the metadata document this package reads: the
// checksum and size of the pack it describes, published by the push that stored it.
type sidecarChecksumFields struct {
	CompressedChecksum string `json:"compressed_checksum"`
	CompressedSize     int64  `json:"compressed_size"`
}

// maxSidecarBytes bounds the metadata read. A sidecar is a JSON description of a
// machine; anything larger is not one, and this path must not become a way to pull
// a large file into memory by naming it as metadata.
const maxSidecarBytes = 1 * 1024 * 1024

// directoryMode is what folders this service creates get: the operator's catalogue,
// readable by the service group and nobody else. The local provider uses the same
// modes, so a pack looks the same however it arrived.
const directoryMode os.FileMode = 0750

func (s *Service) publishedChecksum(ctx basecontext.ApiContext, manifest *data_models.CatalogManifest, catalogID, version, architecture string) string {
	metadataName := expectedFileName(ArtifactMetadata, catalogID, architecture, version)

	sidecar, err := common.ResolveWithinRoot(s.root, manifest.Path, metadataName)
	if err != nil {
		return ""
	}

	file, err := os.Open(sidecar)
	if err != nil {
		return ""
	}
	defer file.Close()

	content, err := io.ReadAll(io.LimitReader(file, maxSidecarBytes+1))
	if err != nil || len(content) > maxSidecarBytes {
		return ""
	}

	var fields sidecarChecksumFields
	if err := json.Unmarshal(content, &fields); err != nil {
		return ""
	}

	return fields.CompressedChecksum
}

// validateIdentity normalises and checks the triple before anything more expensive
// happens. Characters that could bend a path, a URL or a log line out of shape are
// refused here, on the way in, rather than discovered by a filesystem call.
func validateIdentity(catalogID, version, architecture string) (string, string, string, error) {
	for _, value := range []string{catalogID, version, architecture} {
		if !common.IsSafePathSegment(value) {
			return "", "", "", ErrInvalidIdentity
		}
	}

	// The lookup matches what the push stored, which went through the same
	// normalisation the pull path uses.
	return helpers.NormalizeString(catalogID), helpers.NormalizeString(version), helpers.NormalizeString(architecture), nil
}

// expectedFileName derives the file name from the identity alone, which is how the
// pushing side derives it (CatalogManifestService.getPackFilename / getMetaFilename
// over Name = catalogId-architecture-version). A caller can never choose one.
func expectedFileName(artifact Artifact, catalogID, architecture, version string) string {
	name := helpers.NormalizeString(catalogID + "-" + architecture + "-" + helpers.NormalizeString(version))

	if artifact == ArtifactMetadata {
		if !hasExtension(name, ".meta") {
			name += ".meta"
		}

		return name
	}

	if !hasExtension(name, ".pdpack") {
		name += ".pdpack"
	}

	return name
}

func hasExtension(name, extension string) bool {
	return len(name) >= len(extension) && name[len(name)-len(extension):] == extension
}

func storedFileName(artifact Artifact, manifest *data_models.CatalogManifest) string {
	if artifact == ArtifactMetadata {
		return manifest.MetadataFile
	}

	return manifest.PackFile
}
