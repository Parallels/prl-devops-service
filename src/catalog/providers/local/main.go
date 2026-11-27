package local

// Local provider: catalog packs that live in a directory on the machine doing the
// work. It is the same-node transport — the catalog node reading its own disk, and
// a host reading its cache — and it is what `provider=local-storage;catalog_path=…`
// selects. Serving those same bytes to *other* machines is a different provider
// (providers/localhttp), because bytes on this disk are not reachable from there.
//
// Every path this provider touches goes through common's containment helpers. The
// version this replaces asked strings.HasPrefix, in ten places, about paths built
// from a manifest row it had no reason to trust.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/common"
	"github.com/Parallels/prl-devops-service/compressor"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/writers"

	"github.com/cjlapao/common-go/helper"
)

const providerName = constants.LocalStorageProviderType

const (
	// Folders 0750 and files 0640, not os.ModePerm. A pack is a machine image: the
	// operator's catalogue is not world-readable, and a catalogue directory that
	// anyone on the box can write to is a directory anyone on the box can swap the
	// contents of.
	directoryMode os.FileMode = 0750
	fileMode      os.FileMode = 0640

	// maxMemoryFetch bounds PullFileToMemory. Metadata is a small JSON sidecar; a
	// pack asked for this way is a mistake worth refusing rather than a request to
	// read a multi-gigabyte image into RAM.
	maxMemoryFetch = 0.5 * 1024 * 1024
)

type LocalProviderConfig struct {
	Path string
}

// LocalProvider is one instance per job. JobId and currentAction are per-operation
// state on a value that lives in the service's provider list, so they are guarded
// and, more importantly, a single instance is not shared across concurrent jobs —
// two pulls writing progress under each other's job id is worse than a mutex
// hiding the race.
type LocalProvider struct {
	Config LocalProviderConfig

	stateMutex    sync.RWMutex
	JobId         string
	currentAction string
}

func NewLocalProvider() *LocalProvider {
	return &LocalProvider{
		Config: LocalProviderConfig{},
	}
}

func (s *LocalProvider) Name() string {
	return providerName
}

func (s *LocalProvider) CanStream() bool {
	return false
}

func (s *LocalProvider) GetProviderMeta(ctx basecontext.ApiContext) map[string]string {
	result := map[string]string{
		common.PROVIDER_VAR_NAME: providerName,
	}
	if s.Config.Path != "" {
		result["catalog_path"] = s.Config.Path
	}

	return result
}

func (s *LocalProvider) GetProviderRootPath(ctx basecontext.ApiContext) string {
	return s.Config.Path
}

func (s *LocalProvider) SetJobId(jobId string) {
	s.stateMutex.Lock()
	defer s.stateMutex.Unlock()
	s.JobId = jobId
}

func (s *LocalProvider) SetCurrentAction(action string) {
	s.stateMutex.Lock()
	defer s.stateMutex.Unlock()
	s.currentAction = action
}

func (s *LocalProvider) jobId() string {
	s.stateMutex.RLock()
	defer s.stateMutex.RUnlock()

	return s.JobId
}

func (s *LocalProvider) currentActionName() string {
	s.stateMutex.RLock()
	defer s.stateMutex.RUnlock()

	return s.currentAction
}

