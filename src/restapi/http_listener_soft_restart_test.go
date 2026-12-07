package restapi

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/stretchr/testify/require"
)

// freePort reserves a TCP port by binding and releasing it. The tiny reuse
// window is acceptable for tests.
func freePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())

	return fmt.Sprintf("%d", port)
}

func softTestHandler(marker string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(marker))
	})
}

func newSoftTestListener(t *testing.T, httpPort string) *HttpListener {
	t.Helper()

	listener := NewHttpListener()
	listener.Options.HttpPort = httpPort
	listener.Options.EnableTLS = false
	listener.Options.DisableHttpWhenTls = false
	listener.ensureServed()
	listener.publishHandler(softTestHandler("v1"))
	require.NoError(t, listener.startServeHandle("http", httpPort, nil))

	return listener
}

func getBody(t *testing.T, url string) (int, string) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(url) //nolint:noctx // test helper
	if err != nil {
		return 0, err.Error()
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)

	return response.StatusCode, string(body)
}

func TestSoftRestartRequiresWiredHooks(t *testing.T) {
	listener := newSoftTestListener(t, freePort(t))
	t.Cleanup(func() { listener.releaseServeHandles() })

	_, err := listener.SoftRestart(basecontext.NewRootBaseContext())
	require.Error(t, err)
	require.Contains(t, err.Error(), "not wired")
}

func TestSoftRestartSwapsHandlerWithoutRefusingConnections(t *testing.T) {
	port := freePort(t)
	t.Setenv(constants.API_PORT_ENV_VAR, port)
	listener := newSoftTestListener(t, port)
	t.Cleanup(func() { listener.releaseServeHandles() })

	generation := int64(1) // first rebuild yields "v2"
	ctx := basecontext.NewRootBaseContext()
	listener.SetSoftRestartHooks(
		func(basecontext.ApiContext) (http.Handler, error) {
			// Each rebuild serves a new marker so the test can prove the
			// swap actually happened.
			return softTestHandler(fmt.Sprintf("v%d", atomic.AddInt64(&generation, 1))), nil
		},
		nil,
	)

	url := "http://127.0.0.1:" + port + "/"
	code, body := getBody(t, url)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "v1", body)

	// Continuous load across the swap: every request must complete, none
	// refused (the acceptance bar for the keep-alive listener design).
	var (
		wg        sync.WaitGroup
		failures  int64
		v1count   int64
		vOthers   int64
		loadStop  atomic.Bool
		requested int64
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			client := &http.Client{Timeout: 5 * time.Second}
			for !loadStop.Load() {
				atomic.AddInt64(&requested, 1)
				response, err := client.Get(url) //nolint:noctx // load loop
				if err != nil {
					atomic.AddInt64(&failures, 1)
					continue
				}
				bodyBytes, _ := io.ReadAll(response.Body)
				_ = response.Body.Close()
				switch string(bodyBytes) {
				case "v1":
					atomic.AddInt64(&v1count, 1)
				default:
					atomic.AddInt64(&vOthers, 1)
				}
				time.Sleep(time.Millisecond)
			}
		}()
	}

	time.Sleep(50 * time.Millisecond)
	outcome, err := listener.SoftRestart(ctx)
	require.NoError(t, err)
	require.True(t, outcome.Swapped)
	time.Sleep(50 * time.Millisecond)
	loadStop.Store(true)
	wg.Wait()

	require.Greater(t, requested, int64(0))
	require.Equal(t, int64(0), atomic.LoadInt64(&failures), "zero refused/failed connections during the swap")
	require.Greater(t, atomic.LoadInt64(&v1count), int64(0), "old handler served before the swap")
	require.Greater(t, atomic.LoadInt64(&vOthers), int64(0), "new handler served after the swap")

	code, body = getBody(t, url)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "v2", body)
}

func TestSoftRestartAbortsOnRebuildFailure(t *testing.T) {
	port := freePort(t)
	t.Setenv(constants.API_PORT_ENV_VAR, port)
	listener := newSoftTestListener(t, port)
	t.Cleanup(func() { listener.releaseServeHandles() })

	ctx := basecontext.NewRootBaseContext()
	listener.SetSoftRestartHooks(
		func(basecontext.ApiContext) (http.Handler, error) {
			return nil, fmt.Errorf("registration exploded")
		},
		nil,
	)

	_, err := listener.SoftRestart(ctx)
	require.Error(t, err)
	require.Contains(t, err.Error(), "registration exploded")

	// The previous handler keeps serving after the veto.
	code, body := getBody(t, "http://127.0.0.1:"+port+"/")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "v1", body)
}

func TestSoftRestartRebindsChangedPortWithoutRefusing(t *testing.T) {
	oldPort := freePort(t)
	listener := newSoftTestListener(t, oldPort)
	t.Cleanup(func() { listener.releaseServeHandles() })

	newPort := freePort(t)
	t.Setenv(constants.API_PORT_ENV_VAR, newPort)

	ctx := basecontext.NewRootBaseContext()
	listener.SetSoftRestartHooks(
		func(basecontext.ApiContext) (http.Handler, error) { return softTestHandler("v2"), nil },
		nil,
	)

	outcome, err := listener.SoftRestart(ctx)
	require.NoError(t, err)
	require.True(t, outcome.Swapped)
	require.Contains(t, outcome.PortsRebound, "http:"+newPort)

	code, body := getBody(t, "http://127.0.0.1:"+newPort+"/")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "v2", body)

	// The old socket is released after the drain.
	code, _ = getBody(t, "http://127.0.0.1:"+oldPort+"/")
	require.NotEqual(t, http.StatusOK, code, "old port no longer serves")
}

func TestSoftRestartInvokesModuleRefresher(t *testing.T) {
	port := freePort(t)
	t.Setenv(constants.API_PORT_ENV_VAR, port)
	listener := newSoftTestListener(t, port)
	t.Cleanup(func() { listener.releaseServeHandles() })

	ctx := basecontext.NewRootBaseContext()
	calls := 0
	listener.SetSoftRestartHooks(
		func(basecontext.ApiContext) (http.Handler, error) { return softTestHandler("v2"), nil },
		func(basecontext.ApiContext) []string {
			calls++
			return []string{constants.ORCHESTRATOR_MODE}
		},
	)

	outcome, err := listener.SoftRestart(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, []string{constants.ORCHESTRATOR_MODE}, outcome.ModulesRestarted)
}

func TestKeepAliveListenerClosesExactlyOnce(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	keeper := &keepAliveListener{Listener: raw}
	address := raw.Addr().String()

	// Socket serves while open.
	connection, err := net.Dial("tcp", address)
	require.NoError(t, err)
	_ = connection.Close()

	// Close (as net/http Shutdown does) unblocks Accept and releases.
	require.NoError(t, keeper.Close())
	_, err = net.Dial("tcp", address)
	require.Error(t, err, "socket released for real")

	// Double release (Close then Release, as retireHandle does) is safe.
	require.NoError(t, keeper.Release())
	require.NoError(t, keeper.Close())
}
