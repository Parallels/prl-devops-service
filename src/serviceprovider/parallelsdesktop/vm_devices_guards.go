package parallelsdesktop

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/helpers"
	"github.com/Parallels/prl-devops-service/models"
)

// The v2 devices service helpers (card 05): error contract, per-VM lock (G9),
// execution seam, VM resolution, reads and the pre-flight guards G2–G5.
// The six operations live in vm_devices.go; prlctl text lives in
// vm_devices_args.go / vm_devices_parse.go.

// deviceErr builds the *errors.SystemError contract of plan §3.5: HTTP code
// + human message, slug in Stack[0].Error, optional data in
// Stack[0].Description — models.NewFromError renders it unchanged.
func deviceErr(slug string, code int, data, format string, a ...interface{}) *errors.SystemError {
	e := errors.NewWithCodef(code, format, a...)
	item := errors.StackItem{Error: slug}
	if data != "" {
		d := data
		item.Description = &d
	}
	e.Stack = []errors.StackItem{item}
	return e
}

// errorMessage pulls the bare message out of a *errors.SystemError so the
// wrapped v2 error does not repeat "error 400:".
func errorMessage(err error) string {
	if sysErr, ok := err.(*errors.SystemError); ok {
		return sysErr.Message()
	}
	return err.Error()
}

// ---- G9: per-VM lock ----

// vmLockRegistry keeps one mutex per VM id (parallelsdesktop has no per-VM
// lock today). It is package-level because the service itself is a singleton
// and card 05 forbids growing main.go.
type vmLockRegistry struct {
	guard sync.Mutex
	locks map[string]*sync.Mutex
}

func (r *vmLockRegistry) get(vmID string) *sync.Mutex {
	r.guard.Lock()
	defer r.guard.Unlock()
	if r.locks == nil {
		r.locks = map[string]*sync.Mutex{}
	}
	l, ok := r.locks[vmID]
	if !ok {
		l = &sync.Mutex{}
		r.locks[vmID] = l
	}
	return l
}

var deviceLocks = &vmLockRegistry{}

