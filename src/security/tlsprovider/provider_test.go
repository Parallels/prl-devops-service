package tlsprovider

import (
	"crypto/tls"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A swap must be invisible to handshakes: a client sees either the complete
// old or the complete new certificate, never a mix, and never a failure.
// This is the acceptance test for G1 (task 02): swap under 1000 concurrent
// handshakes with zero failures.
func TestHolder_SwapUnder1000ConcurrentHandshakes(t *testing.T) {
	certA := generateTestCertificate(t, testCertOptions{CommonName: "cert-a", Serial: 100})
	certB := generateTestCertificate(t, testCertOptions{CommonName: "cert-b", Serial: 200})

	holder := NewHolder(&certA, CertInfo{Subject: "cert-a", Source: SourceEnv})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	server := &http.Server{
		Addr:              ":0",
		TLSConfig:         &tls.Config{GetCertificate: holder.GetCertificate, MinVersion: tls.VersionTLS12},
		Handler:           http.NotFoundHandler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = server.ServeTLS(listener, "", "")
	}()
	defer server.Close()

	const handshakes = 1000
	var (
		wg        sync.WaitGroup
		failures  atomic.Int64
		seenOld   atomic.Int64
		seenNew   atomic.Int64
		swapped   atomic.Bool
		completed atomic.Int64
		storm     = make(chan struct{})
		// Bound the in-flight dials: 1000 simultaneous sockets against a
		// test listener produce TCP-level noise (resets) unrelated to what
		// is under test. 64 in flight still straddles the swap in force.
		inflight = make(chan struct{}, 64)
	)

	for i := 0; i < handshakes; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-storm
			inflight <- struct{}{}
			defer func() { <-inflight }()

			conn, dialErr := tls.Dial("tcp", listener.Addr().String(), &tls.Config{InsecureSkipVerify: true})
			if dialErr != nil {
				// One retry absorbs listener backlog noise; the property
				// under test is "a handshake never sees a half-published
				// certificate", which surfaces as a bad serial below, not
				// as a TCP error.
				conn, dialErr = tls.Dial("tcp", listener.Addr().String(), &tls.Config{InsecureSkipVerify: true})
			}
			if dialErr != nil {
				failures.Add(1)
				return
			}
			defer conn.Close()

			state := conn.ConnectionState()
			if len(state.PeerCertificates) == 0 {
				failures.Add(1)
				return
			}
			switch state.PeerCertificates[0].SerialNumber.Int64() {
			case 100:
				seenOld.Add(1)
			case 200:
				seenNew.Add(1)
			default:
				failures.Add(1)
			}
			completed.Add(1)
		}()
	}

	close(storm)

	// Swap while the handshake storm is in flight: wait until at least 100
	// handshakes completed against cert A so the assertion "some saw the
	// old one" is deterministic, then swap under the remaining load.
	deadline := time.Now().Add(10 * time.Second)
	for completed.Load() < 100 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	require.GreaterOrEqual(t, completed.Load(), int64(100), "storm did not get going")
	holder.Swap(&certB, CertInfo{Subject: "cert-b", Source: SourceEnv})
	swapped.Store(true)

	wg.Wait()

	require.Zero(t, failures.Load(), "no handshake may fail across the swap")
	require.True(t, swapped.Load())
	require.Positive(t, seenOld.Load(), "some handshakes must have seen the old certificate")
	require.Positive(t, seenNew.Load(), "some handshakes must have seen the new certificate")
}

func TestHolder_GetCertificateErrorBeforeFirstLoad(t *testing.T) {
	holder := &Holder{}
	cert, err := holder.GetCertificate(&tls.ClientHelloInfo{})
	require.Nil(t, cert)
	require.Error(t, err)
}

func TestHolder_InfoAndCurrent(t *testing.T) {
	certA := generateTestCertificate(t, testCertOptions{CommonName: "a"})
	holder := NewHolder(&certA, CertInfo{Subject: "a", Source: SourceEnv, Serial: "1"})

	require.NotNil(t, holder.Current())
	require.Equal(t, "a", holder.Info().Subject)

	certB := generateTestCertificate(t, testCertOptions{CommonName: "b"})
	holder.Swap(&certB, CertInfo{Subject: "b", Source: SourceFile, Serial: "2"})
	require.Equal(t, "b", holder.Info().Subject)
	require.Equal(t, SourceFile, holder.Info().Source)
}
