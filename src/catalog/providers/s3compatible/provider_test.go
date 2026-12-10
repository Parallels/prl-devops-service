package s3compatible

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/writers"
	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/aws/aws-sdk-go/service/s3/s3manager"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const r2Endpoint = "https://abc123.r2.cloudflarestorage.com"

func newChecked(t *testing.T, conn string) *S3CompatibleProvider {
	t.Helper()
	p := NewS3CompatibleProvider()
	ok, err := p.Check(basecontext.NewRootBaseContext(), conn)
	require.NoError(t, err)
	require.True(t, ok)
	return p
}

func TestCheck(t *testing.T) {
	ctx := basecontext.NewRootBaseContext()
	base := "bucket=b;endpoint=" + r2Endpoint + ";access_key=ak;secret_key=sk"

	tests := []struct {
		name    string
		conn    string
		match   bool
		wantErr string
	}{
		{"other provider", "provider=minio;" + base, false, ""},
		{"no provider", base, false, ""},
		{"ok", "provider=s3-compatible;" + base, true, ""},
		{"ok underscore alias", "provider=S3_Compatible;" + base, true, ""},
		{"missing bucket", "provider=s3-compatible;endpoint=" + r2Endpoint + ";access_key=a;secret_key=b", false, "bucket name"},
		{"missing endpoint", "provider=s3-compatible;bucket=b;access_key=a;secret_key=b", false, "endpoint"},
		{"missing secret", "provider=s3-compatible;bucket=b;endpoint=x;access_key=a", false, "secret key"},
		{"env auth needs no keys", "provider=s3-compatible;bucket=b;endpoint=x;use_environment_authentication=true", true, ""},
		{"unknown profile", "provider=s3-compatible;profile=nope;" + base, false, "unknown"},
		{"bad bool", "provider=s3-compatible;use_ssl=maybe;" + base, false, "use_ssl"},
		{"bad payload signing", "provider=s3-compatible;payload_signing=x;" + base, false, "payload_signing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, err := NewS3CompatibleProvider().Check(ctx, tt.conn)
			assert.Equal(t, tt.match, ok)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestParseConnectionKeepsEqualsInValues(t *testing.T) {
	_, b, err := parseConnection("provider=x;secret_key=abc==;access_key=k;secret_access_key=other")
	require.NoError(t, err)
	assert.Equal(t, "abc==", b.SecretKey)
	assert.Equal(t, "k", b.AccessKey)
}

func TestProfileResolution(t *testing.T) {
	tests := []struct {
		name, profile, endpoint, wantProfile, wantRegion, wantSigning string
	}{
		{"r2 detected", "", r2Endpoint, "r2", "auto", "unsigned"},
		{"r2 explicit", "r2", "https://custom.example.com", "r2", "auto", "unsigned"},
		{"minio", "", "https://minio.local:9000", "generic", "us-east-1", "signed"},
		{"explicit generic beats detection", "generic", r2Endpoint, "generic", "us-east-1", "signed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := "provider=s3-compatible;bucket=b;access_key=a;secret_key=s;endpoint=" + tt.endpoint
			if tt.profile != "" {
				conn += ";profile=" + tt.profile
			}
			p := newChecked(t, conn)
			assert.Equal(t, tt.wantProfile, p.profile.name)
			assert.Equal(t, tt.wantRegion, p.region())
			assert.Equal(t, tt.wantSigning, p.payloadSigning())
			assert.True(t, p.pathStyle())
		})
	}
}

func TestOverrides(t *testing.T) {
	base := "provider=s3-compatible;bucket=b;access_key=a;secret_key=s;endpoint=" + r2Endpoint
	p := newChecked(t, base+";region=us-east-1;payload_signing=signed;path_style=false")
	assert.Equal(t, "us-east-1", p.region())
	assert.Equal(t, "signed", p.payloadSigning())
	assert.False(t, p.pathStyle())

	// plain http is never sent unsigned, even when asked
	p = newChecked(t, "provider=s3-compatible;bucket=b;access_key=a;secret_key=s;endpoint=http://localhost:9000;payload_signing=unsigned")
	assert.False(t, p.useSSL())
	assert.Equal(t, "signed", p.payloadSigning())
	assert.Equal(t, "http://localhost:9000", p.endpointURL())

	// scheme-less endpoint: use_ssl decides, default TLS
	p = newChecked(t, "provider=s3-compatible;bucket=b;access_key=a;secret_key=s;endpoint=minio:9000;use_ssl=false")
	assert.Equal(t, "http://minio:9000", p.endpointURL())
	p = newChecked(t, "provider=s3-compatible;bucket=b;access_key=a;secret_key=s;endpoint=minio:9000")
	assert.Equal(t, "https://minio:9000", p.endpointURL())
}

type recorder struct {
	headers []http.Header
	paths   []string
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		_, _ = io.Copy(io.Discard, req.Body)
	}
	r.headers = append(r.headers, req.Header.Clone())
	r.paths = append(r.paths, req.URL.Path)
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Etag": []string{`"abc"`}},
		Body:       io.NopCloser(strings.NewReader("")),
		Request:    req,
	}, nil
}

