package parallelsdesktop

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/models"
)

// The argv contract with prlctl 27.1.0 (58756): one row per operation of
// card 04. Values are one argv element each; `add` carries the type word and
// never a device name (E1).

func TestBuildVmDeviceAddArgs(t *testing.T) {
	pos := 2
	on, off := true, false

	cases := []struct {
		name      string
		request   *models.VmDeviceAddRequest
		want      []string
		wantError string
	}{
		{
			name:    "hdd size minimal",
			request: &models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 1024}},
			want:    []string{"--device-add", "hdd", "--size", "1024"},
		},
		{
			name: "hdd size full (option order mirrors the prlctl help text)",
			request: &models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{
				SizeMB: 1024, DiskType: "expand", Split: true, Iface: "sata",
				Position: &pos, Subtype: "lsi-sas", OnlineCompact: &on, AllocPolicy: "sparse",
			}},
			want: []string{"--device-add", "hdd", "--size", "1024", "--type", "expand", "--split",
				"--iface", "sata", "--position", "2", "--subtype", "lsi-sas", "--online-compact", "on",
				"--alloc-policy", "sparse"},
		},
		{
			name:    "hdd plain",
			request: &models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 4096, DiskType: "plain"}},
			want:    []string{"--device-add", "hdd", "--size", "4096", "--type", "plain"},
		},
		{
			name:    "hdd image attaches only (E4: geometry comes from the image)",
			request: &models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{Image: "/Users/dev/Parallels/qa-1.pvm/harddisk3.hdd"}},
			want:    []string{"--device-add", "hdd", "--image", "/Users/dev/Parallels/qa-1.pvm/harddisk3.hdd"},
		},
		{
			name:    "hdd online-compact off",
			request: &models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 128, OnlineCompact: &off}},
			want:    []string{"--device-add", "hdd", "--size", "128", "--online-compact", "off"},
		},
		{
			name:      "hdd with image and size rejected before argv",
			request:   &models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 128, Image: "/d/x.hdd"}},
			wantError: "exactly one of size_mb / image",
		},
		{
			name:    "cdrom full",
			request: &models.VmDeviceAddRequest{Type: "cdrom", Cdrom: &models.VmDeviceCdromAdd{Image: "/iso/tools.iso", Iface: "sata", Position: &pos, Subtype: "buslogic"}},
			want:    []string{"--device-add", "cdrom", "--image", "/iso/tools.iso", "--iface", "sata", "--position", "2", "--subtype", "buslogic"},
		},
		{
			name:      "cdrom without image rejected (E13: prlctl refuses too)",
			request:   &models.VmDeviceAddRequest{Type: "cdrom", Cdrom: &models.VmDeviceCdromAdd{}},
			wantError: "must not be empty",
		},
		{
			name:    "net host_only translates to host-only (E13)",
			request: &models.VmDeviceAddRequest{Type: "net", Net: &models.VmDeviceNetAdd{NetType: "host_only", Mac: "auto", AdapterType: "e1000"}},
			want:    []string{"--device-add", "net", "--type", "host-only", "--mac", "auto", "--adapter-type", "e1000"},
		},
		{
			name:    "net shared bare (prlctl requires --type, E9)",
			request: &models.VmDeviceAddRequest{Type: "net", Net: &models.VmDeviceNetAdd{NetType: "shared"}},
			want:    []string{"--device-add", "net", "--type", "shared"},
		},
		{
			name:    "serial output file (E13 verbatim path)",
			request: &models.VmDeviceAddRequest{Type: "serial", Serial: &models.VmDeviceSerialAdd{Output: "/tmp/qa1-serial.log"}},
			want:    []string{"--device-add", "serial", "--output", "/tmp/qa1-serial.log"},
		},
		{
			name:    "serial socket with mode",
			request: &models.VmDeviceAddRequest{Type: "serial", Serial: &models.VmDeviceSerialAdd{Socket: "/tmp/qa1-sock", SocketMode: "server"}},
			want:    []string{"--device-add", "serial", "--socket", "/tmp/qa1-sock", "--socket-mode", "server"},
		},
		{
			name:    "sound singleton no options (E13 final)",
			request: &models.VmDeviceAddRequest{Type: "sound", Sound: &models.VmDeviceSoundAdd{}},
			want:    []string{"--device-add", "sound"},
		},
		{
			name:    "sound with output and input",
			request: &models.VmDeviceAddRequest{Type: "sound", Sound: &models.VmDeviceSoundAdd{Output: "Default", Input: "Default"}},
			want:    []string{"--device-add", "sound", "--output", "Default", "--input", "Default"},
		},
		{
			name:    "usb singleton carries no name and no options (E13 final)",
			request: &models.VmDeviceAddRequest{Type: "usb"},
			want:    []string{"--device-add", "usb"},
		},
		{
			name:      "fdd not creatable (E8)",
			request:   &models.VmDeviceAddRequest{Type: "fdd"},
			wantError: "field type must be one of",
		},
		{
			name:      "parallel not creatable (E8)",
			request:   &models.VmDeviceAddRequest{Type: "parallel"},
			wantError: "field type must be one of",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BuildVmDeviceAddArgs(tc.request)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("expected error containing %q, got %v (args %v)", tc.wantError, err, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got\n %v\nwant\n %v", got, tc.want)
			}
		})
	}

	// add never emits a device name — the type word only (E1).
	args, err := BuildVmDeviceAddArgs(&models.VmDeviceAddRequest{Type: "hdd", Hdd: &models.VmDeviceHddAdd{SizeMB: 128}})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range args {
		if vmDeviceName.MatchString(a) {
			t.Fatalf("add argv must not contain a device name, got %v", args)
		}
	}
}

