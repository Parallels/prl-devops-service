package parallelsdesktop

import (
	"encoding/json"
	"testing"

	"github.com/Parallels/prl-devops-service/models"
)

// Guard (G1–G10) and read tests for the v2 device service (card 05).

// ---- reads ----

func TestListAndGetVmDevices(t *testing.T) {
	st := newQa1Store()
	service, _ := deviceTestService(t, st, failRun(t))

	list, err := service.ListVmDevices(createTestContext(), "qa-1")
	if err != nil {
		t.Fatal(err)
	}
	if list.VmState != "stopped" || list.BootOrder != "cdrom0 hdd0" {
		t.Fatalf("list carries vm_state and boot_order from the live read: %+v", list)
	}
	// hdd0, cdrom0, net0, serial0, sound0, usb
	if len(list.Devices) != 6 {
		t.Fatalf("expected 6 devices, got %d: %+v", len(list.Devices), list.Devices)
	}

	dev, err := service.GetVmDevice(createTestContext(), "qa-1", "hdd0")
	if err != nil {
		t.Fatal(err)
	}
	if dev.Type != "hdd" || dev.SizeMB != 1024 || dev.Image != "/Users/dev/Parallels/qa-1.pvm/harddisk1.hdd" {
		t.Fatalf("mapped device: %+v", dev)
	}

	if _, err := service.GetVmDevice(createTestContext(), "qa-1", "hdd1"); err == nil {
		t.Fatalf("missing device must 404")
	} else {
		checkDeviceError(t, err, 404, models.DeviceSlugNotFound, "")
	}
	if _, err := service.ListVmDevices(createTestContext(), "nosuch"); err == nil {
		t.Fatalf("missing VM must 404")
	} else {
		checkDeviceError(t, err, 404, models.DeviceSlugNotFound, "")
	}
}

// ---- guards ----

