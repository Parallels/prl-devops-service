package catalog

import (
	"errors"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/interfaces"
	syserrors "github.com/Parallels/prl-devops-service/errors"

	str "github.com/stretchr/testify/require"
)

// Provider selection asked each provider whether it serves a connection string, and
// the first one that answered with an error ended the loop. Since the connection
// string is one string inspected by every provider in turn, a single provider that
// chokes on it — a malformed field, an unreachable credential check — decided the
// outcome for all the others, including the one that could have served the pull.
// The loop's only real failure is "nobody volunteered".

type stubProvider struct {
	name       string
	checkErr   error
	volunteers bool
	checks     int
}

func (s *stubProvider) Name() string { return s.name }

func (s *stubProvider) Check(ctx basecontext.ApiContext, connection string) (bool, error) {
	s.checks++

	return s.volunteers, s.checkErr
}

func (s *stubProvider) CanStream() bool                                              { return false }
func (s *stubProvider) SetJobId(jobId string)                                        {}
func (s *stubProvider) SetCurrentAction(action string)                               {}
func (s *stubProvider) GetProviderRootPath(ctx basecontext.ApiContext) string        { return "" }
func (s *stubProvider) GetProviderMeta(ctx basecontext.ApiContext) map[string]string { return nil }
func (s *stubProvider) FileChecksum(ctx basecontext.ApiContext, path, name string) (string, error) {
	return "", nil
}
func (s *stubProvider) FileSize(ctx basecontext.ApiContext, path, name string) (int64, error) {
	return 0, nil
}
func (s *stubProvider) FileExists(ctx basecontext.ApiContext, path, name string) (bool, error) {
	return false, nil
}
func (s *stubProvider) PushFile(ctx basecontext.ApiContext, rootLocalPath, path, filename string) error {
	return nil
}
func (s *stubProvider) PullFile(ctx basecontext.ApiContext, path, filename, rootDestination string) error {
	return nil
}
func (s *stubProvider) PullFileAndDecompress(ctx basecontext.ApiContext, path, filename, destination string) error {
	return nil
}
func (s *stubProvider) PullFileToMemory(ctx basecontext.ApiContext, path, filename string) ([]byte, error) {
	return nil, nil
}
func (s *stubProvider) DeleteFile(ctx basecontext.ApiContext, path, fileName string) error {
	return nil
}
func (s *stubProvider) CreateFolder(ctx basecontext.ApiContext, path, folderName string) error {
	return nil
}
func (s *stubProvider) DeleteFolder(ctx basecontext.ApiContext, path, folderName string) error {
	return nil
}
func (s *stubProvider) FolderExists(ctx basecontext.ApiContext, path, folderName string) (bool, error) {
	return false, nil
}

func newServiceWith(providers ...interfaces.RemoteStorageService) *CatalogManifestService {
	ctx := basecontext.NewBaseContext()
	ctx.DisableLog()

	return &CatalogManifestService{ctx: ctx, remoteServices: providers}
}

func TestProviderThatErrorsDoesNotVetoTheOthers(t *testing.T) {
	broken := &stubProvider{name: "broken", checkErr: errors.New("malformed connection")}
	brokenButWouldVolunteer := &stubProvider{name: "loud-and-right", checkErr: errors.New("transient"), volunteers: true}
	working := &stubProvider{name: "working", volunteers: true}

	service := newServiceWith(broken, working)

	selected, err := service.GetProviderFromConnection("provider=local-storage;catalog_path=/srv/catalog")
	str.NoError(t, err, "a provider that cannot read the connection is one opinion, not an answer")
	str.Equal(t, "working", selected.Name())
	str.Equal(t, 1, broken.checks, "the provider before it was still asked")

	// The error is only tolerated on the way to a match: a provider that errors and
	// volunteers is not a provider that can serve anything.
	service = newServiceWith(brokenButWouldVolunteer, working)
	selected, err = service.GetProviderFromConnection("provider=local-storage;catalog_path=/srv/catalog")
	str.NoError(t, err)
	str.Equal(t, "working", selected.Name())
}

func TestNothingVolunteeringIsTheOnlyFailure(t *testing.T) {
	service := newServiceWith(
		&stubProvider{name: "one", checkErr: errors.New("cannot parse")},
		&stubProvider{name: "two", volunteers: false},
		&stubProvider{name: "three", checkErr: errors.New("cannot reach the credential store")},
	)

	_, err := service.GetProviderFromConnection("provider=nobody")
	str.Error(t, err)
	str.Contains(t, err.Error(), "remote storage service was not found",
		"the caller hears that nothing matched, not the internal complaints")
	str.IsType(t, (*syserrors.SystemError)(nil), err, "the 404 the API layer turns into a status code")
}

func TestFirstVolunteerWins(t *testing.T) {
	first := &stubProvider{name: "first", volunteers: true}
	second := &stubProvider{name: "second", volunteers: true}

	selected, err := newServiceWith(first, second).GetProviderFromConnection("provider=local-storage")
	str.NoError(t, err)
	str.Equal(t, "first", selected.Name(), "registration order still decides which of two matching providers serves")
	str.Equal(t, 0, second.checks, "the loop stops at the first match")
}
