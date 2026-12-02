package parallelsdesktop

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/models"
)

// Shared test scaffolding for the v2 devices service (card 05): a fake
// prlctl + a fake live-VM store, mirroring exactly what the real prlctl and
// GetVmLive give the service.

// ---- fixtures ----

// qa1 hardware as prlctl 27.1.0 (58756) prints it for the E13 QA VM (minus
// the scratch devices): hdd0, cdrom0, net0, serial0, sound0, usb present.
const qa1HardwareJSON = `{"cpu":{"cpus":2,"auto":"true"},"memory":{"ram_size":2048},"video":{},"memory_quota":{},` +
	`"usb":{"enabled":true},` +
	`"hdd0":{"enabled":true,"port":"sata:0","image":"/Users/dev/Parallels/qa-1.pvm/harddisk1.hdd","type":"expanded","size":"1024Mb","online-compact":"on"},` +
	`"cdrom0":{"enabled":true,"port":"sata:1","image":"/Users/dev/Parallels/qa-1.pvm/empty.pdi","state":"connected"},` +
	`"net0":{"enabled":true,"type":"shared","mac":"001C42000000","card":"e1000"},` +
	`"serial0":{"enabled":true,"output":"/tmp/qa1-serial.log","state":"disconnected"},` +
	`"sound0":{"enabled":true,"output":"Default","mixer":"Default"}}`

type deviceStore struct {
	mu  sync.Mutex
	vms map[string]models.ParallelsVM
}

func (st *deviceStore) get(id string) (models.ParallelsVM, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	vm, ok := st.vms[id]
	if !ok {
		return vm, false
	}
	return cloneDeviceVM(vm), true
}

func (st *deviceStore) set(id string, vm models.ParallelsVM) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.vms[id] = cloneDeviceVM(vm)
}

// cloneDeviceVM round-trips Hardware through the card-03 codec so every
// reader/writer of the store gets its own maps — exactly what live prlctl
// reads give the service (no shared mutable state between before/after).
func cloneDeviceVM(vm models.ParallelsVM) models.ParallelsVM {
	raw, err := json.Marshal(vm.Hardware)
	if err != nil {
		panic(err)
	}
	var h models.Hardware
	if err := json.Unmarshal(raw, &h); err != nil {
		panic(err)
	}
	vm.Hardware = h
	return vm
}

func (st *deviceStore) all() []models.ParallelsVM {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]models.ParallelsVM, 0, len(st.vms))
	for _, vm := range st.vms {
		out = append(out, cloneDeviceVM(vm))
	}
	return out
}

type runCall struct {
	user string
	args []string
}

type fakePrlctl func(call runCall, st *deviceStore) (stdout, stderr string, exit int)

// deviceTestService wires the store into the getVmLive/runPrlctl/findSystemVms
// seams (card 05 Testing seam).
func deviceTestService(t *testing.T, st *deviceStore, prlctl fakePrlctl) (*ParallelsService, *[]runCall) {
	t.Helper()
	service := createTestParallelsService()
	var mu sync.Mutex
	var calls []runCall
	service.getVmLive = func(_ basecontext.ApiContext, id string) (*models.ParallelsVM, error) {
		vm, ok := st.get(id)
		if !ok {
			return nil, fmt.Errorf("No such VM / ID: %s", id)
		}
		return &vm, nil
	}
	service.findSystemVms = func(basecontext.ApiContext, string) ([]models.ParallelsVM, error) {
		return st.all(), nil
	}
	service.runPrlctl = func(ctx basecontext.ApiContext, user string, args []string) (string, string, int, error) {
		call := runCall{user: user, args: append([]string{}, args...)}
		mu.Lock()
		calls = append(calls, call)
		mu.Unlock()
		stdout, stderr, exit := prlctl(call, st)
		return stdout, stderr, exit, nil
	}
	return service, &calls
}

func newQa1Store() *deviceStore {
	var h models.Hardware
	if err := json.Unmarshal([]byte(qa1HardwareJSON), &h); err != nil {
		panic(err)
	}
	return &deviceStore{vms: map[string]models.ParallelsVM{
		"qa-1": {ID: "qa-1", Name: "qa-1", User: "dev", State: "stopped", BootOrder: "cdrom0 hdd0", Hardware: h},
	}}
}

func checkDeviceError(t *testing.T, err error, wantCode int, wantSlug string, wantDescription string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %d/%s, got nil", wantCode, wantSlug)
	}
	sys, ok := err.(*errors.SystemError)
	if !ok {
		t.Fatalf("expected *errors.SystemError, got %T: %v", err, err)
	}
	if sys.Code() != wantCode {
		t.Fatalf("code: got %d want %d (%v)", sys.Code(), wantCode, err)
	}
	if len(sys.Stack) == 0 || sys.Stack[0].Error != wantSlug {
		t.Fatalf("slug: got %+v want %s", sys.Stack, wantSlug)
	}
	if wantDescription != "" && !strings.Contains(err.Error(), wantDescription) {
		// SystemError.Error() carries both the message and the
		// Stack[0].Description payload — the text a client would see.
		t.Fatalf("error text: got %v want substring %q", err, wantDescription)
	}
}
func failRun(t *testing.T) fakePrlctl {
	t.Helper()
	return func(call runCall, _ *deviceStore) (string, string, int) {
		t.Fatalf("guards must run before any prlctl call, got: %v", call.args)
		return "", "", 1
	}
}
func writeFileForTest(path string) error {
	return os.WriteFile(path, []byte("fake disk content"), 0o644)
}

var (
	sharedIsoPath string
	sharedIsoOnce sync.Once
)

// mustExistingIso is shared across goroutines (cross-VM test); lives under
// the system tmp and is idempotent.
func mustExistingIso(t *testing.T) string {
	t.Helper()
	sharedIsoOnce.Do(func() {
		dir, err := os.MkdirTemp("", "v2devices")
		if err != nil {
			panic(err)
		}
		sharedIsoPath = filepath.Join(dir, "tools.iso")
		if err := os.WriteFile(sharedIsoPath, []byte("fake iso"), 0o644); err != nil {
			panic(err)
		}
	})
	return sharedIsoPath
}

// addCdromToStore mimics prlctl: adds the next free cdromN to the stored VM
// and returns the name prlctl would have printed.
func addCdromToStore(st *deviceStore, vmID string) string {
	vm, _ := st.get(vmID)
	if vm.Hardware.CdRoms == nil {
		vm.Hardware.CdRoms = map[string]models.Cdrom{}
	}
	name := "cdrom0"
	for i := 0; i < 10; i++ {
		n := fmt.Sprintf("cdrom%d", i)
		if _, taken := vm.Hardware.CdRoms[n]; !taken {
			name = n
			break
		}
	}
	vm.Hardware.CdRoms[name] = models.Cdrom{Enabled: true, Port: "sata:9", Image: "x", State: "disconnected"}
	st.set(vmID, vm)
	return name
}