func TestBuildVmDeviceSetArgs(t *testing.T) {
	yes, no := true, false
	size := int64(2048)
	badSize := int64(-1)

	cases := []struct {
		name      string
		device    string
		request   *models.VmDevicePatchRequest
		want      []string
		wantError string
	}{
		{
			name:    "hdd disable (E13: undocumented but working)",
			device:  "hdd3",
			request: &models.VmDevicePatchRequest{Enabled: &no},
			want:    []string{"--device-set", "hdd3", "--disable"},
		},
		{
			name:    "hdd enable",
			device:  "hdd3",
			request: &models.VmDevicePatchRequest{Enabled: &yes},
			want:    []string{"--device-set", "hdd3", "--enable"},
		},
		{
			name:    "hdd grow",
			device:  "hdd1",
			request: &models.VmDevicePatchRequest{Hdd: &models.VmDeviceHddPatch{SizeMB: &size, NoFsResize: &yes}},
			want:    []string{"--device-set", "hdd1", "--size", "2048", "--no-fs-resize"},
		},
		{
			name:    "hdd online-compact",
			device:  "hdd1",
			request: &models.VmDevicePatchRequest{Hdd: &models.VmDeviceHddPatch{OnlineCompact: &no}},
			want:    []string{"--device-set", "hdd1", "--online-compact", "off"},
		},
		{
			name:      "hdd negative size rejected",
			device:    "hdd1",
			request:   &models.VmDevicePatchRequest{Hdd: &models.VmDeviceHddPatch{SizeMB: &badSize}},
			wantError: "size_mb must be > 0",
		},
		{
			name:    "net type + adapter, host-only translation again",
			device:  "net1",
			request: &models.VmDevicePatchRequest{Net: &models.VmDeviceNetPatch{NetType: "host_only", AdapterType: "e1000"}},
			want:    []string{"--device-set", "net1", "--type", "host-only", "--adapter-type", "e1000"},
		},
		{
			name:    "serial output update (E13 verbatim path)",
			device:  "serial0",
			request: &models.VmDevicePatchRequest{Serial: &models.VmDeviceSerialPatch{Output: "/tmp/qa1-serial2.log"}},
			want:    []string{"--device-set", "serial0", "--output", "/tmp/qa1-serial2.log"},
		},
		{
			name:    "sound output",
			device:  "sound0",
			request: &models.VmDevicePatchRequest{Sound: &models.VmDeviceSoundPatch{Output: "Default"}},
			want:    []string{"--device-set", "sound0", "--output", "Default"},
		},
		{
			name:      "name without index rejected",
			device:    "hdd",
			request:   &models.VmDevicePatchRequest{Enabled: &no},
			wantError: "invalid device name",
		},
		{
			name:      "option-like name rejected",
			device:    "--device-del",
			request:   &models.VmDevicePatchRequest{Enabled: &no},
			wantError: "invalid device name",
		},
		{
			name:      "empty patch rejected",
			device:    "hdd1",
			request:   &models.VmDevicePatchRequest{},
			wantError: "at least one field",
		},
		{
			name:    "usb name accepted with enabled only (E-check gates it in the service)",
			device:  "usb",
			request: &models.VmDevicePatchRequest{Enabled: &no},
			want:    []string{"--device-set", "usb", "--disable"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BuildVmDeviceSetArgs(tc.device, tc.request)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("expected error containing %q, got %v (args %v)", tc.wantError, err, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got\n %v\nwant\n %v", got, tc.want)
			}
			for i, a := range got {
				if i > 1 && strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") {
					t.Fatalf("value that looks like a short option at %d: %q", i, a)
				}
			}
		})
	}
}

