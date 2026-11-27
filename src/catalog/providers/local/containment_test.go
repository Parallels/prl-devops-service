package local

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/common"

	str "github.com/stretchr/testify/require"
)

// The containment this provider used to offer was strings.HasPrefix on a path
// assembled from a manifest row. `..` survives Join and Clean, and a sibling
// directory whose name starts with the root's name passes the prefix — so the
// question "is this file inside the catalogue" was answered wrongly in both
// directions. These cases are the answer, and the tree scan at the end is the
// proof that a refused operation created nothing anywhere else either.

func newRootedProvider(t *testing.T) (*LocalProvider, string, string) {
	t.Helper()

	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	base := t.TempDir()
	root := filepath.Join(base, "catalog")
	outside := filepath.Join(base, "outside")

	str.NoError(t, os.MkdirAll(root, 0750))
	str.NoError(t, os.MkdirAll(outside, 0750))
	str.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("not yours"), 0640))

	provider := NewLocalProvider()
	accepted, err := provider.Check(ctx, "provider=local-storage;catalog_path="+root)
	str.NoError(t, err)
	str.True(t, accepted)

	return provider, root, outside
}

func TestResolveRefusesEverythingOutsideTheRoot(t *testing.T) {
	provider, root, outside := newRootedProvider(t)
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	tests := []struct {
		name     string
		path     string
		fileName string
	}{
		{name: "traversal in the path", path: "../../etc", fileName: "passwd"},
		{name: "traversal from inside the root", path: filepath.Join("ubuntu", "..", "..", "..", "etc"), fileName: "passwd"},
		{name: "absolute path outside the root", path: outside, fileName: "secret.txt"},
		{name: "sibling that only shares the prefix", path: root + "-evil", fileName: "pack.pdpack"},
		{name: "symlink pointing out of the root", path: "escape", fileName: "secret.txt"},
		{name: "empty file name", path: "ubuntu", fileName: ""},
		{name: "file name that is a traversal", path: "ubuntu", fileName: "../../etc/passwd"},
		{name: "file name carrying a separator", path: "ubuntu", fileName: "nested/pack.pdpack"},
		{name: "file name with a trailing separator", path: "ubuntu", fileName: "pack.pdpack/"},
		{name: "file name that is the current directory", path: "ubuntu", fileName: "."},
		{name: "file name with a null byte", path: "ubuntu", fileName: "pack\x00.pdpack"},
	}

	// The symlink case needs the link to exist before anything can follow it.
	str.NoError(t, os.Symlink(outside, filepath.Join(root, "escape")))

	for _, entry := range tests {
		t.Run(entry.name, func(t *testing.T) {
			_, err := provider.resolve(entry.path, entry.fileName)
			str.Errorf(t, err, "%s was accepted", entry.path+"/"+entry.fileName)
			str.False(t, os.IsNotExist(err), "a refusal must be a refusal, not an absent file that invites a retry")

			exists, err := provider.FileExists(ctx, entry.path, entry.fileName)
			str.Error(t, err)
			str.False(t, exists)
		})
	}
}

func TestResolveAcceptsWhatLivesInsideTheRoot(t *testing.T) {
	provider, root, _ := newRootedProvider(t)

	pack := filepath.Join(root, "ubuntu-2204", "ubuntu-2204-amd64.pdpack")
	str.NoError(t, os.MkdirAll(filepath.Dir(pack), 0750))
	str.NoError(t, os.WriteFile(pack, []byte("bytes"), 0640))

	tests := []struct {
		name     string
		path     string
		fileName string
		expected string
	}{
		{name: "absolute path inside the root", path: filepath.Join(root, "ubuntu-2204"),
			fileName: "ubuntu-2204-amd64.pdpack", expected: pack},
		{name: "path relative to the root", path: "ubuntu-2204",
			fileName: "ubuntu-2204-amd64.pdpack", expected: pack},
		{name: "redundant separators and dots", path: "./ubuntu-2204/.",
			fileName: "ubuntu-2204-amd64.pdpack", expected: pack},
		{name: "a hidden sidecar name", path: "ubuntu-2204", fileName: ".meta", expected: filepath.Join(root, "ubuntu-2204", ".meta")},
	}

	for _, entry := range tests {
		t.Run(entry.name, func(t *testing.T) {
			resolved, err := provider.resolve(entry.path, entry.fileName)
			str.NoError(t, err)
			str.Equal(t, entry.expected, resolved)
		})
	}
}

