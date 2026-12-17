package pdenv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/gorilla/websocket"
)

// ── HTTP ────────────────────────────────────────────────────────────────────

// token is cached per boot: issuing one per request would slow the suite and
// tell us nothing.
func (e *Env) Token(t *testing.T) string {
	t.Helper()
	if e.token != "" {
		return e.token
	}
	e.token = e.LoginAs(t, AdminEmail, AdminPassword)
	return e.token
}

// LoginAs exchanges credentials for a JWT.
func (e *Env) LoginAs(t *testing.T, email, password string) string {
	t.Helper()
	var response struct {
		Token string `json:"token"`
	}
	code := e.JSON(t, http.MethodPost, "/auth/token", map[string]string{"email": email, "password": password}, "", &response)
	if code != http.StatusOK || response.Token == "" {
		t.Fatalf("pdenv: login as %s returned HTTP %d and token %q", email, code, response.Token)
	}
	return response.Token
}

// JSON performs a request against the v1 API, decodes a JSON body into dst
// when it is non-nil, and returns the status code.
func (e *Env) JSON(t *testing.T, method, path string, body interface{}, token string, dst interface{}) int {
	t.Helper()

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("pdenv: cannot encode the request body: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, e.URL(path), reader)
	if err != nil {
		t.Fatalf("pdenv: %v", err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("pdenv: %s %s: %v", method, path, err)
	}
	defer response.Body.Close()

	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("pdenv: reading the body of %s %s: %v", method, path, err)
	}
	if dst != nil && len(payload) > 0 {
		if err := json.Unmarshal(payload, dst); err != nil {
			t.Fatalf("pdenv: %s %s returned HTTP %d, and its body is not the JSON expected: %v\n%s",
				method, path, response.StatusCode, err, truncate(string(payload), 2000))
		}
	}
	return response.StatusCode
}

// Raw performs a request without any authentication and returns the response
// plus its body, for the tests that assert on 401/403 shapes.
func (e *Env) Raw(t *testing.T, method, path, token string) (int, string) {
	t.Helper()

	request, err := http.NewRequest(method, e.URL(path), nil)
	if err != nil {
		t.Fatalf("pdenv: %v", err)
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("pdenv: %s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(payload)
}

// ── WebSocket ───────────────────────────────────────────────────────────────

// Stream is a subscribed websocket client. Messages are buffered so a
// broadcast that lands before Await is not lost.
type Stream struct {
	conn     *websocket.Conn
	messages chan []byte
	closed   bool
}

// Subscribe opens a websocket connection to /ws/subscribe for the given event
// types, for example "pdfm". The connection is closed with t.Cleanup.
func (e *Env) Subscribe(t *testing.T, eventTypes ...string) *Stream {
	t.Helper()

	url := e.WSURL("/ws/subscribe")
	if len(eventTypes) > 0 {
		url += "?event_types=" + strings.Join(eventTypes, ",")
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+e.Token(t))

	connection, response, err := websocket.DefaultDialer.Dial(url, header)
	if err != nil {
		if response != nil {
			body, _ := io.ReadAll(response.Body)
			t.Fatalf("pdenv: subscribing to %v failed with HTTP %d: %v\n%s", eventTypes, response.StatusCode, err, truncate(string(body), 1000))
		}
		t.Fatalf("pdenv: subscribing to %v: %v", eventTypes, err)
	}

	stream := &Stream{conn: connection, messages: make(chan []byte, 256)}
	go func() {
		defer close(stream.messages)
		for {
			_, payload, err := connection.ReadMessage()
			if err != nil {
				return
			}
			stream.messages <- payload
		}
	}()
	t.Cleanup(stream.Close)
	return stream
}

// Close shuts the connection down. Safe to call twice.
func (s *Stream) Close() {
	if s.closed {
		return
	}
	s.closed = true
	_ = s.conn.Close()
}

// isConnectAck reports whether a frame is the emitter's own subscription
// acknowledgement (a models.WebSocketConnectResponse wrapped in an envelope),
// which every client receives the moment it subscribes. Tests care about what
// the host broadcast, not about the emitter greeting them, so the waiting
// helpers skip it.
func isConnectAck(payload []byte) bool {
	var envelope struct {
		Type constants.EventType        `json:"event_type"`
		Body map[string]json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return false
	}
	if envelope.Type != constants.EventTypeGlobal {
		return false
	}
	_, hasClient := envelope.Body["client_id"]
	_, hasSubscriptions := envelope.Body["subscriptions"]
	return hasClient && hasSubscriptions
}

// Ack waits for the acknowledgement the emitter sends to a client that has just
// subscribed, and returns it. It has to be read before Await when a test wants to
// see it: the other readers skip it, which is what they should do but not what
// this one wants.
func (s *Stream) Ack(t *testing.T, timeout time.Duration) models.WebSocketConnectResponse {
	t.Helper()

	deadline := time.After(timeout)
	for {
		select {
		case payload, ok := <-s.messages:
			if !ok {
				t.Fatal("pdenv: the websocket closed before the emitter acknowledged the subscription")
			}
			if !isConnectAck(payload) {
				t.Fatalf("pdenv: the first frame was not an acknowledgement: %s", truncate(string(payload), 400))
			}
			var envelope struct {
				Body models.WebSocketConnectResponse `json:"body"`
			}
			if err := json.Unmarshal(payload, &envelope); err != nil {
				t.Fatalf("pdenv: the acknowledgement is not the expected shape: %v\n%s", err, truncate(string(payload), 400))
			}
			return envelope.Body
		case <-deadline:
			t.Fatal("pdenv: timed out waiting for the emitter to acknowledge the subscription")
		}
	}
}

// AwaitRaw returns the next broadcast frame, failing after timeout. The
// subscription acknowledgement is not counted.
func (s *Stream) AwaitRaw(t *testing.T, timeout time.Duration) []byte {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case payload, ok := <-s.messages:
			if !ok {
				t.Fatal("pdenv: the websocket closed while waiting for a message")
			}
			if isConnectAck(payload) {
				continue
			}
			return payload
		case <-deadline:
			t.Fatalf("pdenv: no websocket message within %v", timeout)
			return nil
		}
	}
}

// Await returns the next message whose envelope and body satisfy match.
func (s *Stream) Await(t *testing.T, timeout time.Duration, what string, match func(models.EventMessage) bool) models.EventMessage {
	t.Helper()

	deadline := time.After(timeout)
	for {
		select {
		case payload, ok := <-s.messages:
			if !ok {
				t.Fatalf("pdenv: the websocket closed while waiting for %s", what)
			}
			var message models.EventMessage
			if err := json.Unmarshal(payload, &message); err != nil {
				t.Fatalf("pdenv: a websocket frame is not an EventMessage: %v\n%s", err, truncate(string(payload), 1000))
			}
			if isConnectAck(payload) {
				continue
			}
			if match(message) {
				return message
			}
		case <-deadline:
			t.Fatalf("pdenv: no websocket message matching %s within %v", what, timeout)
			return models.EventMessage{}
		}
	}
}

// AwaitNone asserts that nothing matching arrives during the window. It is how
// the tests pin down "this change must not wake the world up".
func (s *Stream) AwaitNone(t *testing.T, window time.Duration, what string, match func(models.EventMessage) bool) {
	t.Helper()

	deadline := time.After(window)
	for {
		select {
		case payload, ok := <-s.messages:
			if !ok {
				return
			}
			var message models.EventMessage
			if err := json.Unmarshal(payload, &message); err != nil {
				continue
			}
			if match(message) {
				t.Fatalf("pdenv: unexpected websocket message for %s: %s", what, truncate(string(payload), 1000))
			}
		case <-deadline:
			return
		}
	}
}

// Body decodes the body of a broadcast into dst.
func Body(t *testing.T, message models.EventMessage, dst interface{}) {
	t.Helper()
	encoded, err := json.Marshal(message.Body)
	if err != nil {
		t.Fatalf("pdenv: the event body cannot be re-encoded: %v", err)
	}
	if err := json.Unmarshal(encoded, dst); err != nil {
		t.Fatalf("pdenv: the event body is not the expected shape: %v\n%s", err, truncate(string(encoded), 1000))
	}
}

// ── The fake CLI's call log ─────────────────────────────────────────────────

// Calls returns every recorded prlctl/prlsrvctl invocation since the boot.
func (e *Env) Calls(t *testing.T) []fakeprlctl.Call {
	t.Helper()
	calls, err := fakeprlctl.ReadCalls(e.CallsPath)
	if err != nil {
		t.Fatalf("pdenv: reading the call log: %v", err)
	}
	return calls
}

// ClearCalls forgets everything recorded so far, so an assertion can look at
// only what the action under test caused.
func (e *Env) ClearCalls(t *testing.T) {
	t.Helper()
	if err := fakeprlctl.ClearCalls(e.CallsPath); err != nil {
		t.Fatalf("pdenv: clearing the call log: %v", err)
	}
}

// Argv builds the argv a test expects to see in the call log, with the binary
// name in front, exactly as the fake records it.
func Argv(binary string, args ...string) []string {
	return append([]string{binary}, args...)
}

// WaitForCall polls until a call whose argv starts with want shows up. It is
// the assertion to use for anything the service does from a background worker
// or after an event, where the timing is not in the test's hands.
func (e *Env) WaitForCall(t *testing.T, timeout time.Duration, want ...string) fakeprlctl.Call {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		for _, call := range e.Calls(t) {
			if argvHasPrefix(call.Argv, want) {
				return call
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("pdenv: no %v call within %v.\n%s", want, timeout, e.dumpCalls(t))
			return fakeprlctl.Call{}
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// RequireCall asserts right now that a call starting with want happened. Use it
// for synchronous actions; anything on a worker or after an event wants
// WaitForCall. Matching is by argv prefix, so a test can name the command it
// cares about without pinning the flags that follow — RequireArgv pins those too.
func (e *Env) RequireCall(t *testing.T, want ...string) fakeprlctl.Call {
	t.Helper()
	for _, call := range e.Calls(t) {
		if argvHasPrefix(call.Argv, want) {
			return call
		}
	}
	t.Fatalf("pdenv: no %v call.\n%s", want, e.dumpCalls(t))
	return fakeprlctl.Call{}
}

// ForbidCall asserts that no call starting with want happens within window.
// Use it after the action that would have triggered it.
func (e *Env) ForbidCall(t *testing.T, window time.Duration, want ...string) {
	t.Helper()

	deadline := time.Now().Add(window)
	for time.Now().Before(deadline) {
		for _, call := range e.Calls(t) {
			if argvHasPrefix(call.Argv, want) {
				t.Fatalf("pdenv: %v was invoked (%s) but must not be.\n%s", want, call.At, e.dumpCalls(t))
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// CountCalls counts the calls whose argv starts with want.
func (e *Env) CountCalls(t *testing.T, want ...string) int {
	t.Helper()
	count := 0
	for _, call := range e.Calls(t) {
		if argvHasPrefix(call.Argv, want) {
			count++
		}
	}
	return count
}

// CallsOfUser returns the invocations the service made as the given account,
// which is what the sudo shim recorded.
func (e *Env) CallsOfUser(t *testing.T, user string) []fakeprlctl.Call {
	t.Helper()
	filtered := []fakeprlctl.Call{}
	for _, call := range e.Calls(t) {
		if call.User == user {
			filtered = append(filtered, call)
		}
	}
	return filtered
}

func (e *Env) dumpCalls(t *testing.T) string {
	t.Helper()
	calls := e.Calls(t)
	var out strings.Builder
	fmt.Fprintf(&out, "recorded calls (%d):", len(calls))
	for _, call := range calls {
		fmt.Fprintf(&out, "\n  [%s] user=%q %v", call.At, call.User, call.Argv)
	}
	_ = t
	return out.String()
}

// RequireArgv asserts that a call was made with exactly this argument vector,
// which is how the tests pin down what the service actually asked prlctl to do
// rather than merely that it asked for something.
func (e *Env) RequireArgv(t *testing.T, want ...string) fakeprlctl.Call {
	t.Helper()
	for _, call := range e.Calls(t) {
		if equalArgv(call.Argv, want) {
			return call
		}
	}
	t.Fatalf("pdenv: no call with exactly %v.\n%s", want, e.dumpCalls(t))
	return fakeprlctl.Call{}
}

func argvHasPrefix(argv, prefix []string) bool {
	if len(argv) < len(prefix) {
		return false
	}
	for i := range prefix {
		if argv[i] != prefix[i] {
			return false
		}
	}
	return true
}

func equalArgv(argv, want []string) bool {
	if len(argv) != len(want) {
		return false
	}
	for i := range argv {
		if argv[i] != want[i] {
			return false
		}
	}
	return true
}

// ── Driving the fake ────────────────────────────────────────────────────────

// RunCli invokes the fake directly, the way the service does, and returns its
// stdout and exit code. Use it to pin down what the CLI itself promised, as
// distinct from what the service made of it.
func (e *Env) RunCli(t *testing.T, args ...string) (string, int) {
	t.Helper()
	return e.runBinary(t, filepath.Join(e.Dir, "prlctl"), args...)
}

// RunSrvctl invokes the fake prlsrvctl.
func (e *Env) RunSrvctl(t *testing.T, args ...string) (string, int) {
	t.Helper()
	return e.runBinary(t, filepath.Join(e.Dir, "prlsrvctl"), args...)
}

func (e *Env) runBinary(t *testing.T, command string, args ...string) (string, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(command, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if exitErr, ok := err.(*exec.ExitError); ok {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("pdenv: running %s %v: %v", command, args, err)
	}
	if code != 0 {
		t.Logf("pdenv: %s %v exited %d: %s", filepath.Base(command), args, code, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), code
}

// QueueStateEvent makes the fake emit a vm_state_changed event, as the real
// monitor-events stream would after a state change.
func (e *Env) QueueStateEvent(t *testing.T, vmID, state string) {
	t.Helper()
	if err := fakeprlctl.QueueStateEvent(e.EventsPath, e.Login, vmID, state); err != nil {
		t.Fatalf("pdenv: queueing a state event: %v", err)
	}
}

// QueueEvent makes the fake emit an event whose "Additional info" is the given
// raw map, which is how a test both drives the events keyed on something other
// than a state change and proves unknown keys are tolerated.
func (e *Env) QueueEvent(t *testing.T, vmID, eventName string, info map[string]interface{}) {
	t.Helper()
	if err := fakeprlctl.QueueEventWithInfo(e.EventsPath, e.Login, vmID, eventName, info); err != nil {
		t.Fatalf("pdenv: queueing an event: %v", err)
	}
}

// QueueSentinel ends the monitor-events tail, which is how a test makes the
// service notice a stream it started has finished.
func (e *Env) QueueSentinel(t *testing.T) {
	t.Helper()
	if err := fakeprlctl.QueueSentinel(e.EventsPath, e.Login); err != nil {
		t.Fatalf("pdenv: queueing the sentinel: %v", err)
	}
}

// AddVM puts a VM into the fake's inventory, as if it had been created in
// Parallels Desktop rather than through the API.
func (e *Env) AddVM(t *testing.T, record fakeprlctl.VMRecord) {
	t.Helper()
	if record.VM.User == "" {
		// A VM created on this host belongs to the account running it; prlctl
		// would otherwise not report it at all.
		record.VM.User = e.Login
	}
	if err := fakeprlctl.AddVM(e.StatePath, record); err != nil {
		t.Fatalf("pdenv: adding a VM to the fake inventory: %v", err)
	}
}

// AddVMOnDisk adds a VM together with the directory a registered VM really has.
// Use it whenever the code under test touches the bundle on disk — cloning,
// renaming, deleting — rather than only asking prlctl about it.
func (e *Env) AddVMOnDisk(t *testing.T, record fakeprlctl.VMRecord) fakeprlctl.VMRecord {
	t.Helper()
	if record.VM.User == "" {
		record.VM.User = e.Login
	}
	if err := fakeprlctl.AddVMOnDisk(e.StatePath, e.Dir, record); err != nil {
		t.Fatalf("pdenv: adding %s to the fake inventory: %v", record.VM.ID, err)
	}
	return e.VM(t, record.VM.ID)
}

// RemoveVM takes a VM out of the fake's inventory.
func (e *Env) RemoveVM(t *testing.T, vmID string) {
	t.Helper()
	if err := fakeprlctl.RemoveVM(e.StatePath, vmID); err != nil {
		t.Fatalf("pdenv: removing a VM from the fake inventory: %v", err)
	}
}

// SetExec scripts the answer the fake gives for a guest command, keyed by the
// command exactly as the service hands it to `prlctl exec <id> <command>`.
func (e *Env) SetExec(t *testing.T, vmID, command string, result fakeprlctl.ExecResult) {
	t.Helper()
	if err := fakeprlctl.SetExec(e.StatePath, vmID, command, result); err != nil {
		t.Fatalf("pdenv: scripting exec for %s: %v", vmID, err)
	}
}

// UpdateVM mutates the fake's inventory. Changes are visible to the next prlctl
// call, which is exactly how the real hypervisor behaves.
func (e *Env) UpdateVM(t *testing.T, vmID string, mutate func(*fakeprlctl.VMRecord)) {
	t.Helper()
	if err := fakeprlctl.UpdateVM(e.StatePath, vmID, mutate); err != nil {
		t.Fatalf("pdenv: updating the fake inventory: %v", err)
	}
}

// SetVMState moves a VM to a state in the fake's inventory without going
// through the service, for tests that need to start from a given state.
func (e *Env) SetVMState(t *testing.T, vmID, state string) {
	t.Helper()
	if err := fakeprlctl.SetVMState(e.StatePath, vmID, state, ""); err != nil {
		t.Fatalf("pdenv: setting the VM state: %v", err)
	}
}

// SetState moves a VM and makes the service agree that it moved.
//
// Flipping the fake alone is not enough: almost every guard in the service reads
// its own cache, so a test that only edits the inventory ends up asserting
// against a stale world — the service happily "stops" a VM it still believes is
// running. This mirrors the real order of events: the hypervisor moves the VM,
// monitor-events reports it, the cache follows. Wait for that, and the test
// starts from a state both sides agree on.
func (e *Env) SetState(t *testing.T, vmID, state string) {
	t.Helper()
	e.SetVMState(t, vmID, state)
	e.QueueStateEvent(t, vmID, state)
	WaitFor(t, 15*time.Second, "the service to see "+vmID+" as "+state, func() bool {
		vms, err := e.Service.GetCachedVms(e.Ctx, "")
		if err != nil {
			return false
		}
		for _, vm := range vms {
			if vm.ID == vmID {
				return strings.EqualFold(vm.State, state)
			}
		}
		return false
	})
}

// SetIP programs the address the fake's guest reports through
// `prlctl exec <id> ipconfig getifaddr <iface>`, which is how a macOS guest
// answers the IP probe. An empty address makes the guest behave like one that
// has not been configured yet.
func (e *Env) SetIP(t *testing.T, vmID, ip string) {
	t.Helper()
	if err := fakeprlctl.SetIP(e.StatePath, vmID, ip); err != nil {
		t.Fatalf("pdenv: programming the guest address of %s: %v", vmID, err)
	}
}

// SetSnapshots replaces the snapshot tree the fake reports for a VM. Changes
// are visible to the next `prlctl snapshot-list`, exactly as a snapshot taken
// in the desktop would be.
func (e *Env) SetSnapshots(t *testing.T, vmID string, snapshots []models.VMSnapshot) {
	t.Helper()
	if err := fakeprlctl.SetSnapshots(e.StatePath, vmID, snapshots); err != nil {
		t.Fatalf("pdenv: setting the snapshots of %s: %v", vmID, err)
	}
}

// InitSnapshotTreeInDB mirrors the fake's snapshot trees into the database the
// way the service does at start-up, so a test can assert against the mirror
// rather than against prlctl's output.
func (e *Env) InitSnapshotTreeInDB(t *testing.T) {
	t.Helper()
	if e.DB == nil {
		t.Fatal("pdenv: this environment has no database to mirror snapshots into")
	}
	e.Service.InitSnapshotTreeInDB(e.Ctx)
}

// FailNext makes the next call matching prefix fail, which is how a test
// exercises the service's error paths against a CLI that misbehaves.
func (e *Env) FailNext(t *testing.T, prefix []string, exit int, stderr string) {
	t.Helper()
	if err := fakeprlctl.FailNext(e.StatePath, prefix, exit, stderr); err != nil {
		t.Fatalf("pdenv: scripting a failure: %v", err)
	}
}

// Reply scripts the stdout of the next call matching prefix.
func (e *Env) Reply(t *testing.T, prefix []string, stdout string) {
	t.Helper()
	if err := fakeprlctl.Reply(e.StatePath, prefix, stdout); err != nil {
		t.Fatalf("pdenv: scripting a reply: %v", err)
	}
}

// VMs returns the fake's current inventory, the ground truth the service is
// supposed to converge on.
func (e *Env) VMs(t *testing.T) []fakeprlctl.VMRecord {
	t.Helper()
	records, err := fakeprlctl.VMs(e.StatePath)
	if err != nil {
		t.Fatalf("pdenv: reading the fake inventory: %v", err)
	}
	return records
}

// VM returns one record by id, failing when it is gone.
func (e *Env) VM(t *testing.T, vmID string) fakeprlctl.VMRecord {
	t.Helper()
	for _, record := range e.VMs(t) {
		if record.VM.ID == vmID {
			return record
		}
	}
	t.Fatalf("pdenv: the fake inventory has no VM %s", vmID)
	return fakeprlctl.VMRecord{}
}

// FindVMByName returns the record whose name matches, or nil.
func (e *Env) FindVMByName(t *testing.T, name string) *fakeprlctl.VMRecord {
	t.Helper()
	for _, record := range e.VMs(t) {
		if record.VM.Name == name {
			found := record
			return &found
		}
	}
	return nil
}

// SetSrvctlOutput replaces one of the prlsrvctl JSON answers.
func (e *Env) SetSrvctlOutput(t *testing.T, which string, payload []byte) {
	t.Helper()
	if err := fakeprlctl.SetSrvctlOutput(e.StatePath, which, payload); err != nil {
		t.Fatalf("pdenv: replacing the prlsrvctl %q output: %v", which, err)
	}
}

// waitFor polls until condition holds, then returns; failing the test after
// timeout with the given description.
func WaitFor(t *testing.T, timeout time.Duration, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pdenv: timed out after %v waiting for %s", timeout, what)
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}