func TestBuildVmDeviceDelArgs(t *testing.T) {
	cases := []struct {
		name      string
		device    string
		mode      string
		want      []string
		wantError string
	}{
		{name: "default is explicit detach (E3b)", device: "hdd1", mode: "", want: []string{"--device-del", "hdd1", "--detach-only"}},
		{name: "detach", device: "hdd1", mode: "detach", want: []string{"--device-del", "hdd1", "--detach-only"}},
		{name: "destroy (E5 step 5)", device: "hdd1", mode: "destroy", want: []string{"--device-del", "hdd1", "--destroy-image"}},
		{name: "destroy force (E5 force)", device: "hdd1", mode: "destroy_force", want: []string{"--device-del", "hdd1", "--destroy-image-force"}},
		{name: "net needs no image flag (E13 final)", device: "net1", mode: "", want: []string{"--device-del", "net1", "--detach-only"}},
		{name: "usb unindexed key", device: "usb", mode: "", want: []string{"--device-del", "usb", "--detach-only"}},
		{name: "unknown mode rejected", device: "hdd1", mode: "obliterate", wantError: "invalid image mode"},
		{name: "bad name rejected", device: "hddX", mode: "detach", wantError: "invalid device name"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BuildVmDeviceDelArgs(tc.device, tc.mode)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("expected error containing %q, got %v", tc.wantError, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			if got[0] != "--device-del" || got[1] != tc.device {
				t.Fatalf("name must come first after --device-del (documented order), got %v", got)
			}
		})
	}
}

func TestBuildVmDeviceConnectArgs(t *testing.T) {
	got, err := BuildVmDeviceConnectArgs("cdrom1", true)
	if err != nil || !reflect.DeepEqual(got, []string{"--device-connect", "cdrom1"}) {
		t.Fatalf("connect: got %v, %v", got, err)
	}
	got, err = BuildVmDeviceConnectArgs("cdrom1", false)
	if err != nil || !reflect.DeepEqual(got, []string{"--device-disconnect", "cdrom1"}) {
		t.Fatalf("disconnect: got %v, %v", got, err)
	}
	if _, err := BuildVmDeviceConnectArgs("nosuch0", true); err == nil {
		t.Fatalf("invalid type prefix must be rejected")
	}
	if _, err := BuildVmDeviceConnectArgs("serial", true); err == nil {
		t.Fatalf("missing index must be rejected")
	}
}
