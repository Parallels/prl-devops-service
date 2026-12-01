package parallelsdesktop

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Parallels/prl-devops-service/models"
)

// Mutation flow tests (card 04 verbatim fixtures through the real service
// code with a fake prlctl) and the G9 per-VM lock tests.

// ---- mutation flows (card 04 verbatim fixtures) ----

func TestAddHddFlow(t *testing.T) {
	st := newQa1Store()
	service, calls := deviceTestService(t, st, func(call runCall, st *deviceStore) (string, string, int) {
		// prlctl grows the VM: add hdd1 exactly as E1/E3 did.
		vm, _ := st.get("qa-1")
		var extra models.Hdd
		json.Unmarshal([]byte(`{"enabled":true,"port":"sata:2","image":"/Users/dev/Parallels/qa-1.pvm/harddisk2.hdd","type":"expanded","size":"1024Mb","online-compact":"on"}`), &extra)
		vm.Hardware.Hdds["hdd1"] = extra
		st.set("qa-1", vm)
		return fixtureHddAdd, "", 0
	})

	resp, err := service.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{
		Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 1024},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"set", "qa-1", "--device-add", "hdd", "--size", "1024"}
	if strings.Join((*calls)[0].args, " ") != strings.Join(want, " ") {
		t.Fatalf("argv: got %v want %v", (*calls)[0].args, want)
	}
	if (*calls)[0].user != "dev" {
		t.Fatalf("must run as the VM user, got %q", (*calls)[0].user)
	}
	if resp.Operation != "add" || resp.VmID != "qa-1" || resp.VmState != "stopped" {
		t.Fatalf("base fields: %+v", resp)
	}
	if resp.Device == nil || resp.Device.Name != "hdd1" || resp.Device.SizeMB != 1024 {
		t.Fatalf("device built from the AFTER state: %+v", resp.Device)
	}
	if resp.RequiresRestart {
		t.Fatalf("stopped-VM add is live, no restart flag")
	}
	if resp.BootOrder != "cdrom0 hdd0" {
		t.Fatalf("boot order from the after state: %q", resp.BootOrder)
	}
	if !strings.Contains(strings.Join(resp.Warnings, "|"), "boot order") {
		t.Fatalf("G10 warning for boot-order append missing: %v", resp.Warnings)
	}
}

func TestAddNameFromDiffWhenStdoutDisagrees(t *testing.T) {
	st := newQa1Store()
	service, _ := deviceTestService(t, st, func(_ runCall, st *deviceStore) (string, string, int) {
		vm, _ := st.get("qa-1")
		var extra models.Hdd
		json.Unmarshal([]byte(`{"enabled":true,"port":"sata:2","image":"/Users/dev/Parallels/qa-1.pvm/harddisk9.hdd","type":"expanded","size":"128Mb","online-compact":"off"}`), &extra)
		vm.Hardware.Hdds["hdd1"] = extra
		st.set("qa-1", vm)
		// stdout claims hdd7 — the Hardware diff (hdd1) wins (card 05).
		return "Created hdd7 (+) sata:9 image='x'\nThe VM has been successfully configured.", "", 0
	})
	resp, err := service.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{
		Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 128},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Device == nil || resp.Device.Name != "hdd1" {
		t.Fatalf("diff must win over the parsed name: %+v", resp.Device)
	}
}

func TestAddWithoutIdentifiableDeviceIs500(t *testing.T) {
	st := newQa1Store()
	service, _ := deviceTestService(t, st, func(_ runCall, _ *deviceStore) (string, string, int) {
		return "The VM has been successfully configured.", "", 0 // no Created line, no diff
	})
	_, err := service.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{
		Type: "net", Net: &models.VmDeviceNetAdd{NetType: "shared"},
	})
	checkDeviceError(t, err, 500, models.DeviceSlugPrlctlFailed, "could not be identified")
}

func TestAddOnRunningVMSetsRequiresRestart(t *testing.T) {
	st := newQa1Store()
	vm, _ := st.get("qa-1")
	vm.State = "running"
	st.set("qa-1", vm)
	service, _ := deviceTestService(t, st, func(_ runCall, st *deviceStore) (string, string, int) {
		vm, _ := st.get("qa-1")
		var extra models.Hdd
		json.Unmarshal([]byte(`{"enabled":true,"port":"sata:5","image":"/Users/dev/Parallels/qa-1.pvm/harddisk8.hdd","type":"expanded","size":"128Mb","online-compact":"on"}`), &extra)
		vm.Hardware.Hdds["hdd4"] = extra
		st.set("qa-1", vm)
		return fixtureHddAddRunning, "", 0 // E6 verbatim
	})
	resp, err := service.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{
		Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 128},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.RequiresRestart {
		t.Fatalf("restart notice + state=disconnected on a running VM must set requires_restart: %+v", resp)
	}
	joined := strings.Join(resp.Warnings, "|")
	if !strings.Contains(joined, "The changes will take effect after you restart the virtual machine") {
		t.Fatalf("prlctl notice copied into warnings: %v", resp.Warnings)
	}
	if resp.VmState != "running" {
		t.Fatalf("vm_state from the after state: %q", resp.VmState)
	}
}

