package localcatalog

// Uploading is the write half of this package's authority, and it is where the
// ordering rules matter most: a catalog is the pair of a database row and the files
// that row names, and bytes that arrive before the row exists are an artifact the
// catalog does not know about.

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/common"
)

// uploadFileMode matches what the local provider writes: a pack is not world
// readable, and it is not the operator's umask that decides that.
const uploadFileMode os.FileMode = 0640

// maxJobIDBytes bounds the job id that becomes part of a temporary file name. It
// arrives from a job record, but it is not worth trusting for a filename.
const maxJobIDBytes = 40

// Put writes one artifact for an identity that already has a manifest row.
//
// The declared checksum is what makes this safe to expose: the server recomputes it
// while writing and refuses the upload if they differ, so a pack that arrived
// corrupted never becomes the file the catalog serves. It is not an authorisation
// mechanism — a caller entitled to upload can publish anything it likes, which is
// what the push claim is for — it is the guarantee that the bytes published are the
// bytes sent.
//
// contentLength is the request's declared size: it is compared against the
// operator's cap and against the volume's free space before a single byte is read,
// so an oversized upload costs a rejection instead of a full disk.
//
// Bytes go to a dot-prefixed .part file in the destination folder and are renamed
// into place only after they verify, so a crash or a refusal mid-stream leaves
// something with a name that cannot be mistaken for a pack.
func (s *Service) Put(ctx basecontext.ApiContext, catalogID, version, architecture string, artifact Artifact,
	body io.Reader, declaredChecksum string, contentLength int64, jobID string) (*Resolved, error) {
	catalogID, version, architecture, err := validateIdentity(catalogID, version, architecture)
	if err != nil {
		return nil, err
	}

	declaredChecksum = strings.ToLower(strings.TrimSpace(declaredChecksum))
	if declaredChecksum == "" {
		return nil, ErrChecksumMissing
	}

	if contentLength <= 0 {
		return nil, ErrEmptyUpload
	}

	manifest, err := s.lookupManifest(ctx, catalogID, version, architecture)
	if err != nil {
		if err == ErrNotFound {
			// No row, no artifact. The push that registers the manifest has to come
			// first; publishing bytes into a folder the catalog knows nothing about
			// would create an entry nothing can list, pull or delete.
			return nil, ErrNoManifest
		}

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

	if storedFileName(artifact, manifest) != fileName {
		return nil, ErrNameMismatch
	}

	if s.maxUploadBytes <= 0 {
		return nil, ErrTooLarge
	}

	if contentLength > s.maxUploadBytes {
		return nil, fmt.Errorf("%w: %d bytes exceeds the %d byte limit", ErrTooLarge, contentLength, s.maxUploadBytes)
	}

	if err := s.probeFreeSpaceBytes(contentLength); err != nil {
		return nil, err
	}

	target, err := common.ResolveWithinRoot(s.root, manifest.Path, fileName)
	if err != nil {
		// Same refusal as a read of the same path would get: the row points outside
		// the directory this node serves.
		ctx.LogWarnf("refused upload for %s/%s/%s/%s: %v", catalogID, version, architecture, artifact, err)

		return nil, ErrNotFound
	}

	folder := filepath.Dir(target)
	if err := common.EnsureWithinRoot(s.root, folder); err != nil {
		return nil, ErrNotFound
	}

	if err := os.MkdirAll(folder, directoryMode); err != nil {
		return nil, err
	}

	tempPath := filepath.Join(folder, "."+fileName+".part-"+sanitizeJobID(jobID))
	if err := common.EnsureWithinRoot(s.root, tempPath); err != nil {
		return nil, ErrNotFound
	}

	written, checksum, err := writeAndHash(tempPath, body, contentLength)
	if err != nil {
		return nil, err
	}

	if checksum != declaredChecksum {
		// The bytes on disk are not the bytes that were sent. Delete the temp and say
		// so: the sender's declared checksum is the only evidence of what it meant to
		// send, and it just failed to match.
		os.Remove(tempPath)
		ctx.LogWarnf("upload for %s/%s/%s/%s declared %s, received %s (%d bytes)",
			catalogID, version, architecture, artifact, declaredChecksum, checksum, written)

		return nil, fmt.Errorf("%w: declared %s, received %s", ErrChecksumMismatch, declaredChecksum, checksum)
	}

	if err := os.Chmod(tempPath, uploadFileMode); err != nil {
		os.Remove(tempPath)

		return nil, err
	}

	// Same folder, so the rename is atomic on the same filesystem: either the catalog
	// serves the previous artifact or this one, never a partial file in between.
	if err := os.Rename(tempPath, target); err != nil {
		os.Remove(tempPath)

		return nil, err
	}

	info, err := os.Stat(target)
	if err != nil {
		return nil, err
	}

	resolved := &Resolved{
		Manifest:     manifest,
		FullPath:     target,
		Size:         info.Size(),
		ModTime:      info.ModTime(),
		Artifact:     artifact,
		FileName:     fileName,
		CatalogID:    manifest.CatalogId,
		Version:      manifest.Version,
		Architecture: manifest.Architecture,
	}

	if artifact == ArtifactPack {
		resolved.Checksum = checksum
	}

	return resolved, nil
}

// writeAndHash streams the body to tempPath while hashing exactly what was written.
// Hashing the bytes as they pass — rather than re-reading the file — is what makes
// the check about the transfer and not about the disk.
func writeAndHash(tempPath string, body io.Reader, contentLength int64) (int64, string, error) {
	tempFile, err := os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, uploadFileMode)
	if err != nil {
		return 0, "", err
	}

	hash := md5.New()

	// One byte of read budget past the declared length: if the body is longer than
	// its own Content-Length, that byte is the evidence, and reading it is cheaper
	// than trusting the number the client chose.
	limited := io.LimitReader(body, contentLength+1)

	written, copyErr := io.Copy(tempFile, io.TeeReader(limited, hash))
	closeErr := tempFile.Close()

	if copyErr != nil {
		os.Remove(tempPath)

		return 0, "", copyErr
	}

	if written != contentLength {
		// Either the body was shorter than declared — the bytes are not what the
		// sender said it sent — or it was longer, which is a client lying about its
		// request. Neither becomes an artifact.
		os.Remove(tempPath)

		if written > contentLength {
			return 0, "", fmt.Errorf("%w: body carried more bytes than its declared %d", ErrTooLarge, contentLength)
		}

		return 0, "", fmt.Errorf("%w: declared %d bytes, received %d", ErrChecksumMismatch, contentLength, written)
	}

	if closeErr != nil {
		os.Remove(tempPath)

		return 0, "", closeErr
	}

	return written, hex.EncodeToString(hash.Sum(nil)), nil
}