// Check decides whether this provider serves the connection and, if so, adopts the
// root it names.
//
// catalog_path is mandatory and an answer is not invented for it. The previous
// behaviour — default to $(cwd)/catalog, created 0777 — meant a node whose
// connection string lost a field silently started serving a directory nobody chose,
// in whatever directory the process happened to start in, and created it with
// permissions that let anyone on the machine write into it.
//
// Parsing happens into locals and the config is only written when the answer is
// true: these instances are registered once and asked about many connections, and
// a root remembered from a connection this provider rejected would be served to the
// next one.
func (s *LocalProvider) Check(ctx basecontext.ApiContext, connection string) (bool, error) {
	provider := ""
	catalogPath := ""

	for _, part := range strings.Split(connection, ";") {
		part = strings.TrimSpace(part)
		lowered := strings.ToLower(part)

		switch {
		case strings.HasPrefix(lowered, common.PROVIDER_VAR_NAME+"="):
			provider = strings.TrimSpace(part[len(common.PROVIDER_VAR_NAME)+1:])
		case strings.HasPrefix(lowered, "catalog_path="):
			catalogPath = strings.TrimSpace(part[len("catalog_path="):])
		}
	}

	if provider == "" || !strings.EqualFold(provider, providerName) {
		return false, nil
	}

	if catalogPath == "" {
		ctx.LogWarnf("%s connection carries no catalog_path; refusing to guess a directory", providerName)

		return false, nil
	}

	if !filepath.IsAbs(catalogPath) {
		ctx.LogWarnf("%s catalog_path %q is not absolute; refusing a directory relative to the working copy", providerName, catalogPath)

		return false, nil
	}

	s.Config.Path = filepath.Clean(catalogPath)

	return true, nil
}

// resolve is the single place this provider turns (path, name) into a file it is
// willing to touch. See common.ResolveWithinRoot for what it guarantees.
func (s *LocalProvider) resolve(path, name string) (string, error) {
	if s.Config.Path == "" {
		return "", common.ErrNoRoot
	}

	target, err := common.ResolveWithinRoot(s.Config.Path, path, name)
	if err != nil {
		return "", fmt.Errorf("%w: %q", err, filepath.Join(path, name))
	}

	return target, nil
}

func (s *LocalProvider) PushFile(ctx basecontext.ApiContext, localRoot, path, filename string) error {
	// The source is wherever the job put it — a staging directory outside the
	// catalogue. Only the destination has to be inside the root.
	srcPath := filepath.Clean(filepath.Join(localRoot, filename))

	destPath, err := s.resolve(path, filename)
	if err != nil {
		return err
	}

	srcFile, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	srcInfo, err := srcFile.Stat()
	if err != nil {
		return err
	}

	destFile, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fileMode)
	if err != nil {
		return err
	}
	defer destFile.Close()

	action := s.currentActionName()
	if action == "" {
		action = constants.ActionUploadingPackFile
	}

	pr := writers.NewProgressFileReader(srcFile, srcInfo.Size(), action)
	pr.SetJobId(s.jobId())
	pr.SetCorrelationId(s.jobId())
	pr.SetPrefix("Uploading")

	_, err = io.Copy(destFile, pr)

	return err
}

func (s *LocalProvider) PullFile(ctx basecontext.ApiContext, path, filename, destination string) error {
	srcPath, err := s.resolve(path, filename)
	if err != nil {
		return err
	}

	// The destination is the caller's cache directory, deliberately not inside the
	// catalogue root. The name is still validated: it comes from a manifest row.
	if !common.IsSafeBasename(filename) {
		return fmt.Errorf("%w: %q", common.ErrUnsafeName, filename)
	}

	destPath := filepath.Clean(filepath.Join(destination, filename))

	srcFile, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	destFile, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fileMode)
	if err != nil {
		return err
	}
	defer destFile.Close()

	_, err = io.Copy(destFile, srcFile)

	return err
}

func (s *LocalProvider) PullFileAndDecompress(ctx basecontext.ApiContext, path, filename, destination string) error {
	srcPath, err := s.resolve(path, filename)
	if err != nil {
		return err
	}

	tempFile, err := os.CreateTemp("", "local-pull-decompress-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temporary file: %w", err)
	}

	tempPath := tempFile.Name()
	tempFile.Close()
	defer os.Remove(tempPath)

	srcFile, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	tmpFile, err := os.Create(filepath.Clean(tempPath))
	if err != nil {
		return err
	}
	defer tmpFile.Close()

	if _, err = io.Copy(tmpFile, srcFile); err != nil {
		return fmt.Errorf("failed to copy to temporary file: %w", err)
	}

	tmpFile.Close()

	if err := compressor.DecompressFileWithStepChannel(ctx, tempPath, destination, nil, s.jobId(), constants.ActionDecompressor); err != nil {
		return fmt.Errorf("decompression failed: %w", err)
	}

	return nil
}