func TestRemoveFlows(t *testing.T) {
	// detach: success, echo of the before-state image.
	st := newQa1Store()
	service, calls := deviceTestService(t, st, func(_ runCall, st *deviceStore) (string, string, int) {
		vm, _ := st.get("qa-1")
		delete(vm.Hardware.Hdds, "hdd0")
		st.set("qa-1", vm)
		return fixtureDel, "", 0 // E3 verbatim
	})
	resp, err := service.RemoveVmDevice(createTestContext(), "qa-1", "hdd0", models.VmDeviceRemoveQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join((*calls)[0].args, " ") != "set qa-1 --device-del hdd0 --detach-only" {
		t.Fatalf("argv: %v", (*calls)[0].args)
	}
	if resp.Removed == nil || resp.Removed.Name != "hdd0" || resp.Removed.Type != "hdd" ||
		resp.Removed.Image != "/Users/dev/Parallels/qa-1.pvm/harddisk1.hdd" || resp.Removed.ImageDeleted {
		t.Fatalf("removed echo from the BEFORE state: %+v", resp.Removed)
	}
	if resp.Device != nil {
		t.Fatalf("remove returns no device: %+v", resp.Device)
	}
	if !strings.Contains(strings.Join(resp.Warnings, "|"), "boot order") {
		t.Fatalf("hdd0 was in the boot order (G10): %v", resp.Warnings)
	}

	// destroy refused by a snapshot (E5a verbatim) → 409 + names, **no**
	// mutation reported.
	st2 := newQa1Store()
	service2, _ := deviceTestService(t, st2, func(_ runCall, _ *deviceStore) (string, string, int) {
		return "Remove the hdd1 device.",
			"Unable to commit VM configuration: Unable to delete Hard Disk 2.This disk is in use by the following snapshots: e5.\nFailed to configure the virtual machine.", 255
	})
	_, err = service2.RemoveVmDevice(createTestContext(), "qa-1", "hdd0", models.VmDeviceRemoveQuery{Image: "destroy"})
	checkDeviceError(t, err, 409, models.DeviceSlugSnapshotInUse, "e5")

	// destroy_force happy path: deleted flag + damage warning.
	st3 := newQa1Store()
	service3, calls3 := deviceTestService(t, st3, func(_ runCall, st *deviceStore) (string, string, int) {
		vm, _ := st.get("qa-1")
		delete(vm.Hardware.Hdds, "hdd0")
		st.set("qa-1", vm)
		return fixtureDel, "", 0
	})
	resp, err = service3.RemoveVmDevice(createTestContext(), "qa-1", "hdd0", models.VmDeviceRemoveQuery{Image: "destroy_force", Confirm: "hdd0"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join((*calls3)[0].args, " ") != "set qa-1 --device-del hdd0 --destroy-image-force" {
		t.Fatalf("argv: %v", (*calls3)[0].args)
	}
	if !resp.Removed.ImageDeleted || !strings.Contains(strings.Join(resp.Warnings, "|"), "damaged") {
		t.Fatalf("destroy_force flags and warning: %+v %v", resp.Removed, resp.Warnings)
	}
}

func TestPatchAndConnectFlows(t *testing.T) {
	// disable (E13 verbatim Configured (-))
	st := newQa1Store()
	service, calls := deviceTestService(t, st, func(_ runCall, st *deviceStore) (string, string, int) {
		vm, _ := st.get("qa-1")
		h := vm.Hardware.Hdds["hdd0"]
		h.Enabled = false
		vm.Hardware.Hdds["hdd0"] = h
		st.set("qa-1", vm)
		return "Configured hdd0 (-) sata:0 image='/Users/dev/Parallels/qa-1.pvm/harddisk1.hdd' type='expanded' 1024Mb online-compact=on\nThe VM has been successfully configured.", "", 0
	})
	off := false
	resp, err := service.PatchVmDevice(createTestContext(), "qa-1", "hdd0", models.VmDevicePatchRequest{Enabled: &off})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join((*calls)[0].args, " ") != "set qa-1 --device-set hdd0 --disable" {
		t.Fatalf("argv: %v", (*calls)[0].args)
	}
	if resp.Device == nil || resp.Device.Enabled || resp.Operation != "set" {
		t.Fatalf("device from the after state: %+v", resp.Device)
	}

	// grow on a stopped VM (E13 final verbatim)
	st2 := newQa1Store()
	service2, _ := deviceTestService(t, st2, func(_ runCall, st *deviceStore) (string, string, int) {
		vm, _ := st.get("qa-1")
		h := vm.Hardware.Hdds["hdd0"]
		h.Size = "2048Mb"
		vm.Hardware.Hdds["hdd0"] = h
		st.set("qa-1", vm)
		return fixtureHddGrow, "", 0
	})
	big := int64(2048)
	resp, err = service2.PatchVmDevice(createTestContext(), "qa-1", "hdd0", models.VmDevicePatchRequest{Hdd: &models.VmDeviceHddPatch{SizeMB: &big}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Device.SizeMB != 2048 {
		t.Fatalf("grown device: %+v", resp.Device)
	}

	// connect on a pending device (E12) → 409 restart_required
	st3 := newQa1Store()
	service3, _ := deviceTestService(t, st3, func(_ runCall, _ *deviceStore) (string, string, int) {
		return "Connect device: cdrom0",
			"Failed to connect device: The changes will take effect after you restart the virtual machine. To apply the changes, shut down your guest operating system and then start the virtual machine again.\nFailed to configure the virtual machine.", 255
	})
	_, err = service3.ConnectVmDevice(createTestContext(), "qa-1", "cdrom0", true)
	checkDeviceError(t, err, 409, models.DeviceSlugRestartRequired, "")

	// unknown prlctl failure → 500 with the stderr verbatim
	st4 := newQa1Store()
	service4, _ := deviceTestService(t, st4, func(_ runCall, _ *deviceStore) (string, string, int) {
		return "", "Some future prlctl error nobody mapped yet.", 255
	})
	_, err = service4.ConnectVmDevice(createTestContext(), "qa-1", "cdrom0", false)
	checkDeviceError(t, err, 500, models.DeviceSlugPrlctlFailed, "Some future prlctl error nobody mapped yet.")

	// connect happy path with the restart notice in stdout (F10)
	st5 := newQa1Store()
	service5, _ := deviceTestService(t, st5, func(_ runCall, _ *deviceStore) (string, string, int) {
		return "Connect device: cdrom0\n" + vmRestartNoticeText + ". To apply the changes, shut down your guest operating system and then start the virtual machine again.\nThe VM has been successfully configured.", "", 0
	})
	resp, err = service5.ConnectVmDevice(createTestContext(), "qa-1", "cdrom0", true)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.RequiresRestart || resp.Operation != "connect" || resp.Device == nil {
		t.Fatalf("successful connect carrying the notice: %+v", resp)
	}
}

// ---- G9: the per-VM lock ----

func TestAddsToTheSameVMSerialise(t *testing.T) {
	st := newQa1Store()
	var mu sync.Mutex
	inFlight, maxInFlight := 0, 0
	nextName := func() string {
		vm, _ := st.get("qa-1")
		for i := 1; i < 10; i++ {
			name := fmt.Sprintf("hdd%d", i)
			if _, taken := vm.Hardware.Hdds[name]; !taken {
				return name
			}
		}
		return "hdd9"
	}
	service, _ := deviceTestService(t, st, func(call runCall, st *deviceStore) (string, string, int) {
		mu.Lock()
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()
		time.Sleep(20 * time.Millisecond) // widen the race window prlctl would have
		name := nextName()
		vm, _ := st.get("qa-1")
		var extra models.Hdd
		json.Unmarshal([]byte(`{"enabled":true,"port":"sata:2","image":"/d/`+name+`.hdd","type":"expanded","size":"128Mb","online-compact":"off"}`), &extra)
		vm.Hardware.Hdds[name] = extra
		st.set("qa-1", vm)
		mu.Lock()
		inFlight--
		mu.Unlock()
		return "Created " + name + " (+) sata:2\nThe VM has been successfully configured.", "", 0
	})

	var wg sync.WaitGroup
	names := make([]string, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp, err := service.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{
				Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 128},
			})
			errs[i] = err
			if resp != nil && resp.Device != nil {
				names[i] = resp.Device.Name
			}
		}(i)
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("add %d: %v", i, errs[i])
		}
	}
	if maxInFlight != 1 {
		t.Fatalf("device operations on one VM must serialise, saw %d in flight", maxInFlight)
	}
	if (names[0] == "hdd1" && names[1] == "hdd2") || (names[0] == "hdd2" && names[1] == "hdd1") {
		return
	}
	t.Fatalf("second add must see the first's device (before-state under the lock): %v", names)
}

func TestAddsToDifferentVMsDoNotBlock(t *testing.T) {
	st := newQa1Store()
	st.set("qa-2", models.ParallelsVM{ID: "qa-2", Name: "qa-2", User: "dev", State: "stopped", Hardware: models.Hardware{}})

	arrived := make(chan string, 2)
	proceed := make(chan struct{})
	go func() {
		<-arrived
		<-arrived
		close(proceed)
	}()
	service, _ := deviceTestService(t, st, func(call runCall, st *deviceStore) (string, string, int) {
		vmID := call.args[1]
		arrived <- vmID
		select {
		case <-proceed:
		case <-time.After(2 * time.Second):
			return "", "operations were serialised across VMs", 255
		}
		name := addCdromToStore(st, vmID)
		return "Created " + name + " (+) sata:9 image='x' state=disconnected\nThe VM has been successfully configured.", "", 0
	})
	// qa-1 already has hdd0; use cdrom to keep the diff clean on both VMs.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, id := range []string{"qa-1", "qa-2"} {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			_, err := service.AddVmDevice(createTestContext(), id, models.VmDeviceAddRequest{
				Type: "cdrom", Cdrom: &models.VmDeviceCdromAdd{Image: mustExistingIso(t)},
			})
			errs[i] = err
		}(i, id)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("add to VM %d failed (cross-VM blocking?): %v", i, err)
		}
	}
}