// probeFreeSpaceBytes asks the volume how much room it has before accepting bytes.
// The guard is a courtesy rather than a guarantee — another writer can take the
// space between the probe and the write — but refusing up front is cheaper than
// failing at 97% and leaving the volume full for everything else on the node.
func (s *Service) probeFreeSpaceBytes(required int64) error {
	if s.freeSpace == nil {
		return nil
	}

	megabytes, err := s.freeSpace(s.root)
	if err != nil {
		// An unreadable figure is not a licence to fill the disk.
		return fmt.Errorf("%w: %v", ErrNoSpace, err)
	}

	if megabytes < 0 {
		return fmt.Errorf("%w: reported %d MB free", ErrNoSpace, megabytes)
	}

	// helpers.GetFreeDiskSpace answers in megabytes.
	if available := megabytes * 1024 * 1024; available < required {
		return fmt.Errorf("%w: %d bytes needed, %d MB free", ErrNoSpace, required, megabytes)
	}

	return nil
}

// sanitizeJobID keeps a job id usable in a file name: it comes from a job record, but
// a temporary file name is not somewhere to be generous about characters.
func sanitizeJobID(jobID string) string {
	sanitized := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '.', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, jobID)

	// A run of dots is harmless inside a name, but a job id contributing ".." next
	// to a separator is one character away from a traversal, and flattening it costs
	// nothing.
	sanitized = strings.ReplaceAll(sanitized, "..", "._")

	if sanitized == "" {
		return "upload"
	}

	if len(sanitized) > maxJobIDBytes {
		return sanitized[:maxJobIDBytes]
	}

	return sanitized
}
