package localcatalog

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/helpers"

	str "github.com/stretchr/testify/require"
)

// The write half of this package: a byte range arrives, and either it is published or nothing about
// the catalog changes. The tests below are the ways that could fail to hold — an upload that
// publishes itself before the row exists, a checksum that was never asked for, a body that
// arrives half-way and leaves a file behind.

func TestPutPublishesVerifiedBytes(t *testing.T) {
	f := newFixture(t)
	payload := []byte("a brand new machine image")

	resolved, err := f.service.Put(testContext(), testCatalog, testVersion, testArchitecture, ArtifactPack,
		strings.NewReader(string(payload)), md5Of(payload), int64(len(payload)), "job-42")
	str.NoError(t, err)
	str.Equal(t, md5Of(payload), resolved.Checksum)
	str.EqualValues(t, len(payload), resolved.Size)
	str.Equal(t, string(payload), readAll(t, resolved.FullPath))

	info, err := os.Stat(resolved.FullPath)
	str.NoError(t, err)
	str.EqualValues(t, 0640, info.Mode().Perm())

	// Nothing of the transaction is left behind.
	str.Empty(t, leftoverTemps(t, f.row(t).Path))
}

func TestPutRefusesUnverifiedAndImpossibleUploads(t *testing.T) {
	tests := []struct {
		name         string
		artifact     Artifact
		body         io.Reader
		checksum     string
		length       int64
		prepare      func(t *testing.T, f *fixture)
		expected     error
		expectNoFile bool
	}{
		{
			name:     "checksum mismatch",
			body:     strings.NewReader("tampered"),
			checksum: md5Of([]byte("what the sender meant")),
			length:   int64(len("tampered")),
			expected: ErrChecksumMismatch,
		},
		{
			name:     "no declared checksum",
			body:     strings.NewReader("bytes"),
			checksum: "",
			length:   5,
			expected: ErrChecksumMissing,
		},
		{
			name:     "no declared length",
			body:     strings.NewReader("bytes"),
			checksum: md5Of([]byte("bytes")),
			length:   0,
			expected: ErrEmptyUpload,
		},
		{
			name:     "past the operator cap",
			body:     strings.NewReader("bytes"),
			checksum: md5Of([]byte("bytes")),
			length:   2 * 1024 * 1024,
			expected: ErrTooLarge,
		},
		{
			name: "uploads are switched off",
			prepare: func(t *testing.T, f *fixture) {
				f.service.maxUploadBytes = 0
			},
			body:     strings.NewReader("bytes"),
			checksum: md5Of([]byte("bytes")),
			length:   5,
			expected: ErrTooLarge,
		},
		{
			name: "volume is full",
			prepare: func(t *testing.T, f *fixture) {
				f.service.freeSpace = func(string) (int64, error) { return 0, nil }
			},
			body:     strings.NewReader("bytes"),
			checksum: md5Of([]byte("bytes")),
			length:   5,
			expected: ErrNoSpace,
		},
		{
			name: "the volume cannot be read",
			prepare: func(t *testing.T, f *fixture) {
				f.service.freeSpace = func(string) (int64, error) { return 0, errors.New("statfs failed") }
			},
			body:     strings.NewReader("bytes"),
			checksum: md5Of([]byte("bytes")),
			length:   5,
			expected: ErrNoSpace,
		},
		{
			name: "no manifest row",
			prepare: func(t *testing.T, f *fixture) {
				delete(f.lookup.rows, identityKey(testCatalog, testVersion, testArchitecture))
			},
			body:     strings.NewReader("bytes"),
			checksum: md5Of([]byte("bytes")),
			length:   5,
			expected: ErrNoManifest,
		},
		{
			name: "revoked",
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.Revoked = true })
			},
			body:     strings.NewReader("bytes"),
			checksum: md5Of([]byte("bytes")),
			length:   5,
			expected: ErrRevoked,
		},
		{
			name: "tainted",
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.Tainted = true })
			},
			body:     strings.NewReader("bytes"),
			checksum: md5Of([]byte("bytes")),
			length:   5,
			expected: ErrTainted,
		},
		{
			name: "row name drifted",
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.PackFile = "elsewhere.pdpack" })
			},
			body:     strings.NewReader("bytes"),
			checksum: md5Of([]byte("bytes")),
			length:   5,
			expected: ErrNameMismatch,
		},
		{
			name: "row path outside the root",
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.Path = "/etc" })
			},
			body:     strings.NewReader("bytes"),
			checksum: md5Of([]byte("bytes")),
			length:   5,
			expected: ErrNotFound,
		},
	}

	for _, entry := range tests {
		t.Run(entry.name, func(t *testing.T) {
			f := newFixture(t)
			if entry.prepare != nil {
				entry.prepare(t, f)
			}

			before := treeOf(t, f.root)

			_, err := f.service.Put(testContext(), testCatalog, testVersion, testArchitecture, entry.artifact,
				entry.body, entry.checksum, entry.length, "job-1")
			str.ErrorIs(t, err, entry.expected)

			// A refused upload leaves nothing: no artifact, no half file that could be
			// mistaken for one.
			for path := range treeOf(t, f.root) {
				str.Truef(t, before[path], "a refused upload created %s", path)
			}
		})
	}
}

