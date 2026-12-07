package localhttp

// Reading a machine out of a catalog node: the questions a host asks before it commits
// to a download (does it exist, how big, what checksum does the node publish) and the
// download itself, which is not finished until the bytes match that checksum.

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/common"
	"github.com/Parallels/prl-devops-service/compressor"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/writers"
)

func (s *HttpProvider) FileChecksum(ctx basecontext.ApiContext, path string, fileName string) (string, error) {
	url, err := s.artifactURL(fileName)
	if err != nil {
		return "", err
	}

	response, err := s.head(ctx, url)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()

	if checksum := response.Header.Get(constants.CatalogLocalHTTPChecksumHeader); checksum != "" {
		return checksum, nil
	}

	switch response.StatusCode {
	case http.StatusOK:
		// The bytes are there and the node did not say what they hash to — an older
		// node, or a proxy that ate the header. Say so, and hand back something that
		// cannot be mistaken for the published checksum.
		fallback := fmt.Sprintf("unpublished-%d-%s", response.ContentLength, response.Header.Get("Last-Modified"))
		ctx.LogWarnf("%s node published no checksum for %s; using %q, which will not match a stored one", providerName, fileName, fallback)

		return fallback, nil
	case http.StatusNotFound:
		return "", fmt.Errorf("the catalog node has no %s: %s", fileName, answer(response))
	default:
		return "", fmt.Errorf("%s", answer(response))
	}
}

func (s *HttpProvider) FileSize(ctx basecontext.ApiContext, path string, fileName string) (int64, error) {
	url, err := s.artifactURL(fileName)
	if err != nil {
		return -1, err
	}

	response, err := s.head(ctx, url)
	if err != nil {
		return -1, err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return -1, fmt.Errorf("%s", answer(response))
	}

	if response.ContentLength > 0 {
		return response.ContentLength, nil
	}

	return -1, nil
}

func (s *HttpProvider) FileExists(ctx basecontext.ApiContext, path string, fileName string) (bool, error) {
	url, err := s.artifactURL(fileName)
	if err != nil {
		return false, err
	}

	response, err := s.head(ctx, url)
	if err != nil {
		return false, err
	}
	defer response.Body.Close()

	return response.StatusCode == http.StatusOK, nil
}

// FolderExists has no answer over these endpoints: they serve two files per machine
// and no directories. Saying so is better than guessing, which is what a provider
// returning true for everything does.
func (s *HttpProvider) FolderExists(ctx basecontext.ApiContext, path string, folderName string) (bool, error) {
	return false, fmt.Errorf("the %s endpoints serve artifacts, not folders", providerName)
}

// CreateFolder is a no-op, and a true one: the node creates the folder as part of
// accepting an upload. A provider that demanded the directory exist first would make
// the first push to an empty catalogue fail for no reason.
func (s *HttpProvider) CreateFolder(ctx basecontext.ApiContext, path string, folderName string) error {
	return nil
}

// DeleteFile refuses. A machine is removed by the catalog, which takes the row with
// it; a provider that could delete the bytes without the row would leave a catalog
// that lists a machine nothing can serve.
func (s *HttpProvider) DeleteFile(ctx basecontext.ApiContext, path string, fileName string) error {
	return fmt.Errorf("the %s endpoints do not delete artifacts; remove the catalog manifest instead", providerName)
}

func (s *HttpProvider) DeleteFolder(ctx basecontext.ApiContext, path string, folderName string) error {
	return fmt.Errorf("the %s endpoints do not delete folders; remove the catalog manifest instead", providerName)
}

func (s *HttpProvider) head(ctx basecontext.ApiContext, url string) (*http.Response, error) {
	request, err := s.newRequest(ctx, http.MethodHead, url, nil, 0)
	if err != nil {
		return nil, err
	}

	return s.client.Do(request)
}

