package parallelsdesktop

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/models"
)

// The six v2 device operations (card 05). Every mutation runs the same
// sequence: resolve → lock (G9) → resolve under the lock (the before-state
// guards and the add diff are computed from it, so two adds to the same VM
// serialise) → validate+guards → run prlctl → classify → re-read live →
// build the response from the **after** state. Exit code is the truth;
// stdout only ever extracts.

const (
	vmDeviceStateStopped = "stopped"
	vmDeviceStateRunning = "running"
)

// classifyDeviceFailure maps a classified prlctl failure onto plan §3.5:
// slug in Stack[0].Error, message text, stderr verbatim in
// Stack[0].Description (and in the message for prlctl_failed).
func classifyDeviceFailure(pe PrlctlError) *errors.SystemError {
	switch pe.Kind {
	case PrlctlErrorNotFound:
		return deviceErr(models.DeviceSlugNotFound, 404, pe.Detail, "prlctl: %s", pe.Message)
	case PrlctlErrorAlreadyExists:
		return deviceErr(models.DeviceSlugAlreadyExists, 409, pe.Detail, "prlctl: %s", pe.Message)
	case PrlctlErrorImageInUse:
		return deviceErr(models.DeviceSlugImageInUse, 409, pe.Detail, "prlctl: %s", pe.Message)
	case PrlctlErrorSnapshotInUse:
		names := strings.Join(pe.SnapshotNames, ", ")
		return deviceErr(models.DeviceSlugSnapshotInUse, 409, names,
			"prlctl: %s (snapshots: %s)", pe.Message, names)
	case PrlctlErrorVmRunning:
		return deviceErr(models.DeviceSlugVmRunning, 409, pe.Detail, "prlctl: %s", pe.Message)
	case PrlctlErrorRestartRequired:
		return deviceErr(models.DeviceSlugRestartRequired, 409, pe.Detail, "prlctl: %s", pe.Message)
	case PrlctlErrorInvalidParameter:
		return deviceErr(models.DeviceSlugInvalidRequest, 400, pe.Detail, "prlctl: %s", pe.Message)
	default:
		return deviceErr(models.DeviceSlugPrlctlFailed, 500, pe.Detail, "prlctl failed: %s", pe.Detail)
	}
}

// runDeviceOp executes `prlctl set <vmId> <argv…>` as the VM's user. It
// returns the parsed failure (nil on success — exit code 0 is success
// whatever stdout looks like).
func (s *ParallelsService) runDeviceOp(ctx basecontext.ApiContext, vm *models.ParallelsVM, argv []string) (string, *PrlctlError) {
	args := append([]string{"set", vm.ID}, argv...)
	stdout, stderr, exitCode, _ := s.runDevicePrlctl(ctx, vm.User, args)
	if exitCode == 0 {
		return stdout, nil
	}
	pe := ClassifyPrlctlError(exitCode, stderr, stdout)
	return stdout, &pe
}

func mutationBase(vmID, operation string, after *models.ParallelsVM) *models.VmDeviceMutationResponse {
	return &models.VmDeviceMutationResponse{
		Operation: operation,
		VmID:      vmID,
		VmState:   after.State,
		BootOrder: after.BootOrder,
	}
}

// collectRestartWarning copies prlctl's own restart notice into warnings[]
// (F10: never synthesised from silence, only copied from the output).
func collectRestartWarning(stdout string, resp *models.VmDeviceMutationResponse) {
	if !HasRestartNotice(stdout) {
		return
	}
	for _, line := range strings.Split(stdout, "\n") {
		if strings.Contains(line, vmRestartNoticeText) {
			resp.RequiresRestart = true
			resp.Warnings = append(resp.Warnings, strings.TrimSpace(line))
			return
		}
	}
}

