package localcatalog

import (
	"crypto/md5"
	"encoding/hex"
	"errors"

	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	data_interfaces "github.com/Parallels/prl-devops-service/data/interfaces"
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/helpers"

	str "github.com/stretchr/testify/require"
)

// This package decides whether a byte range of the catalog is reachable, from a
// three-segment URL and a database row that nobody promised was honest. Everything
// below is a way that decision could go wrong: a row naming a file outside the root,
// a symlink under the root pointing out of it, a sibling directory sharing the
// root's prefix, an upload that publishes itself before the row exists, a refused
// upload that still left bytes on disk.

const (
	testCatalog      = "ubuntu-2204"
	testVersion      = "1.0.0"
	testArchitecture = "amd64"
)

type fakeLookup struct {
	rows    map[string]*data_models.CatalogManifest
	called  int
	failure error
}

func (f *fakeLookup) GetCatalogManifestsByCatalogIdVersionAndArch(ctx basecontext.ApiContext, catalogId, version, arch string) (*data_models.CatalogManifest, error) {
	f.called++

	if f.failure != nil {
		return nil, f.failure
	}

	row, ok := f.rows[identityKey(catalogId, version, arch)]
	if !ok {
		// The same sentinel the real lookup returns: this package distinguishes "no
		// such row" from "the database is down", and that distinction is only real
		// if the fake speaks it too.
		return nil, data_interfaces.ErrCatalogManifestNotFound
	}

	return row, nil
}

func identityKey(catalogId, version, arch string) string {
	return strings.ToLower(helpers.NormalizeString(catalogId)) + "|" +
		strings.ToLower(helpers.NormalizeString(version)) + "|" +
		strings.ToLower(helpers.NormalizeString(arch))
}

type fixture struct {
	service *Service
	lookup  *fakeLookup
	root    string
}

// newFixture builds a service over a temporary root with one honest row for
// ubuntu-2204/1.0.0/amd64 and the two files that row names.
func newFixture(t *testing.T) *fixture {
	t.Helper()

	root := t.TempDir()

	packName := expectedFileName(ArtifactPack, testCatalog, testArchitecture, testVersion)
	metadataName := expectedFileName(ArtifactMetadata, testCatalog, testArchitecture, testVersion)

	folder := filepath.Join(root, testCatalog)
	str.NoError(t, os.MkdirAll(folder, 0750))
	str.NoError(t, os.WriteFile(filepath.Join(folder, packName), []byte("pack bytes"), 0640))
	str.NoError(t, os.WriteFile(filepath.Join(folder, metadataName),
		[]byte(`{"compressed_checksum":"`+md5Of([]byte("pack bytes"))+`","compressed_size":9}`), 0640))

	lookup := &fakeLookup{rows: map[string]*data_models.CatalogManifest{
		identityKey(testCatalog, testVersion, testArchitecture): {
			ID:           "row-1",
			CatalogId:    testCatalog,
			Name:         testCatalog + "-" + testArchitecture + "-" + testVersion,
			Version:      testVersion,
			Architecture: testArchitecture,
			Path:         folder,
			PackFile:     packName,
			MetadataFile: metadataName,
		},
	}}

	service, err := New(lookup, root, 1024*1024)
	str.NoError(t, err)

	return &fixture{service: service, lookup: lookup, root: root}
}

func (f *fixture) row(t *testing.T) *data_models.CatalogManifest {
	t.Helper()

	return f.lookup.rows[identityKey(testCatalog, testVersion, testArchitecture)]
}

func (f *fixture) mutateRow(t *testing.T, change func(*data_models.CatalogManifest)) {
	t.Helper()

	change(f.row(t))
}

func testContext() basecontext.ApiContext {
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	return ctx
}

func md5Of(content []byte) string {
	sum := md5.Sum(content)

	return hex.EncodeToString(sum[:])
}

func TestResolveServesBothArtifacts(t *testing.T) {
	f := newFixture(t)
	ctx := testContext()

	pack, err := f.service.Resolve(ctx, testCatalog, testVersion, testArchitecture, ArtifactPack)
	str.NoError(t, err)
	str.Equal(t, "pack bytes", readAll(t, pack.FullPath))
	str.EqualValues(t, len("pack bytes"), pack.Size)
	str.Equal(t, md5Of([]byte("pack bytes")), pack.Checksum,
		"the checksum advertised for a pack is the one the catalog published in its sidecar")
	str.False(t, pack.ModTime.IsZero())

	metadata, err := f.service.Resolve(ctx, testCatalog, testVersion, testArchitecture, ArtifactMetadata)
	str.NoError(t, err)
	str.Contains(t, readAll(t, metadata.FullPath), "compressed_checksum")
	str.Equal(t, md5Of([]byte(readAll(t, metadata.FullPath))), metadata.Checksum,
		"a sidecar carries no published checksum of its own, so the node vouches for the transfer by hashing it; "+
			"without this a strict client refuses the first file of every pull")
}