// lockVm bounds the wait by helpers.ExecutionTimeout (card 05: a request must
// not wait forever) instead of blocking indefinitely on a wedged prlctl run.
func lockVm(ctx basecontext.ApiContext, vmID string) (func(), error) {
	l := deviceLocks.get(vmID)
	deadline := time.Now().Add(helpers.ExecutionTimeout)
	for {
		if l.TryLock() {
			return l.Unlock, nil
		}
		if time.Now().After(deadline) {
			return nil, deviceErr(models.DeviceSlugPrlctlFailed, 503, "",
				"another device operation on virtual machine %s is still running", vmID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ---- seams (card 05 Testing seam) and execution ----

// runDevicePrlctl runs `prlctl <args>` as the VM's user. args is the full
// argv including `set <vmId> …`; tests inject ParallelsService.runPrlctl.
func (s *ParallelsService) runDevicePrlctl(ctx basecontext.ApiContext, user string, args []string) (string, string, int, error) {
	if s.runPrlctl != nil {
		return s.runPrlctl(ctx, user, args)
	}
	cmd := helpers.Command{Command: s.executable, Args: args}.AsUser(user)
	return helpers.ExecuteWithOutput(s.ctx.Context(), cmd, helpers.ExecutionTimeout)
}

// resolveDeviceVm is step 1: fresh Hardware/State/BootOrder/User, 404 if the
// VM is not there. Tests inject ParallelsService.getVmLive.
func (s *ParallelsService) resolveDeviceVm(ctx basecontext.ApiContext, vmID string) (*models.ParallelsVM, error) {
	var (
		vm  *models.ParallelsVM
		err error
	)
	if s.getVmLive != nil {
		vm, err = s.getVmLive(ctx, vmID)
	} else {
		vm, err = s.GetVmLive(ctx, vmID)
	}
	if err != nil || vm == nil {
		return nil, deviceErr(models.DeviceSlugNotFound, 404, "", "virtual machine %s not found", vmID)
	}
	return vm, nil
}

// ---- reads ----

func (s *ParallelsService) ListVmDevices(ctx basecontext.ApiContext, vmID string) (*models.VmDeviceList, error) {
	vm, err := s.resolveDeviceVm(ctx, vmID)
	if err != nil {
		return nil, err
	}
	return &models.VmDeviceList{
		Devices:   models.HardwareToVmDevices(vm.Hardware),
		BootOrder: vm.BootOrder,
		VmState:   vm.State,
	}, nil
}

func (s *ParallelsService) GetVmDevice(ctx basecontext.ApiContext, vmID, name string) (*models.VmDevice, error) {
	vm, err := s.resolveDeviceVm(ctx, vmID)
	if err != nil {
		return nil, err
	}
	if !vmDeviceName.MatchString(name) || !deviceExistsIn(vm.Hardware, name) {
		return nil, deviceErr(models.DeviceSlugNotFound, 404, "", "device %s does not exist", name)
	}
	dev, ok := models.HardwareToVmDevice(vm.Hardware, name)
	if !ok {
		return nil, deviceErr(models.DeviceSlugNotFound, 404, "", "device %s does not exist", name)
	}
	return &dev, nil
}

// deviceExists is G2 for a live Hardware (usb is the unindexed singleton).
func deviceExistsIn(h models.Hardware, name string) bool {
	if name == models.VmDeviceTypeUsb {
		return h.USB.Enabled
	}
	switch strings.TrimRight(name, "0123456789") {
	case models.VmDeviceTypeHdd:
		_, ok := h.Hdds[name]
		return ok
	case models.VmDeviceTypeCdrom:
		_, ok := h.CdRoms[name]
		return ok
	case models.VmDeviceTypeNet:
		_, ok := h.Nets[name]
		return ok
	case models.VmDeviceTypeSerial:
		_, ok := h.Serials[name]
		return ok
	case models.VmDeviceTypeSound:
		_, ok := h.Sounds[name]
		return ok
	case "fdd":
		_, ok := h.Fdds[name]
		return ok
	}
	return false
}

// ---- G3/G4/G5: pre-flight guards used by the mutations ----

// guardSingleton rejects a second sound/usb device before prlctl is called
// (prlctl prints `<type> device already exists.` too — we never rely on it).
func guardSingleton(h models.Hardware, deviceType string) error {
	switch deviceType {
	case models.VmDeviceTypeSound:
		if len(h.Sounds) > 0 {
			names := make([]string, 0, len(h.Sounds))
			for n := range h.Sounds {
				names = append(names, n)
			}
			sort.Strings(names)
			return deviceErr(models.DeviceSlugAlreadyExists, 409, strings.Join(names, ", "),
				"a sound device is already present (%s); remove it first", strings.Join(names, ", "))
		}
	case models.VmDeviceTypeUsb:
		if h.USB.Enabled {
			return deviceErr(models.DeviceSlugAlreadyExists, 409, "", "the USB device already exists")
		}
	}
	return nil
}

// G4: the only exit of this function may reach prlctl. Canonicalisation +
// extension allow-list per O11's accepted default: no root restriction
// (documented in the v2 guide, card 08).
func sanitizeDevicePath(path, kind string) (string, error) {
	// The models already require a leading "/" (card 03); filepath.IsAbs
	// alone would reject that on Windows builds of the service.
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, "/") {
		return "", deviceErr(models.DeviceSlugInvalidImage, 400, path, "path must be absolute: %s", path)
	}
	clean := filepath.Clean(path)

	switch kind {
	case "hdd_image", "cdrom_image":
		ext := strings.ToLower(filepath.Ext(clean))
		var allowed []string
		if kind == "hdd_image" {
			allowed = []string{".hdd"}
		} else {
			allowed = []string{".iso", ".cue", ".ccd", ".dmg"}
		}
		ok := false
		for _, a := range allowed {
			if ext == a {
				ok = true
				break
			}
		}
		if !ok {
			return "", deviceErr(models.DeviceSlugInvalidImage, 400, ext,
				"image extension %s is not supported (allowed: %s)", ext, strings.Join(allowed, " "))
		}
		if _, err := filepath.EvalSymlinks(clean); err != nil {
			return "", deviceErr(models.DeviceSlugInvalidImage, 400, err.Error(),
				"image does not exist or cannot be resolved: %s", path)
		}
	case "serial_output":
		// The file may be new; the containing directory must exist and look
		// writable (best effort on mode bits — prlctl runs as vm.User).
		dir := filepath.Dir(clean)
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return "", deviceErr(models.DeviceSlugInvalidRequest, 400, dir, "output directory does not exist: %s", dir)
		}
		if info.Mode().Perm()&0200 == 0 {
			return "", deviceErr(models.DeviceSlugInvalidRequest, 400, dir, "output directory is not writable: %s", dir)
		}
	}

	return clean, nil
}

// canonicalImagePath resolves a path for comparison; an unresolvable path
// compares by its cleaned form (it is then absent from every Hardware too).
func canonicalImagePath(path string) string {
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(filepath.Clean(path)); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

// G5: attaching an image already attached to any VM on the host (hdd only —
// ISOs are legitimately shared). The scan is O(VMs), acceptable for an
// attach; findSystemVms is the test hook (same use as in helpers.go).
func (s *ParallelsService) guardImageNotAttached(ctx basecontext.ApiContext, vmID, image string) error {
	var (
		vms []models.ParallelsVM
		err error
	)
	if s.findSystemVms != nil {
		vms, err = s.findSystemVms(ctx, "")
	} else {
		vms, err = s.GetVms(ctx, "")
	}
	if err != nil {
		// A failed host-wide scan must not block the attach (the VM itself
		// is checked by prlctl's own validation, E4); log and continue.
		ctx.LogWarnf("[v2 devices] image-in-use scan failed, continuing: %v", err)
		return nil
	}
	target := canonicalImagePath(image)
	for _, other := range vms {
		// The target VM is scanned too: prlctl rejects the same image twice on
		// one VM only with a bare "Failed to configure" (E4), so the guard
		// must name it instead of letting it surface as a 500.
		self := other.ID == vmID || other.Name == vmID
		for name, h := range other.Hardware.Hdds {
			if h.Image != "" && canonicalImagePath(h.Image) == target {
				host := other.Name
				if host == "" {
					host = other.ID
				}
				if self {
					host = host + " (this virtual machine)"
				}
				msg := image + " is attached to virtual machine " + host + " as " + name
				return deviceErr(models.DeviceSlugImageInUse, 409, msg, "%s", msg)
			}
		}
	}
	return nil
}