func TestDeviceGuards(t *testing.T) {
	tmp := t.TempDir()
	realHdd := tmp + "/good.hdd"
	realIso := tmp + "/tools.iso"
	for _, p := range []string{realHdd, realIso} {
		if err := writeFileForTest(p); err != nil {
			t.Fatal(err)
		}
	}
	otherVM := func(image string) models.ParallelsVM {
		var h models.Hardware
		if err := json.Unmarshal([]byte(`{"usb":{"enabled":false},"hdd0":{"enabled":true,"port":"sata:0","image":"`+image+`","type":"expanded","size":"128Mb","online-compact":"off"}}`), &h); err != nil {
			t.Fatal(err)
		}
		return models.ParallelsVM{ID: "other", Name: "other", User: "dev", State: "stopped", Hardware: h}
	}

	cases := []struct {
		name          string
		mutateStore   func(st *deviceStore)
		op            func(s *ParallelsService) error
		wantCode      int
		wantSlug      string
		wantDescripti string
	}{
		{ // G3
			name: "sound singleton already present",
			op: func(s *ParallelsService) error {
				_, err := s.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{Type: "sound", Sound: &models.VmDeviceSoundAdd{}})
				return err
			},
			wantCode: 409, wantSlug: models.DeviceSlugAlreadyExists, wantDescripti: "sound0",
		},
		{ // G3
			name: "usb singleton already present",
			op: func(s *ParallelsService) error {
				_, err := s.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{Type: "usb"})
				return err
			},
			wantCode: 409, wantSlug: models.DeviceSlugAlreadyExists,
		},
		{ // G1
			name: "relative image rejected before any prlctl call",
			op: func(s *ParallelsService) error {
				_, err := s.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{Image: "qa-1.pvm/harddisk2.hdd"}})
				return err
			},
			wantCode: 400, wantSlug: models.DeviceSlugInvalidRequest,
		},
		{ // G4: `..` traversal collapses and the result does not exist
			name: "dotdot image does not resolve",
			op: func(s *ParallelsService) error {
				_, err := s.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{Image: "/Users/dev/Parallels/../../etc/passwd.hdd"}})
				return err
			},
			wantCode: 400, wantSlug: models.DeviceSlugInvalidImage,
		},
		{ // G4
			name: "wrong extension",
			op: func(s *ParallelsService) error {
				_, err := s.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{Image: tmp + "/good.vmdk"}})
				return err
			},
			wantCode: 400, wantSlug: models.DeviceSlugInvalidImage, wantDescripti: ".vmdk",
		},
		{ // G4
			name: "cdrom image must exist",
			op: func(s *ParallelsService) error {
				_, err := s.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{Type: "cdrom", Cdrom: &models.VmDeviceCdromAdd{Image: tmp + "/missing.iso"}})
				return err
			},
			wantCode: 400, wantSlug: models.DeviceSlugInvalidImage,
		},
		{ // G4
			name: "serial output directory must exist",
			op: func(s *ParallelsService) error {
				_, err := s.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{Type: "serial", Serial: &models.VmDeviceSerialAdd{Output: tmp + "/nope/serial.log"}})
				return err
			},
			wantCode: 400, wantSlug: models.DeviceSlugInvalidRequest,
		},
		{ // G5
			name: "hdd image attached to another VM",
			mutateStore: func(st *deviceStore) {
				st.set("other", otherVM(realHdd))
			},
			op: func(s *ParallelsService) error {
				_, err := s.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{Image: realHdd}})
				return err
			},
			wantCode: 409, wantSlug: models.DeviceSlugImageInUse, wantDescripti: "other as hdd0",
		},
		{ // G5 includes the target VM itself (E4: prlctl only says "Failed to configure")
			name: "hdd image already attached to the same VM",
			mutateStore: func(st *deviceStore) {
				vm, _ := st.get("qa-1")
				var extra models.Hdd
				if err := json.Unmarshal([]byte(`{"enabled":true,"port":"sata:2","image":"`+realHdd+`","type":"expanded","size":"1024Mb"}`), &extra); err != nil {
					t.Fatal(err)
				}
				vm.Hardware.Hdds["hdd1"] = extra
				st.set("qa-1", vm)
			},
			op: func(s *ParallelsService) error {
				_, err := s.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{Image: realHdd}})
				return err
			},
			wantCode: 409, wantSlug: models.DeviceSlugImageInUse, wantDescripti: "this virtual machine",
		},
		{ // G5 does not apply to ISOs
			name: "shared ISO is legitimate (no scan block, op reaches prlctl)",
			mutateStore: func(st *deviceStore) {
				var h models.Hardware
				if err := json.Unmarshal([]byte(`{"usb":{"enabled":false},"cdrom0":{"enabled":true,"port":"sata:0","image":"`+realIso+`","state":"disconnected"}}`), &h); err != nil {
					t.Fatal(err)
				}
				st.set("other", models.ParallelsVM{ID: "other", Name: "other", User: "dev", State: "stopped", Hardware: h})
			},
			op: func(s *ParallelsService) error {
				_, err := s.AddVmDevice(createTestContext(), "qa-1", models.VmDeviceAddRequest{Type: "cdrom", Cdrom: &models.VmDeviceCdromAdd{Image: realIso}})
				return err
			},
			// success expected: the shared ISO must not trigger image_in_use
			wantCode: 0,
		},
		{ // G6 shrink
			name: "shrink rejected",
			op: func(s *ParallelsService) error {
				small := int64(512)
				_, err := s.PatchVmDevice(createTestContext(), "qa-1", "hdd0", models.VmDevicePatchRequest{Hdd: &models.VmDeviceHddPatch{SizeMB: &small}})
				return err
			},
			wantCode: 400, wantSlug: models.DeviceSlugInvalidRequest, wantDescripti: "shrinking",
		},
		{ // G6 equal
			name: "equal size is no change, not a silent no-op",
			op: func(s *ParallelsService) error {
				same := int64(1024)
				_, err := s.PatchVmDevice(createTestContext(), "qa-1", "hdd0", models.VmDevicePatchRequest{Hdd: &models.VmDeviceHddPatch{SizeMB: &same}})
				return err
			},
			wantCode: 400, wantSlug: models.DeviceSlugInvalidRequest, wantDescripti: "no change",
		},
		{ // G7 grow while running
			name: "grow on a running VM",
			mutateStore: func(st *deviceStore) {
				vm, _ := st.get("qa-1")
				vm.State = "running"
				st.set("qa-1", vm)
			},
			op: func(s *ParallelsService) error {
				big := int64(2048)
				_, err := s.PatchVmDevice(createTestContext(), "qa-1", "hdd0", models.VmDevicePatchRequest{Hdd: &models.VmDeviceHddPatch{SizeMB: &big}})
				return err
			},
			wantCode: 409, wantSlug: models.DeviceSlugVmRunning,
		},
		{ // G2
			name: "patch unknown device",
			op: func(s *ParallelsService) error {
				off := false
				_, err := s.PatchVmDevice(createTestContext(), "qa-1", "hdd1", models.VmDevicePatchRequest{Enabled: &off})
				return err
			},
			wantCode: 404, wantSlug: models.DeviceSlugNotFound,
		},
		{ // sub-object mismatch (service line of defence)
			name: "net sub-object on an hdd name",
			op: func(s *ParallelsService) error {
				_, err := s.PatchVmDevice(createTestContext(), "qa-1", "hdd0", models.VmDevicePatchRequest{Net: &models.VmDeviceNetPatch{NetType: "shared"}})
				return err
			},
			wantCode: 400, wantSlug: models.DeviceSlugInvalidRequest,
		},
		{ // G8 image mode type (models Validate already rejected bad enums)
			name: "destroy image on a net device",
			op: func(s *ParallelsService) error {
				_, err := s.RemoveVmDevice(createTestContext(), "qa-1", "net0", models.VmDeviceRemoveQuery{Image: "destroy"})
				return err
			},
			wantCode: 400, wantSlug: models.DeviceSlugInvalidRequest,
		},
		{ // G8 confirm
			name: "destroy_force with the wrong confirm",
			op: func(s *ParallelsService) error {
				_, err := s.RemoveVmDevice(createTestContext(), "qa-1", "hdd0", models.VmDeviceRemoveQuery{Image: "destroy_force", Confirm: "hdd7"})
				return err
			},
			wantCode: 400, wantSlug: models.DeviceSlugInvalidRequest,
		},
		{ // G2 remove
			name: "remove unknown device",
			op: func(s *ParallelsService) error {
				_, err := s.RemoveVmDevice(createTestContext(), "qa-1", "serial1", models.VmDeviceRemoveQuery{})
				return err
			},
			wantCode: 404, wantSlug: models.DeviceSlugNotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := newQa1Store()
			if tc.mutateStore != nil {
				tc.mutateStore(st)
			}
			// failRun: guards must decide every case below without prlctl —
			// except the shared-ISO row which must *reach* prlctl (exit 0).
			prlctl := failRun(t)
			if tc.wantCode == 0 {
				// The shared-ISO row must reach prlctl: mimic a successful
				// cdrom add so the flow can complete.
				prlctl = func(call runCall, st *deviceStore) (string, string, int) {
					name := addCdromToStore(st, call.args[1])
					return "Created " + name + " (+) sata:9 image='x' state=disconnected\nThe VM has been successfully configured.", "", 0
				}
			}
			service, _ := deviceTestService(t, st, prlctl)
			err := tc.op(service)
			if tc.wantCode == 0 {
				if err != nil {
					t.Fatalf("expected success, got %v", err)
				}
				return
			}
			checkDeviceError(t, err, tc.wantCode, tc.wantSlug, tc.wantDescripti)
		})
	}
}