// AddVmDevice POST /v2/machines/{id}/devices.
func (s *ParallelsService) AddVmDevice(ctx basecontext.ApiContext, vmID string, req models.VmDeviceAddRequest) (*models.VmDeviceMutationResponse, error) {
	if err := req.Validate(); err != nil { // G1
		return nil, deviceErr(models.DeviceSlugInvalidRequest, 400, "", "%s", errorMessage(err))
	}
	if _, err := s.resolveDeviceVm(ctx, vmID); err != nil {
		return nil, err
	}

	unlock, err := lockVm(ctx, vmID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	before, err := s.resolveDeviceVm(ctx, vmID)
	if err != nil {
		return nil, err
	}

	if err := guardSingleton(before.Hardware, req.Type); err != nil { // G3
		return nil, err
	}
	switch req.Type {
	case models.VmDeviceTypeHdd:
		if req.Hdd.Image != "" {
			clean, err := sanitizeDevicePath(req.Hdd.Image, "hdd_image") // G4
			if err != nil {
				return nil, err
			}
			req.Hdd.Image = clean
			if err := s.guardImageNotAttached(ctx, before.ID, clean); err != nil { // G5
				return nil, err
			}
		}
	case models.VmDeviceTypeCdrom:
		clean, err := sanitizeDevicePath(req.Cdrom.Image, "cdrom_image")
		if err != nil {
			return nil, err
		}
		req.Cdrom.Image = clean
	case models.VmDeviceTypeSerial:
		if req.Serial.Output != "" {
			clean, err := sanitizeDevicePath(req.Serial.Output, "serial_output")
			if err != nil {
				return nil, err
			}
			req.Serial.Output = clean
		}
	}

	argv, err := BuildVmDeviceAddArgs(&req)
	if err != nil {
		return nil, err
	}
	stdout, pe := s.runDeviceOp(ctx, before, argv)
	if pe != nil {
		return nil, classifyDeviceFailure(*pe)
	}

	after, err := s.resolveDeviceVm(ctx, vmID)
	if err != nil {
		return nil, deviceErr(models.DeviceSlugPrlctlFailed, 500, "",
			"the device was added but the virtual machine could not be re-read: %v", err)
	}

	// The parsed name and the before/after key diff must agree; on
	// disagreement trust the diff (card 05) — the Hardware map is the truth.
	parsed, haveParsed := ParseCreatedName(stdout)
	diff := addedDeviceName(before.Hardware, after.Hardware, req.Type)
	name := ""
	switch {
	case diff != "" && haveParsed && diff != parsed:
		ctx.LogWarnf("[v2 devices] add %s: prlctl printed %q but the Hardware diff says %q — trusting the diff",
			req.Type, parsed, diff)
		name = diff
	case diff != "":
		name = diff
	case haveParsed:
		name = parsed
	default:
		return nil, deviceErr(models.DeviceSlugPrlctlFailed, 500, stdout,
			"prlctl reported success but the created device could not be identified")
	}

	dev, ok := models.HardwareToVmDevice(after.Hardware, name)
	if !ok {
		return nil, deviceErr(models.DeviceSlugPrlctlFailed, 500, "",
			"prlctl created %s but it is not present in the VM configuration", name)
	}

	resp := mutationBase(vmID, models.VmDeviceOperationAdd, after)
	resp.Device = &dev
	collectRestartWarning(stdout, resp)
	// E6: an add accepted on a running VM ends `state=disconnected` on the
	// Created line. Gated on running because a stopped-VM cdrom/serial add
	// legitimately shows `state=disconnected` too (E13).
	if !resp.RequiresRestart && after.State == vmDeviceStateRunning && CreatedDisconnected(stdout) {
		resp.RequiresRestart = true
	}
	if req.Type == models.VmDeviceTypeHdd || req.Type == models.VmDeviceTypeCdrom {
		resp.Warnings = append(resp.Warnings, "new devices are appended to the boot order (G10)")
	}
	return resp, nil
}

// PatchVmDevice PATCH /v2/machines/{id}/devices/{name}.
func (s *ParallelsService) PatchVmDevice(ctx basecontext.ApiContext, vmID, name string, req models.VmDevicePatchRequest) (*models.VmDeviceMutationResponse, error) {
	if !vmDeviceName.MatchString(name) {
		return nil, deviceErr(models.DeviceSlugNotFound, 404, name, "device %s does not exist (G2: a name outside the prlctl naming scheme cannot exist)", name)
	}
	if err := req.Validate(); err != nil { // G1
		return nil, deviceErr(models.DeviceSlugInvalidRequest, 400, "", "%s", errorMessage(err))
	}
	if _, err := s.resolveDeviceVm(ctx, vmID); err != nil {
		return nil, err
	}

	unlock, err := lockVm(ctx, vmID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	before, err := s.resolveDeviceVm(ctx, vmID)
	if err != nil {
		return nil, err
	}

	if !deviceExistsIn(before.Hardware, name) { // G2
		return nil, deviceErr(models.DeviceSlugNotFound, 404, "", "device %s does not exist", name)
	}

	// The sub-object must match the name's type (the controller checks this
	// too; the service is the last line before prlctl).
	want := deviceTypeOf(name)
	mismatch := (req.Hdd != nil && want != models.VmDeviceTypeHdd) ||
		(req.Net != nil && want != models.VmDeviceTypeNet) ||
		(req.Serial != nil && want != models.VmDeviceTypeSerial) ||
		(req.Sound != nil && want != models.VmDeviceTypeSound)
	if mismatch {
		return nil, deviceErr(models.DeviceSlugInvalidRequest, 400, name, "the request sub-object does not match device %s", name)
	}

	if req.Serial != nil && req.Serial.Output != "" {
		clean, err := sanitizeDevicePath(req.Serial.Output, "serial_output") // G4
		if err != nil {
			return nil, err
		}
		req.Serial.Output = clean
	}

	if req.Hdd != nil && req.Hdd.SizeMB != nil { // G6 + G7
		cur, ok := models.VmDeviceSizeFromRead(before.Hardware.Hdds[name].Size)
		if !ok {
			return nil, deviceErr(models.DeviceSlugPrlctlFailed, 500, before.Hardware.Hdds[name].Size,
				"current size of %s could not be read", name)
		}
		if *req.Hdd.SizeMB < cur {
			return nil, deviceErr(models.DeviceSlugInvalidRequest, 400, "",
				"shrinking is not supported: current size of %s is %dMb, requested %dMb", name, cur, *req.Hdd.SizeMB)
		}
		if *req.Hdd.SizeMB == cur {
			return nil, deviceErr(models.DeviceSlugInvalidRequest, 400, "",
				"no change: %s is already %dMb", name, cur)
		}
		if before.State != vmDeviceStateStopped {
			return nil, deviceErr(models.DeviceSlugVmRunning, 409, before.State,
				"resizing a disk requires the virtual machine to be stopped (state: %s)", before.State)
		}
	}

	argv, err := BuildVmDeviceSetArgs(name, &req)
	if err != nil {
		return nil, err
	}
	stdout, pe := s.runDeviceOp(ctx, before, argv)
	if pe != nil {
		return nil, classifyDeviceFailure(*pe)
	}

	after, err := s.resolveDeviceVm(ctx, vmID)
	if err != nil {
		return nil, deviceErr(models.DeviceSlugPrlctlFailed, 500, "",
			"the device was changed but the virtual machine could not be re-read: %v", err)
	}
	if parsed, _, okP := ParseConfiguredName(stdout); okP && parsed != name {
		ctx.LogWarnf("[v2 devices] set %s: prlctl echoed %q — answering for the addressed device %s", name, parsed, name)
	}

	dev, ok := models.HardwareToVmDevice(after.Hardware, name)
	if !ok {
		return nil, deviceErr(models.DeviceSlugPrlctlFailed, 500, "",
			"device %s disappeared from the VM configuration during the change", name)
	}
	resp := mutationBase(vmID, models.VmDeviceOperationSet, after)
	resp.Device = &dev
	collectRestartWarning(stdout, resp)
	return resp, nil
}

// RemoveVmDevice DELETE /v2/machines/{id}/devices/{name}.
func (s *ParallelsService) RemoveVmDevice(ctx basecontext.ApiContext, vmID, name string, q models.VmDeviceRemoveQuery) (*models.VmDeviceMutationResponse, error) {
	if !vmDeviceName.MatchString(name) {
		return nil, deviceErr(models.DeviceSlugNotFound, 404, name, "device %s does not exist (G2: a name outside the prlctl naming scheme cannot exist)", name)
	}
	if err := q.Validate(); err != nil {
		return nil, deviceErr(models.DeviceSlugInvalidRequest, 400, "", "%s", errorMessage(err))
	}
	if _, err := s.resolveDeviceVm(ctx, vmID); err != nil {
		return nil, err
	}

	unlock, err := lockVm(ctx, vmID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	before, err := s.resolveDeviceVm(ctx, vmID)
	if err != nil {
		return nil, err
	}

	if !deviceExistsIn(before.Hardware, name) { // G2
		return nil, deviceErr(models.DeviceSlugNotFound, 404, "", "device %s does not exist", name)
	}

	deviceType := deviceTypeOf(name)
	if q.Image != "" && q.Image != models.VmDeviceRemoveImageDetach && deviceType != models.VmDeviceTypeHdd {
		return nil, deviceErr(models.DeviceSlugInvalidRequest, 400, q.Image,
			"image=%s is only supported for hdd devices", q.Image)
	}
	if q.Image == models.VmDeviceRemoveImageDestroyForce && q.Confirm != name { // G8
		return nil, deviceErr(models.DeviceSlugInvalidRequest, 400, q.Confirm,
			"image=destroy_force requires confirm=%s", name)
	}

	// The image path only exists **before** the op (it is gone afterwards).
	var removedImage string
	if deviceType == models.VmDeviceTypeHdd {
		removedImage = before.Hardware.Hdds[name].Image
	}

	argv, err := BuildVmDeviceDelArgs(name, q.Image)
	if err != nil {
		return nil, err
	}
	stdout, pe := s.runDeviceOp(ctx, before, argv)
	if pe != nil {
		return nil, classifyDeviceFailure(*pe) // E5a: snapshot block → 409 + names, no state change reported
	}

	after, err := s.resolveDeviceVm(ctx, vmID)
	if err != nil {
		return nil, deviceErr(models.DeviceSlugPrlctlFailed, 500, "",
			"the device was removed but the virtual machine could not be re-read: %v", err)
	}

	resp := mutationBase(vmID, models.VmDeviceOperationRemove, after)
	resp.Removed = &models.RemovedDevice{
		Name:         name,
		Type:         deviceType,
		Image:        removedImage,
		ImageDeleted: q.Image == models.VmDeviceRemoveImageDestroy || q.Image == models.VmDeviceRemoveImageDestroyForce,
	}
	if deviceExistsIn(after.Hardware, name) {
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("device %s is still reported in the VM configuration", name))
	}
	if q.Image == models.VmDeviceRemoveImageDestroyForce {
		resp.Warnings = append(resp.Warnings, "the image file was force-deleted; snapshots referencing it are damaged")
	} else if q.Image == models.VmDeviceRemoveImageDestroy {
		resp.Warnings = append(resp.Warnings, "the image file was deleted; snapshots referencing it are damaged")
	}
	if bootOrderContains(before.BootOrder, name) { // G10
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("%s was in the boot order; a re-attached OS disk lands last", name))
	}
	collectRestartWarning(stdout, resp)
	return resp, nil
}

// ConnectVmDevice POST /v2/machines/{id}/devices/{name}/connect|disconnect.
func (s *ParallelsService) ConnectVmDevice(ctx basecontext.ApiContext, vmID, name string, connect bool) (*models.VmDeviceMutationResponse, error) {
	if !vmDeviceName.MatchString(name) {
		return nil, deviceErr(models.DeviceSlugNotFound, 404, name, "device %s does not exist (G2: a name outside the prlctl naming scheme cannot exist)", name)
	}
	if _, err := s.resolveDeviceVm(ctx, vmID); err != nil {
		return nil, err
	}

	unlock, err := lockVm(ctx, vmID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	before, err := s.resolveDeviceVm(ctx, vmID)
	if err != nil {
		return nil, err
	}

	if !deviceExistsIn(before.Hardware, name) { // G2
		return nil, deviceErr(models.DeviceSlugNotFound, 404, "", "device %s does not exist", name)
	}

	argv, err := BuildVmDeviceConnectArgs(name, connect)
	if err != nil {
		return nil, err
	}
	stdout, pe := s.runDeviceOp(ctx, before, argv)
	if pe != nil {
		return nil, classifyDeviceFailure(*pe) // E12 pending connect → 409 restart_required
	}

	after, err := s.resolveDeviceVm(ctx, vmID)
	if err != nil {
		return nil, deviceErr(models.DeviceSlugPrlctlFailed, 500, "",
			"the operation succeeded but the virtual machine could not be re-read: %v", err)
	}
	dev, ok := models.HardwareToVmDevice(after.Hardware, name)
	if !ok {
		return nil, deviceErr(models.DeviceSlugPrlctlFailed, 500, "", "device %s is not present in the VM configuration", name)
	}
	operation := models.VmDeviceOperationConnect
	if !connect {
		operation = models.VmDeviceOperationDisconnect
	}
	resp := mutationBase(vmID, operation, after)
	resp.Device = &dev
	collectRestartWarning(stdout, resp)
	return resp, nil
}

// deviceTypeOf maps a validated device name to its type word.
func deviceTypeOf(name string) string {
	if name == models.VmDeviceTypeUsb {
		return models.VmDeviceTypeUsb
	}
	return strings.TrimRight(name, "0123456789")
}

func bootOrderContains(bootOrder, name string) bool {
	for _, n := range strings.Fields(bootOrder) {
		if n == name {
			return true
		}
	}
	return false
}

// addedDeviceName is the before/after Hardware key diff for an add: the
// single new key, or "" when the diff is not a clean single addition.
func addedDeviceName(before, after models.Hardware, deviceType string) string {
	if deviceType == models.VmDeviceTypeUsb {
		if !before.USB.Enabled && after.USB.Enabled {
			return models.VmDeviceTypeUsb
		}
		return ""
	}
	keysOf := func(h models.Hardware) map[string]bool {
		out := map[string]bool{}
		switch deviceType {
		case models.VmDeviceTypeHdd:
			for k := range h.Hdds {
				out[k] = true
			}
		case models.VmDeviceTypeCdrom:
			for k := range h.CdRoms {
				out[k] = true
			}
		case models.VmDeviceTypeNet:
			for k := range h.Nets {
				out[k] = true
			}
		case models.VmDeviceTypeSerial:
			for k := range h.Serials {
				out[k] = true
			}
		case models.VmDeviceTypeSound:
			for k := range h.Sounds {
				out[k] = true
			}
		}
		return out
	}
	was := keysOf(before)
	newOnes := []string{}
	for k := range keysOf(after) {
		if !was[k] {
			newOnes = append(newOnes, k)
		}
	}
	if len(newOnes) == 1 {
		return newOnes[0]
	}
	if len(newOnes) > 1 {
		sort.Strings(newOnes)
	}
	return ""
}
