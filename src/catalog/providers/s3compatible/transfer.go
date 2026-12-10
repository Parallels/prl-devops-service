package s3compatible

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/chunkmanagerservice"
	"github.com/Parallels/prl-devops-service/catalog/common"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/jobs/tracker"
	"github.com/Parallels/prl-devops-service/writers"
	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/aws/aws-sdk-go/service/s3/s3manager"
)

const maxMemoryPullSize = 512 * 1024 // 0.5MB

func (s *S3CompatibleProvider) PushFile(ctx basecontext.ApiContext, rootLocalPath string, path string, filename string) error {
	ctx.LogInfof("Pushing file %s", filename)
	localFilePath := filepath.Join(rootLocalPath, filename)

	svc, err := s.client()
	if err != nil {
		return err
	}

	file, err := os.Open(filepath.Clean(localFilePath))
	if err != nil {
		return err
	}
	defer file.Close()

	fileInfo, err := file.Stat()
	if err != nil {
		return err
	}

	uploader := s3manager.NewUploaderWithClient(svc, func(u *s3manager.Uploader) {
		u.PartSize = common.CalculatePartSize(fileInfo.Size())
		u.Concurrency = 2
	})

	action := s.currentAction
	if action == "" {
		action = constants.ActionUploadingPackFile
	}
	cr := writers.NewProgressFileReader(file, fileInfo.Size(), action)
	cr.SetJobId(s.JobId)
	cr.SetCorrelationId(s.JobId)
	cr.SetPrefix("Uploading")
	cid := cr.CorrelationId()

	if _, err := uploader.Upload(&s3manager.UploadInput{
		Bucket: aws.String(s.Bucket.Name),
		Key:    aws.String(objectKey(path, filename)),
		Body:   cr,
	}); err != nil {
		return err
	}

	ns := tracker.GetProgressService()
	ns.FinishProgress(cid, fmt.Sprintf("Pushing file %s", filename))
	ns.NotifyInfo(fmt.Sprintf("Finished pushing file %s", filename))
	return nil
}

func (s *S3CompatibleProvider) PullFile(ctx basecontext.ApiContext, path string, filename string, destination string) error {
	ctx.LogInfof("Pulling file %s", filename)
	startTime := time.Now()
	key := objectKey(path, filename)

	svc, err := s.client()
	if err != nil {
		return err
	}

	head, err := svc.HeadObject(&s3.HeadObjectInput{Bucket: aws.String(s.Bucket.Name), Key: aws.String(key)})
	if err != nil {
		return err
	}

	downloader := s3manager.NewDownloaderWithClient(svc, func(d *s3manager.Downloader) {
		d.PartSize = 10 * 1024 * 1024
		d.Concurrency = 5
	})

	f, err := os.Create(filepath.Clean(filepath.Join(destination, filename)))
	if err != nil {
		return err
	}
	defer f.Close()

	cw := writers.NewProgressWriter(f, aws.Int64Value(head.ContentLength), constants.ActionDownloader)
	cw.SetFilename("")
	cw.SetPrefix(fmt.Sprintf("Pulling %s", filename))
	cid := cw.CorrelationId()

	if _, err := downloader.Download(cw, &s3.GetObjectInput{Bucket: aws.String(s.Bucket.Name), Key: aws.String(key)}); err != nil {
		return err
	}

	ns := tracker.GetProgressService()
	ns.NotifyProgress(cid, fmt.Sprintf("Pulling %s", filename), 100)
	ns.NotifyInfo(fmt.Sprintf("Finished pulling file %s, took %s", filename, time.Since(startTime)))
	return nil
}

// PullFileAndDecompress streams the object in ranged chunks and decompresses it
// as it arrives, so the compressed pack is never fully on disk.
func (s *S3CompatibleProvider) PullFileAndDecompress(ctx basecontext.ApiContext, path, filename, destination string) error {
	svc, err := s.client()
	if err != nil {
		return fmt.Errorf("failed to create S3 client: %w", err)
	}

	chunkManager := chunkmanagerservice.NewChunkManagerService(
		NewS3ChunkDownloader(s.Bucket.Name, path, svc),
		6,  // workerCount
		40, // maxChunksOnDisk
	)

	return chunkManager.DownloadAndDecompress(ctx, chunkmanagerservice.DownloadRequest{
		Path:                path,
		Filename:            filename,
		Destination:         destination,
		ChunkSize:           100 * 1024 * 1024,
		NotificationService: tracker.GetProgressService(),
		MessagePrefix:       fmt.Sprintf("Pulling %s", filename),
		CorrelationID:       helpers.GenerateId(),
		JobId:               s.JobId,
		Action:              constants.ActionDownloader,
	})
}

