package s3compatible

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	v4 "github.com/aws/aws-sdk-go/aws/signer/v4"
	"github.com/aws/aws-sdk-go/service/s3"
)

func (s *S3CompatibleProvider) region() string {
	if s.Bucket.Region != "" {
		return s.Bucket.Region
	}
	if s.profile.region != "" {
		return s.profile.region
	}
	return "us-east-1"
}

func (s *S3CompatibleProvider) pathStyle() bool {
	if s.Bucket.PathStyle != nil {
		return *s.Bucket.PathStyle
	}
	return s.profile.pathStyle || s.profile.name == ""
}

// useSSL: an explicit scheme on the endpoint wins, then use_ssl, then TLS.
func (s *S3CompatibleProvider) useSSL() bool {
	ep := strings.ToLower(s.Bucket.Endpoint)
	switch {
	case strings.HasPrefix(ep, "https://"):
		return true
	case strings.HasPrefix(ep, "http://"):
		return false
	case s.Bucket.UseSSL != nil:
		return *s.Bucket.UseSSL
	}
	return true
}

// payloadSigning reports "signed" or "unsigned". Unsigned is only ever applied
// over TLS, where the transport already protects the body; over plain HTTP the
// payload is always signed.
func (s *S3CompatibleProvider) payloadSigning() string {
	if !s.useSSL() {
		return "signed"
	}
	switch s.Bucket.PayloadSigning {
	case "signed", "unsigned":
		return s.Bucket.PayloadSigning
	}
	if s.profile.unsignedBody {
		return "unsigned"
	}
	return "signed"
}

func (s *S3CompatibleProvider) endpointURL() string {
	host := strings.TrimPrefix(strings.TrimPrefix(s.Bucket.Endpoint, "https://"), "http://")
	host = strings.TrimSuffix(host, "/")
	if s.useSSL() {
		return "https://" + host
	}
	return "http://" + host
}

func (s *S3CompatibleProvider) newSession() (*session.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session != nil {
		return s.session, nil
	}

	var creds *credentials.Credentials
	if s.Bucket.UseEnvironmentAuthentication == "true" {
		creds = credentials.NewEnvCredentials()
	} else {
		creds = credentials.NewStaticCredentials(s.Bucket.AccessKey, s.Bucket.SecretKey, s.Bucket.SessionToken)
	}

	cfg := aws.NewConfig().
		WithEndpoint(s.endpointURL()).
		WithS3ForcePathStyle(s.pathStyle()).
		WithDisableSSL(!s.useSSL()).
		WithCredentials(creds).
		WithRegion(s.region()).
		WithMaxRetries(10).
		WithHTTPClient(&http.Client{
			Timeout: 0,
			Transport: &http.Transport{
				IdleConnTimeout:       120 * time.Minute,
				TLSHandshakeTimeout:   30 * time.Second,
				ExpectContinueTimeout: 5 * time.Second,
				ResponseHeaderTimeout: 120 * time.Minute,
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					d := net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
					return d.DialContext(ctx, network, addr)
				},
				TLSClientConfig: &tls.Config{InsecureSkipVerify: s.Bucket.IgnoreCert}, // #nosec G402 -- opt-in via ignore_cert
			},
		})

	if s.payloadSigning() == "unsigned" {
		// Do not hash the body into the signature, send UNSIGNED-PAYLOAD instead.
		// The SDK would otherwise hash it twice (content-sha256 header and
		// signature) and R2 and some proxies reject the result. Skipping the
		// body hashes also drops Content-MD5, which these services do not need.
		cfg = cfg.WithS3DisableContentMD5Validation(true)
	}

	sess, err := session.NewSession(cfg)
	if err != nil {
		return nil, err
	}

	s.session = sess
	return sess, nil
}

// client returns an S3 client for the bucket. The unsigned-payload signer is set
// on the client rather than the session because the SDK registers its own v4
// signer on every client it builds.
func (s *S3CompatibleProvider) client() (*s3.S3, error) {
	sess, err := s.newSession()
	if err != nil {
		return nil, err
	}
	svc := s3.New(sess)
	if s.payloadSigning() == "unsigned" {
		svc.Handlers.Sign.Swap(v4.SignRequestHandler.Name, v4.BuildNamedHandler(v4.SignRequestHandler.Name, func(sg *v4.Signer) {
			sg.UnsignedPayload = true
		}))
	}
	return svc, nil
}