func clientWith(t *testing.T, p *S3CompatibleProvider) (*recorder, *s3.S3) {
	t.Helper()
	svc, err := p.client()
	require.NoError(t, err)
	rec := &recorder{}
	svc.Config.HTTPClient = &http.Client{Transport: rec}
	return rec, svc
}

func TestPutObjectPayloadSigning(t *testing.T) {
	body := []byte(strings.Repeat("manifest", 800))
	sum := sha256.Sum256(body)

	t.Run("r2 sends unsigned payload", func(t *testing.T) {
		p := newChecked(t, "provider=s3-compatible;bucket=b;access_key=a;secret_key=s;endpoint="+r2Endpoint)
		rec, svc := clientWith(t, p)
		_, err := svc.PutObject(&s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader(body)})
		require.NoError(t, err)
		assert.Equal(t, "UNSIGNED-PAYLOAD", rec.headers[0].Get("X-Amz-Content-Sha256"))
		assert.Empty(t, rec.headers[0].Get("Content-Md5"))
		assert.Contains(t, rec.headers[0].Get("Authorization"), "Credential=a/")
		assert.Equal(t, "/b/k", rec.paths[0], "path style addressing")
	})

	t.Run("generic signs the payload", func(t *testing.T) {
		p := newChecked(t, "provider=s3-compatible;bucket=b;access_key=a;secret_key=s;endpoint=https://minio.local:9000")
		rec, svc := clientWith(t, p)
		_, err := svc.PutObject(&s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader(body)})
		require.NoError(t, err)
		assert.Equal(t, hex.EncodeToString(sum[:]), rec.headers[0].Get("X-Amz-Content-Sha256"))
	})
}

// The real failure was a multipart-capable upload of a small file through the
// progress reader, so exercise the uploader the way PushFile does.
func TestUploaderThroughProgressReader(t *testing.T) {
	p := newChecked(t, "provider=s3-compatible;bucket=b;access_key=a;secret_key=s;endpoint="+r2Endpoint)
	rec, svc := clientWith(t, p)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "x.meta"), []byte(strings.Repeat("x", 7000)), 0o600))
	f, err := os.Open(filepath.Join(dir, "x.meta"))
	require.NoError(t, err)
	defer f.Close()

	_, err = s3manager.NewUploaderWithClient(svc).Upload(&s3manager.UploadInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: writers.NewProgressFileReader(f, 7000, "upload")})
	require.NoError(t, err)
	assert.Equal(t, "UNSIGNED-PAYLOAD", rec.headers[0].Get("X-Amz-Content-Sha256"))
}

func TestObjectKey(t *testing.T) {
	assert.Equal(t, "a/b/c.meta", objectKey("/a/b", "c.meta"))
	assert.Equal(t, "c.meta", objectKey("/", "c.meta"))
	assert.Equal(t, "a/c.meta", objectKey("a/", "c.meta"))
}