func (s *S3CompatibleProvider) PullFileToMemory(ctx basecontext.ApiContext, path string, filename string) ([]byte, error) {
	ctx.LogInfof("Pulling file %s", filename)
	key := objectKey(path, filename)

	svc, err := s.client()
	if err != nil {
		return nil, err
	}

	head, err := svc.HeadObject(&s3.HeadObjectInput{Bucket: aws.String(s.Bucket.Name), Key: aws.String(key)})
	if err != nil {
		return nil, err
	}
	size := aws.Int64Value(head.ContentLength)
	if size > maxMemoryPullSize {
		return nil, fmt.Errorf("file size is too large to pull to memory")
	}

	cw := writers.NewByteSliceWriterAt(size)
	downloader := s3manager.NewDownloaderWithClient(svc, func(d *s3manager.Downloader) {
		d.PartSize = 10 * 1024 * 1024
		d.Concurrency = 5
	})
	if _, err := downloader.Download(cw, &s3.GetObjectInput{Bucket: aws.String(s.Bucket.Name), Key: aws.String(key)}); err != nil {
		return nil, err
	}
	return cw.Bytes(), nil
}

func (s *S3CompatibleProvider) DeleteFile(ctx basecontext.ApiContext, path string, fileName string) error {
	svc, err := s.client()
	if err != nil {
		return err
	}
	_, err = svc.DeleteObject(&s3.DeleteObjectInput{Bucket: aws.String(s.Bucket.Name), Key: aws.String(objectKey(path, fileName))})
	return err
}

// FileChecksum returns the object's ETag. For single part uploads this is the
// MD5 of the content; multipart ETags are not a content hash on any service.
func (s *S3CompatibleProvider) FileChecksum(ctx basecontext.ApiContext, path string, fileName string) (string, error) {
	svc, err := s.client()
	if err != nil {
		return "", err
	}
	resp, err := svc.HeadObject(&s3.HeadObjectInput{Bucket: aws.String(s.Bucket.Name), Key: aws.String(objectKey(path, fileName))})
	if err != nil {
		return "", err
	}
	return strings.Trim(aws.StringValue(resp.ETag), "\""), nil
}

func (s *S3CompatibleProvider) FileExists(ctx basecontext.ApiContext, path string, fileName string) (bool, error) {
	svc, err := s.client()
	if err != nil {
		return false, err
	}
	_, err = svc.HeadObject(&s3.HeadObjectInput{Bucket: aws.String(s.Bucket.Name), Key: aws.String(objectKey(path, fileName))})
	if err != nil {
		if isNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *S3CompatibleProvider) FileSize(ctx basecontext.ApiContext, path string, filename string) (int64, error) {
	svc, err := s.client()
	if err != nil {
		return -1, err
	}
	head, err := svc.HeadObject(&s3.HeadObjectInput{Bucket: aws.String(s.Bucket.Name), Key: aws.String(objectKey(path, filename))})
	if err != nil {
		return -1, err
	}
	return aws.Int64Value(head.ContentLength), nil
}

func (s *S3CompatibleProvider) CreateFolder(ctx basecontext.ApiContext, folderPath string, folderName string) error {
	exists, err := s.FolderExists(ctx, folderPath, folderName)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}

	svc, err := s.client()
	if err != nil {
		return err
	}
	key := objectKey(folderPath, folderName)
	if !strings.HasSuffix(key, "/") {
		key += "/"
	}
	uploader := s3manager.NewUploaderWithClient(svc)
	_, err = uploader.Upload(&s3manager.UploadInput{
		Bucket: aws.String(s.Bucket.Name),
		Key:    aws.String(key),
		Body:   bytes.NewReader([]byte{}),
	})
	return err
}

// DeleteFolder removes every object under the folder prefix, following
// pagination (a single list call returns at most 1000 keys).
func (s *S3CompatibleProvider) DeleteFolder(ctx basecontext.ApiContext, folderPath string, folderName string) error {
	svc, err := s.client()
	if err != nil {
		return err
	}
	prefix := objectKey(folderPath, folderName)

	var delErr error
	listErr := svc.ListObjectsV2Pages(&s3.ListObjectsV2Input{Bucket: aws.String(s.Bucket.Name), Prefix: aws.String(prefix)},
		func(page *s3.ListObjectsV2Output, last bool) bool {
			for _, obj := range page.Contents {
				if _, delErr = svc.DeleteObject(&s3.DeleteObjectInput{Bucket: aws.String(s.Bucket.Name), Key: obj.Key}); delErr != nil {
					return false
				}
			}
			return true
		})
	if listErr != nil {
		return listErr
	}
	return delErr
}

func (s *S3CompatibleProvider) FolderExists(ctx basecontext.ApiContext, folderPath string, folderName string) (bool, error) {
	svc, err := s.client()
	if err != nil {
		return false, err
	}
	resp, err := svc.ListObjectsV2(&s3.ListObjectsV2Input{
		Bucket:    aws.String(s.Bucket.Name),
		Prefix:    aws.String(objectKey(folderPath, folderName)),
		Delimiter: aws.String("/"),
		MaxKeys:   aws.Int64(1),
	})
	if err != nil {
		return false, err
	}
	return len(resp.CommonPrefixes) > 0, nil
}

// isNotFound reports a missing object. HeadObject carries no body, so the
// service answers with a bare 404 whose code is "NotFound".
func isNotFound(err error) bool {
	var aerr awserr.RequestFailure
	if errors.As(err, &aerr) && aerr.StatusCode() == 404 {
		return true
	}
	return strings.Contains(err.Error(), "NotFound")
}
