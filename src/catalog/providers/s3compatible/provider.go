// Package s3compatible is the catalog storage provider for any service that
// speaks the S3 API: MinIO, Cloudflare R2, Ceph, Wasabi, Backblaze B2 and so on.
//
// Services differ in small ways the AWS SDK trips over, so behaviour is driven
// by a profile (see profile.go) that can be chosen with `profile=` or is
// detected from the endpoint, and overridden key by key in the connection
// string:
//
//	provider=s3-compatible;bucket=b;endpoint=https://host;access_key=...;secret_key=...
//	  [;profile=auto|generic|minio|r2][;region=auto][;use_ssl=true][;ignore_cert=false]
//	  [;path_style=true][;payload_signing=signed|unsigned][;session_token=...]
package s3compatible

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/catalog/common"
	"github.com/aws/aws-sdk-go/aws/session"
)

const providerName = "s3-compatible"

type S3CompatibleProvider struct {
	Bucket        Bucket
	JobId         string
	currentAction string

	profile profile

	mu      sync.Mutex
	session *session.Session
}

func NewS3CompatibleProvider() *S3CompatibleProvider {
	return &S3CompatibleProvider{}
}

func (s *S3CompatibleProvider) Name() string {
	return providerName
}

func (s *S3CompatibleProvider) GetProviderMeta(ctx basecontext.ApiContext) map[string]string {
	meta := map[string]string{
		common.PROVIDER_VAR_NAME:         providerName,
		"endpoint":                       s.Bucket.Endpoint,
		"bucket":                         s.Bucket.Name,
		"region":                         s.region(),
		"profile":                        s.profile.name,
		"access_key":                     s.Bucket.AccessKey,
		"secret_key":                     s.Bucket.SecretKey,
		"session_token":                  s.Bucket.SessionToken,
		"use_environment_authentication": s.Bucket.UseEnvironmentAuthentication,
		"use_ssl":                        strconv.FormatBool(s.useSSL()),
		"ignore_cert":                    strconv.FormatBool(s.Bucket.IgnoreCert),
		"path_style":                     strconv.FormatBool(s.pathStyle()),
		"payload_signing":                s.payloadSigning(),
	}
	return meta
}

func (s *S3CompatibleProvider) GetProviderRootPath(ctx basecontext.ApiContext) string {
	return "/"
}

// CanStream is true: pulls are done with ranged GETs that are decompressed as
// they arrive, which every S3 compatible service supports.
func (s *S3CompatibleProvider) CanStream() bool {
	return true
}

func (s *S3CompatibleProvider) SetJobId(jobId string) {
	s.JobId = jobId
}

func (s *S3CompatibleProvider) SetCurrentAction(action string) {
	s.currentAction = action
}

func (s *S3CompatibleProvider) Check(ctx basecontext.ApiContext, connection string) (bool, error) {
	provider, bucket, err := parseConnection(connection)
	if !isOurProvider(provider) {
		ctx.LogDebugf("Provider %s is not %s, skipping", provider, providerName)
		return false, nil
	}
	if err != nil {
		return false, err
	}

	if bucket.Name == "" {
		return false, fmt.Errorf("missing bucket name")
	}
	if bucket.Endpoint == "" {
		return false, fmt.Errorf("missing bucket endpoint")
	}
	if bucket.UseEnvironmentAuthentication != "true" {
		if bucket.AccessKey == "" {
			return false, fmt.Errorf("missing bucket access key")
		}
		if bucket.SecretKey == "" {
			return false, fmt.Errorf("missing bucket secret key")
		}
	}

	p, err := resolveProfile(bucket.Profile, bucket.Endpoint)
	if err != nil {
		return false, err
	}

	s.mu.Lock()
	s.Bucket = bucket
	s.profile = p
	s.session = nil
	s.mu.Unlock()

	ctx.LogDebugf("Using s3-compatible profile %s for endpoint %s", p.name, bucket.Endpoint)
	return true, nil
}

func isOurProvider(provider string) bool {
	provider = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(provider)), "_", "-")
	return provider == providerName
}

// objectKey builds the bucket key for a path and file name.
func objectKey(path, filename string) string {
	key := strings.TrimPrefix(strings.ReplaceAll(path+"/"+filename, "//", "/"), "/")
	return key
}