func (s *LocalProvider) PullFileToMemory(ctx basecontext.ApiContext, path string, filename string) ([]byte, error) {
	ctx.LogInfof("Pulling file %s", filename)

	srcPath, err := s.resolve(path, filename)
	if err != nil {
		return nil, err
	}

	srcFile, err := os.Open(srcPath)
	if err != nil {
		return nil, err
	}
	defer srcFile.Close()

	fileInfo, err := srcFile.Stat()
	if err != nil {
		return nil, err
	}

	if fileInfo.Size() > int64(maxMemoryFetch) {
		return nil, fmt.Errorf("%s is %d bytes, past the %d byte limit for reading into memory",
			filename, fileInfo.Size(), int64(maxMemoryFetch))
	}

	fileContent := make([]byte, fileInfo.Size())
	if _, err = io.ReadFull(srcFile, fileContent); err != nil {
		return nil, err
	}

	return fileContent, nil
}

func (s *LocalProvider) DeleteFile(ctx basecontext.ApiContext, path string, fileName string) error {
	filePath, err := s.resolve(path, fileName)
	if err != nil {
		return err
	}

	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		return nil
	}

	return os.Remove(filePath)
}

func (s *LocalProvider) FileChecksum(ctx basecontext.ApiContext, path string, fileName string) (string, error) {
	fullPath, err := s.resolve(path, fileName)
	if err != nil {
		return "", err
	}

	return helpers.GetFileMD5Checksum(fullPath)
}

func (s *LocalProvider) FileExists(ctx basecontext.ApiContext, path string, fileName string) (bool, error) {
	fullPath, err := s.resolve(path, fileName)
	if err != nil {
		return false, err
	}

	return helper.FileExists(fullPath), nil
}

func (s *LocalProvider) CreateFolder(ctx basecontext.ApiContext, path string, folderName string) error {
	if !common.IsSafeBasename(folderName) {
		return fmt.Errorf("%w: %q", common.ErrUnsafeName, folderName)
	}

	folderPath, err := s.resolve(path, folderName)
	if err != nil {
		return err
	}

	if err := common.RejectIfRoot(s.Config.Path, folderPath); err != nil {
		return err
	}

	if _, err := os.Stat(folderPath); os.IsNotExist(err) {
		return os.MkdirAll(folderPath, directoryMode)
	} else if err != nil {
		return err
	}

	return nil
}

func (s *LocalProvider) DeleteFolder(ctx basecontext.ApiContext, path string, folderName string) error {
	if !common.IsSafeBasename(folderName) {
		return fmt.Errorf("%w: %q", common.ErrUnsafeName, folderName)
	}

	folderPath, err := s.resolve(path, folderName)
	if err != nil {
		return err
	}

	// The root is the whole catalogue: a caller that reached this call with the
	// root as its argument meant one folder, and removing everything is not a
	// reasonable reading of that.
	if err := common.RejectIfRoot(s.Config.Path, folderPath); err != nil {
		return err
	}

	if _, err := os.Stat(folderPath); os.IsNotExist(err) {
		return nil
	}

	return os.RemoveAll(folderPath)
}

func (s *LocalProvider) FolderExists(ctx basecontext.ApiContext, path string, folderName string) (bool, error) {
	if !common.IsSafeBasename(folderName) {
		return false, fmt.Errorf("%w: %q", common.ErrUnsafeName, folderName)
	}

	fullPath, err := s.resolve(path, folderName)
	if err != nil {
		return false, err
	}

	info, err := os.Stat(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}

		return false, err
	}

	return info.IsDir(), nil
}

func (s *LocalProvider) FileSize(ctx basecontext.ApiContext, path string, fileName string) (int64, error) {
	fullPath, err := s.resolve(path, fileName)
	if err != nil {
		return 0, err
	}

	fileInfo, err := os.Stat(fullPath)
	if err != nil {
		return 0, err
	}

	return fileInfo.Size(), nil
}
