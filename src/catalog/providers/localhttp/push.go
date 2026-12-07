package localhttp

// Writing a machine into a catalog node. The checksum travels with the bytes rather than
// being read back afterwards, so the node can refuse what it did not receive instead of
// discovering the difference later, on somebody else's pull.

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/writers"
)

func (s *HttpProvider) PushFile(ctx basecontext.ApiContext, localRootPath string, path string, fileName string) error {
	source := filepath.Clean(filepath.Join(localRootPath, fileName))

	info, err := os.Stat(source)
	if err != nil {
		return err
	}

	if info.IsDir() {
		return fmt.Errorf("%q is a folder; this provider uploads files", source)
	}

	checksum, err := helpers.GetFileMD5Checksum(source)
	if err != nil {
		return err
	}

	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()

	url, err := s.artifactURL(fileName)
	if err != nil {
		return err
	}

	action := s.currentActionName()
	if action == "" {
		action = constants.ActionUploadingPackFile
	}

	reader := writers.NewProgressFileReader(file, info.Size(), action)
	reader.SetJobId(s.jobId())
	reader.SetCorrelationId(s.jobId())
	reader.SetPrefix("Uploading to catalog node")

	request, err := s.newRequest(ctx, http.MethodPut, url, reader, info.Size())
	if err != nil {
		return err
	}

	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set(constants.CatalogLocalHTTPChecksumHeader, checksum)
	request.Header.Set(constants.CatalogLocalHTTPSizeHeader, fmt.Sprintf("%d", info.Size()))

	response, err := s.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("%s", answer(response))
	}

	return nil
}