// A refusal that still touched the filesystem would leave the attack's fingerprints
// behind, and would mean the check happens after the damage.
func TestRefusedOperationsCreatedNothingOutsideTheRoot(t *testing.T) {
	provider, root, _ := newRootedProvider(t)
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()
	base := filepath.Dir(root)

	before := treeOf(t, base)

	adversarial := []struct {
		path     string
		fileName string
	}{
		{path: "../../etc", fileName: "host.evil"},
		{path: "..", fileName: "escape.pdpack"},
		{path: root + "-evil", fileName: "pack.pdpack"},
		{path: "ubuntu-2204", fileName: "../../escape.pdpack"},
		{path: "/", fileName: "escape.pdpack"},
	}

	for _, entry := range adversarial {
		_ = provider.CreateFolder(ctx, entry.path, entry.fileName)
		_ = provider.DeleteFolder(ctx, entry.path, entry.fileName)
		_ = provider.DeleteFile(ctx, entry.path, entry.fileName)
		_ = provider.PushFile(ctx, base, entry.path, entry.fileName)
		_ = provider.PullFile(ctx, entry.path, entry.fileName, base)
	}

	after := treeOf(t, base)

	for path := range after {
		str.Truef(t, before[path] || strings.HasPrefix(path, root+string(filepath.Separator)),
			"a refused operation wrote to %s", path)
	}
}

func TestFolderRemovalNeverTakesTheRoot(t *testing.T) {
	provider, root, _ := newRootedProvider(t)
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	str.NoError(t, os.MkdirAll(filepath.Join(root, "ubuntu-2204"), 0750))
	str.NoError(t, os.WriteFile(filepath.Join(root, "ubuntu-2204", "pack.pdpack"), []byte("bytes"), 0640))

	// Path resolving to the root with a folder name that lands back on it.
	str.Error(t, provider.DeleteFolder(ctx, ".", "."))
	str.Error(t, provider.DeleteFolder(ctx, filepath.Dir(root), filepath.Base(root)))
	str.DirExists(t, root)
	str.FileExists(t, filepath.Join(root, "ubuntu-2204", "pack.pdpack"))

	// A folder inside it is fair game.
	str.NoError(t, provider.DeleteFolder(ctx, ".", "ubuntu-2204"))
	str.NoDirExists(t, filepath.Join(root, "ubuntu-2204"))
}

func TestFoldersAndFilesAreNotWorldAccessible(t *testing.T) {
	provider, root, _ := newRootedProvider(t)
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	base := filepath.Dir(root)
	str.NoError(t, os.WriteFile(filepath.Join(base, "staging.pdpack"), []byte("bytes"), 0640))

	str.NoError(t, provider.CreateFolder(ctx, ".", "ubuntu-2204"))

	info, err := os.Stat(filepath.Join(root, "ubuntu-2204"))
	str.NoError(t, err)
	str.EqualValues(t, 0750, info.Mode().Perm(), "a catalogue directory anyone on the box can write to is one anyone can swap the contents of")

	str.NoError(t, provider.PushFile(ctx, base, "ubuntu-2204", "staging.pdpack"))

	info, err = os.Stat(filepath.Join(root, "ubuntu-2204", "staging.pdpack"))
	str.NoError(t, err)
	str.EqualValues(t, 0640, info.Mode().Perm())
}