// The guard has to run before the body is read: refusing an oversized upload after
// streaming it is the same cost as accepting it.
func TestOversizedUploadIsRefusedBeforeTheBodyIsRead(t *testing.T) {
	f := newFixture(t)
	body := &watchedReader{reader: strings.NewReader(strings.Repeat("x", 64))}

	_, err := f.service.Put(testContext(), testCatalog, testVersion, testArchitecture, ArtifactPack,
		body, md5Of([]byte("whatever")), 8*1024*1024, "job-1")
	str.ErrorIs(t, err, ErrTooLarge)
	str.False(t, body.read, "the request body was never touched")
}

// A stream that dies halfway must leave no target and no temporary file.
func TestInterruptedUploadLeavesNoTrace(t *testing.T) {
	f := newFixture(t)
	target := filepath.Join(f.row(t).Path, f.row(t).PackFile)
	original := readAll(t, target)

	// Declares more than it delivers, which is how a truncated transfer looks.
	_, err := f.service.Put(testContext(), testCatalog, testVersion, testArchitecture, ArtifactPack,
		strings.NewReader("short"), md5Of([]byte("short")), 500, "job-1")
	str.Error(t, err)
	str.Equal(t, original, readAll(t, target), "the artifact the catalog was already serving is intact")
	str.Empty(t, leftoverTemps(t, f.row(t).Path))

	// A reader that fails outright.
	_, err = f.service.Put(testContext(), testCatalog, testVersion, testArchitecture, ArtifactPack,
		&failingReader{}, md5Of([]byte("x")), 4, "job-2")
	str.Error(t, err)
	str.Equal(t, original, readAll(t, target))
	str.Empty(t, leftoverTemps(t, f.row(t).Path))
}

// An identity is never a path: `..` in the triple has to die at validation.
func TestPutNeverReachesTheFileSystemForABadIdentity(t *testing.T) {
	f := newFixture(t)
	before := treeOf(t, f.root)

	_, err := f.service.Put(testContext(), "../..", testVersion, testArchitecture, ArtifactPack,
		strings.NewReader("bytes"), md5Of([]byte("bytes")), 5, "job-1")
	str.ErrorIs(t, err, ErrInvalidIdentity)
	str.Equal(t, 0, f.lookup.called)

	for path := range treeOf(t, f.root) {
		str.Truef(t, before[path], "%s appeared from a rejected identity", path)
	}
}

func TestPutWritesMetadataAndPublishesNothingElse(t *testing.T) {
	f := newFixture(t)
	payload := []byte(`{"compressed_checksum":"deadbeef","compressed_size":1}`)

	resolved, err := f.service.Put(testContext(), testCatalog, testVersion, testArchitecture, ArtifactMetadata,
		strings.NewReader(string(payload)), md5Of(payload), int64(len(payload)), "job-9")
	str.NoError(t, err)
	str.Equal(t, string(payload), readAll(t, resolved.FullPath))
	str.Empty(t, resolved.Checksum, "a sidecar publishes the pack's checksum, not its own")
}

func TestSanitizeJobIDKeepsFileNamesPlain(t *testing.T) {
	for _, jobID := range []string{"", "../../etc/passwd", "job/with|pipes", strings.Repeat("a", 200)} {
		sanitized := sanitizeJobID(jobID)
		str.NotEmpty(t, sanitized)
		str.NotContains(t, sanitized, "/")
		str.NotContains(t, sanitized, "..")
		str.LessOrEqual(t, len(sanitized), maxJobIDBytes)
	}
}

func TestExpectedFileNameFollowsThePushNamingRule(t *testing.T) {
	pack := expectedFileName(ArtifactPack, testCatalog, testArchitecture, testVersion)
	str.Equal(t, "ubuntu-2204-amd64-1.0.0.pdpack", pack)
	str.Equal(t, "ubuntu-2204-amd64-1.0.0.meta", expectedFileName(ArtifactMetadata, testCatalog, testArchitecture, testVersion))

	// The same derivation the push uses, so the two sides cannot drift.
	pushed := helpers.NormalizeString(fmt.Sprintf("%s-%s-%s",
		helpers.NormalizeString(testCatalog), testArchitecture, helpers.NormalizeString(testVersion)))
	str.Equal(t, pushed+".pdpack", pack)
}

type watchedReader struct {
	reader io.Reader
	read   bool
}

func (w *watchedReader) Read(p []byte) (int, error) {
	w.read = true

	return w.reader.Read(p)
}

type failingReader struct{}

func (f *failingReader) Read([]byte) (int, error) {
	return 0, errors.New("stream died")
}

func leftoverTemps(t *testing.T, folder string) []string {
	t.Helper()

	entries, err := os.ReadDir(folder)
	str.NoError(t, err)

	leftovers := []string{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			leftovers = append(leftovers, entry.Name())
		}
	}

	return leftovers
}