func TestResolveRejections(t *testing.T) {
	tests := []struct {
		name     string
		prepare  func(t *testing.T, f *fixture)
		artifact Artifact
		expected error
	}{
		{
			name: "unknown triple",
			prepare: func(t *testing.T, f *fixture) {
				delete(f.lookup.rows, identityKey(testCatalog, testVersion, testArchitecture))
			},
			expected: ErrNotFound,
		},
		{
			name: "tainted",
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.Tainted = true })
			},
			expected: ErrTainted,
		},
		{
			name: "revoked",
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.Revoked = true })
			},
			expected: ErrRevoked,
		},
		{
			name: "pack name drifted from the naming rule",
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.PackFile = "someone-elses.pdpack" })
			},
			expected: ErrNameMismatch,
		},
		{
			name:     "metadata name drifted",
			artifact: ArtifactMetadata,
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.MetadataFile = "../escape.meta" })
			},
			expected: ErrNameMismatch,
		},
		{
			name: "row path leaves the root",
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.Path = filepath.Dir(f.root) })
			},
			expected: ErrNotFound,
		},
		{
			name: "row path reaches the root's sibling that shares its prefix",
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.Path = f.root + "-evil" })
			},
			expected: ErrNotFound,
		},
		{
			name: "row path walks out with dot dot",
			prepare: func(t *testing.T, f *fixture) {
				f.mutateRow(t, func(row *data_models.CatalogManifest) { row.Path = filepath.Join(f.root, "..", "..", "etc") })
			},
			expected: ErrNotFound,
		},
		{
			name: "pack missing from disk",
			prepare: func(t *testing.T, f *fixture) {
				str.NoError(t, os.Remove(filepath.Join(f.row(t).Path, f.row(t).PackFile)))
			},
			expected: ErrNotFound,
		},
	}

	for _, entry := range tests {
		t.Run(entry.name, func(t *testing.T) {
			f := newFixture(t)
			entry.prepare(t, f)

			_, err := f.service.Resolve(testContext(), testCatalog, testVersion, testArchitecture, entry.artifact)
			str.ErrorIs(t, err, entry.expected)
		})
	}
}

// A symlink planted inside the root is the case a textual check cannot see: the path
// still reads as if it had not moved.
func TestResolveRefusesASymlinkThatEscapes(t *testing.T) {
	f := newFixture(t)

	outside := t.TempDir()

	str.NoError(t, os.WriteFile(filepath.Join(outside, "victim.pdpack"), []byte("somebody else's machine"), 0640))

	row := f.row(t)

	str.NoError(t, os.Remove(filepath.Join(row.Path, row.PackFile)))
	str.NoError(t, os.Symlink(filepath.Join(outside, "victim.pdpack"), filepath.Join(row.Path, row.PackFile)))

	_, err := f.service.Resolve(testContext(), testCatalog, testVersion, testArchitecture, ArtifactPack)
	str.ErrorIs(t, err, ErrNotFound)

	_, statErr := os.Stat(filepath.Join(outside, "victim.pdpack"))
	str.NoError(t, statErr, "the file outside the root is untouched")
}

// The point of collapsing "not there" and "not mine" into one error: the endpoint
// must not tell an attacker which directories exist on the catalog node.
func TestOutsideRootIsIndistinguishableFromMissing(t *testing.T) {
	outside := newFixture(t)
	outside.mutateRow(t, func(row *data_models.CatalogManifest) { row.Path = "/etc" })

	missing := newFixture(t)
	str.NoError(t, os.Remove(filepath.Join(missing.row(t).Path, missing.row(t).PackFile)))

	_, missingErr := missing.service.Resolve(testContext(), testCatalog, testVersion, testArchitecture, ArtifactPack)
	_, outsideErr := outside.service.Resolve(testContext(), testCatalog, testVersion, testArchitecture, ArtifactPack)
	str.ErrorIs(t, outsideErr, ErrNotFound)
	str.ErrorIs(t, missingErr, ErrNotFound)
	str.Equal(t, missingErr.Error(), outsideErr.Error(),
		"the two answers have to be identical, including their text")
}

func TestResolveRejectsAHostileTripleBeforeTheDatabase(t *testing.T) {
	for _, triple := range [][3]string{
		{"../../etc", testVersion, testArchitecture},
		{testCatalog, "..", testArchitecture},
		{testCatalog, testVersion, "amd64/../../../etc"},
		{"", testVersion, testArchitecture},
		{testCatalog, "1.0.0\n", testArchitecture},
		{testCatalog, "amd;64", testArchitecture},
	} {
		f := newFixture(t)

		_, err := f.service.Resolve(testContext(), triple[0], triple[1], triple[2], ArtifactPack)
		str.ErrorIsf(t, err, ErrInvalidIdentity, "%v", triple)
		str.Equal(t, 0, f.lookup.called, "a rejected identity must not cost a database query, let alone a file open")
	}
}

func TestResolveReportsADatabaseFailureAsItself(t *testing.T) {
	f := newFixture(t)
	f.lookup.failure = errors.New("connection reset")

	_, err := f.service.Resolve(testContext(), testCatalog, testVersion, testArchitecture, ArtifactPack)
	str.Error(t, err)
	str.NotErrorIs(t, err, ErrNotFound, "a dead database is not evidence that the manifest is missing")
}

func TestResolveNeedsAUsableRoot(t *testing.T) {
	f := newFixture(t)

	_, err := New(f.lookup, "", 1024)
	str.ErrorIs(t, err, ErrNoRoot)

	_, err = New(f.lookup, "relative/catalog", 1024)
	str.ErrorIs(t, err, ErrNoRoot)

	_, err = New(f.lookup, string(filepath.Separator), 1024)
	str.ErrorIs(t, err, ErrNoRoot, "a catalogue rooted at / is a file-read primitive over the whole machine")
}

func readAll(t *testing.T, path string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Clean(path))
	str.NoError(t, err)

	return string(content)
}

func treeOf(t *testing.T, root string) map[string]bool {
	t.Helper()

	paths := map[string]bool{}
	str.NoError(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		paths[path] = true

		return nil
	}))

	return paths
}