// The bug this removes: a connection string that lost its catalog_path used to get
// a directory invented for it — $(cwd)/catalog, created 0777 — so a node silently
// started serving whatever directory matched where it happened to be started.
func TestCheckRefusesToInventADirectory(t *testing.T) {
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	workingDirectory, err := os.Getwd()
	str.NoError(t, err)
	guessed := filepath.Join(workingDirectory, "catalog")
	requireAbsent(t, guessed)

	provider := NewLocalProvider()

	accepted, err := provider.Check(ctx, "provider=local-storage")
	str.NoError(t, err)
	str.False(t, accepted, "without a catalog_path there is no answer, and inventing one is the bug")
	str.Empty(t, provider.Config.Path)
	requireAbsent(t, guessed)

	// Relative is not absolute: the answer must not depend on where the process
	// was started.
	accepted, err = provider.Check(ctx, "provider=local-storage;catalog_path=catalog")
	str.NoError(t, err)
	str.False(t, accepted)
	str.Empty(t, provider.Config.Path)
	requireAbsent(t, guessed)

	// A root from a connection this provider did not accept must not stick: these
	// instances are registered once and asked about many connections.
	accepted, err = provider.Check(ctx, "provider=s3;catalog_path=/tmp/absolutely-not-the-catalog")
	str.NoError(t, err)
	str.False(t, accepted)
	str.Empty(t, provider.Config.Path, "a rejected connection leaked its root into the provider")

	// And the same connection, complete, is accepted.
	root := filepath.Join(t.TempDir(), "catalog")
	str.NoError(t, os.MkdirAll(root, 0750))

	accepted, err = provider.Check(ctx, "provider=LOCAL-STORAGE;catalog_path="+root+"/")
	str.NoError(t, err)
	str.True(t, accepted)
	str.Equal(t, root, provider.Config.Path, "the provider name is matched case-insensitively and the path is cleaned")
}

func TestCheckIgnoresForeignProviders(t *testing.T) {
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	for _, connection := range []string{
		"provider=s3;host=s3.amazonaws.com",
		"provider=minio;host=http://minio:9000",
		"provider=;catalog_path=/srv/catalog",
		"",
	} {
		provider := NewLocalProvider()
		accepted, err := provider.Check(ctx, connection)
		str.NoErrorf(t, err, "a provider family that is not this one is a no, not an error: %q", connection)
		str.Falsef(t, accepted, connection)
		str.Emptyf(t, provider.Config.Path, connection)
	}
}

func TestUnsafeNameIsRejectedBeforeAnyFileSystemCall(t *testing.T) {
	for _, name := range []string{"", ".", "..", "a/b", "a\\b", "pack/", "\x00"} {
		str.Falsef(t, common.IsSafeBasename(name), "%q is not a file name", name)
	}

	for _, name := range []string{"pack.pdpack", ".meta", "ubuntu-2204_amd64", "v1.0.0"} {
		str.Truef(t, common.IsSafeBasename(name), "%q is a file name", name)
	}
}

func TestIsSafePathSegmentIsStricterThanBasename(t *testing.T) {
	for _, value := range []string{"ubuntu-2204", "amd64", "1.0.0", "vm_image", "Windows11"} {
		str.Truef(t, common.IsSafePathSegment(value), "%q is an identity", value)
	}

	// Anything that could bend a URL, a filename or a log line out of shape.
	for _, value := range []string{"", ".", "..", "a/b", "a b", "a;b", "a=b", "../x", "a%2Fb", "a\nb", "ünicode"} {
		str.Falsef(t, common.IsSafePathSegment(value), "%q is not an identity", value)
	}
}

func treeOf(t *testing.T, root string) map[string]bool {
	t.Helper()

	paths := map[string]bool{}

	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		paths[path] = true

		return nil
	})
	str.NoError(t, err)

	return paths
}

func requireAbsent(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Stat(path); err == nil {
		t.Fatalf("%s exists; the provider created a directory it was never given", path)
	}
}
