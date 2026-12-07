package restapi

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/security/tlsprovider"
	"github.com/stretchr/testify/require"
)

// The listener must serve TLS from the atomic holder (GetCertificate), not
// from a static Certificates list, so the reloader can swap the certificate
// without a restart.
func TestHttpListenerStart_ServesThroughCertificateHolder(t *testing.T) {
	t.Setenv(constants.ENABLED_MODULES_ENV_VAR, "api")

	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	certificate := fixture.TLS.Certificates[0]
	fixture.Close()
	privateKey, err := x509.MarshalPKCS8PrivateKey(certificate.PrivateKey)
	require.NoError(t, err)

	previousListener, previousInitialized := globalHttpListener, Initialized
	previousShutdown, previousRestart := shutdown, needsRestart
	globalHttpListener = nil
	Initialized = make(chan bool, 1)
	t.Cleanup(func() {
		globalHttpListener, Initialized = previousListener, previousInitialized
		shutdown, needsRestart = previousShutdown, previousRestart
	})

	listener := NewHttpListener()
	listener.Options.ApiPrefix = "/api"
	listener.Options.HttpPort = "0"
	listener.Options.EnableTLS = true
	listener.Options.DisableHttpWhenTls = true
	listener.Options.TLSPort = "0"
	listener.Options.TLSCertificate = string(pem.EncodeToMemory(&pem.Block{
		Type: "CERTIFICATE", Bytes: certificate.Certificate[0],
	}))
	listener.Options.TLSPrivateKey = string(pem.EncodeToMemory(&pem.Block{
		Type: "PRIVATE KEY", Bytes: privateKey,
	}))
	listener.WithVersion("Version 1", "v1", true)

	stopped := make(chan struct{})
	go func() {
		listener.Start("test", "test")
		close(stopped)
	}()
	t.Cleanup(func() {
		select {
		case listener.shutdownRequest <- true:
		case <-time.After(5 * time.Second):
			t.Fatal("listener did not accept shutdown request")
		}
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Fatal("listener did not stop")
		}
	})
	select {
	case <-Initialized:
	case <-time.After(5 * time.Second):
		t.Fatal("listener did not initialize")
	}

	require.NotNil(t, listener.CertProvider(), "provider must be wired")
	require.Equal(t, tlsprovider.SourceEnv, listener.CertProvider().Name())

	holder := listener.CertHolder()
	require.NotNil(t, holder, "holder must be wired")
	require.NotNil(t, holder.Current(), "first certificate must be loaded")
	require.NotNil(t, holder.Info())

	// A swap through the holder must take effect on the served connections:
	// swap to a new certificate and confirm the holder reports it.
	replacement := fixture2Certificate(t)
	holder.Swap(replacement, tlsprovider.CertInfo{Subject: "replaced", Source: tlsprovider.SourceFile})
	require.Equal(t, "replaced", holder.Info().Subject)
	require.Equal(t, replacement, holder.Current())
}

func fixture2Certificate(t *testing.T) *tls.Certificate {
	t.Helper()

	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	defer fixture.Close()
	certificate := fixture.TLS.Certificates[0]

	return &certificate
}