// PullFile downloads one artifact and will not report success about bytes it did not
// verify. The node publishes the checksum of what it is serving; if the arrived bytes
// are not that, the file is removed and the caller is told, so a host never imports a
// machine that failed halfway.
func (s *HttpProvider) PullFile(ctx basecontext.ApiContext, path string, fileName string, destination string) error {
	url, err := s.artifactURL(fileName)
	if err != nil {
		return err
	}

	request, err := s.newRequest(ctx, http.MethodGet, url, nil, 0)
	if err != nil {
		return err
	}

	response, err := s.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s", answer(response))
	}

	expected := response.Header.Get(constants.CatalogLocalHTTPChecksumHeader)
	if expected == "" {
		// A download whose integrity nobody vouched for is not a download. The
		// endpoints always set this header; its absence means something between here
		// and the node rewrote the answer.
		return fmt.Errorf("the catalog node served %s without a checksum; refusing bytes nobody vouched for", fileName)
	}

	if !common.IsSafeBasename(fileName) {
		return fmt.Errorf("%w: %q", common.ErrUnsafeName, fileName)
	}

	if err := os.MkdirAll(destination, directoryMode); err != nil {
		return err
	}

	destPath := filepath.Clean(filepath.Join(destination, fileName))

	// The temporary name is what makes a failure invisible: the finished file only
	// ever exists under its real name, so a host that lost its connection mid-download
	// keeps a cache it can trust rather than a cache with a plausible-looking half in
	// it.
	tempPath := destPath + ".part"

	tempFile, err := os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fileMode)
	if err != nil {
		return err
	}

	hasher := md5.New()
	action := s.currentActionName()
	if action == "" {
		action = constants.ActionDownloadingPackFile
	}

	reader := writers.NewProgressReader(io.TeeReader(response.Body, hasher), response.ContentLength, action)
	reader.SetJobId(s.jobId())
	reader.SetCorrelationId(s.jobId())
	reader.SetPrefix("Downloading")

	if _, err := io.Copy(tempFile, reader); err != nil {
		tempFile.Close()
		os.Remove(tempPath)

		return err
	}

	if err := tempFile.Close(); err != nil {
		os.Remove(tempPath)

		return err
	}

	if actual := hex.EncodeToString(hasher.Sum(nil)); !strings.EqualFold(actual, expected) {
		os.Remove(tempPath)

		return fmt.Errorf("downloaded %s does not match the checksum the node published: expected %s, got %s", fileName, expected, actual)
	}

	if err := os.Rename(tempPath, destPath); err != nil {
		os.Remove(tempPath)

		return err
	}

	return os.Chmod(destPath, fileMode)
}

// PullFileAndDecompress pulls to a scratch file next to the destination and unpacks
// from there, so a pack is never left lying in the directory that holds machines.
func (s *HttpProvider) PullFileAndDecompress(ctx basecontext.ApiContext, path string, fileName string, destination string) error {
	if !common.IsSafeBasename(fileName) {
		return fmt.Errorf("%w: %q", common.ErrUnsafeName, fileName)
	}

	if err := os.MkdirAll(destination, directoryMode); err != nil {
		return err
	}

	scratch, err := os.MkdirTemp(destination, ".localhttp-pull-")
	if err != nil {
		return err
	}

	defer os.RemoveAll(scratch)

	if err := s.PullFile(ctx, path, fileName, scratch); err != nil {
		return err
	}

	if err := compressor.DecompressFileWithStepChannel(ctx, filepath.Join(scratch, fileName), destination, nil, s.jobId(), constants.ActionDecompressor); err != nil {
		return fmt.Errorf("decompression failed: %w", err)
	}

	return nil
}

// PullFileToMemory is for the sidecar. The bound is not politeness: an unbounded read
// of a URL someone else controls turns a metadata fetch into an out-of-memory kill.
func (s *HttpProvider) PullFileToMemory(ctx basecontext.ApiContext, path string, fileName string) ([]byte, error) {
	url, err := s.artifactURL(fileName)
	if err != nil {
		return nil, err
	}

	response, err := s.head(ctx, url)
	if err != nil {
		return nil, err
	}

	if response.StatusCode != http.StatusOK {
		body := answer(response)
		response.Body.Close()

		return nil, fmt.Errorf("%s", body)
	}

	if response.ContentLength > maxMemoryFetch {
		response.Body.Close()

		return nil, fmt.Errorf("%s is %d bytes, too large to read into memory; it is not a sidecar", fileName, response.ContentLength)
	}

	response.Body.Close()

	request, err := s.newRequest(ctx, http.MethodGet, url, nil, 0)
	if err != nil {
		return nil, err
	}

	get, err := s.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer get.Body.Close()

	if get.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s", answer(get))
	}

	content, err := io.ReadAll(io.LimitReader(get.Body, maxMemoryFetch+1))
	if err != nil {
		return nil, err
	}

	if int64(len(content)) > maxMemoryFetch {
		return nil, fmt.Errorf("%s is larger than %d bytes, which is not a sidecar", fileName, maxMemoryFetch)
	}

	return content, nil
}

// PushFile hands one artifact to the node. The checksum is computed here and declared
// before a single byte of the body is sent, which is what lets the node refuse tampered
// or truncated bytes without having stored them.
