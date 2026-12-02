package models

import (
	"strings"
	"testing"
)

func intPtr(v int) *int     { return &v }
func boolPtr(v bool) *bool  { return &v }
func i64Ptr(v int64) *int64 { return &v }

func TestVmDeviceAddRequestValidate(t *testing.T) {
	cases := []struct {
		name      string
		request   *VmDeviceAddRequest
		wantError string
	}{
		// hdd: exactly one of size_mb / image (F9)
		{name: "hdd size", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 128}}},
		{name: "hdd size full", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 1024, DiskType: "expand", Split: true, Iface: "sata", Position: intPtr(2), Subtype: "lsi-sas", OnlineCompact: boolPtr(true), AllocPolicy: "sparse"}}},
		{name: "hdd image", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{Image: "/vm/disks/disk.hdd"}}},
		{name: "hdd size and image together", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 128, Image: "/vm/disks/disk.hdd"}}, wantError: "exactly one of size_mb / image"},
		{name: "hdd neither", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{}}, wantError: "exactly one of size_mb / image"},
		{name: "hdd image plus disk_type forbidden (E4)", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{Image: "/vm/disks/disk.hdd", DiskType: "expand"}}, wantError: "not allowed with image"},
		{name: "hdd image plus split forbidden", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{Image: "/vm/disks/disk.hdd", Split: true}}, wantError: "not allowed with image"},
		{name: "hdd image plus alloc_policy forbidden", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{Image: "/vm/disks/disk.hdd", AllocPolicy: "prealloc"}}, wantError: "not allowed with image"},
		{name: "hdd zero size", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 0}}, wantError: "exactly one of size_mb / image"},
		{name: "hdd bad disk_type", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 128, DiskType: "thick"}}, wantError: "disk_type"},
		{name: "hdd bad iface", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 128, Iface: "nvme-x"}}, wantError: "iface"},
		{name: "hdd nvme iface allowed", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 128, Iface: "nvme"}}},
		{name: "hdd bad subtype", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 128, Subtype: "megasas"}}, wantError: "subtype"},
		{name: "hdd bad alloc_policy", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 128, AllocPolicy: "lazy"}}, wantError: "alloc_policy"},
		{name: "hdd negative position", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 128, Position: intPtr(-1)}}, wantError: "position"},
		{name: "hdd relative image", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{Image: "disks/disk.hdd"}}, wantError: "absolute path"},
		{name: "hdd missing object", request: &VmDeviceAddRequest{Type: "hdd"}, wantError: "required"},

		// cdrom
		{name: "cdrom image", request: &VmDeviceAddRequest{Type: "cdrom", Cdrom: &VmDeviceCdromAdd{Image: "/iso/tools.iso", Iface: "sata", Position: intPtr(5)}}},
		{name: "cdrom without image", request: &VmDeviceAddRequest{Type: "cdrom", Cdrom: &VmDeviceCdromAdd{}}, wantError: "must not be empty"},
		{name: "cdrom nvme iface rejected", request: &VmDeviceAddRequest{Type: "cdrom", Cdrom: &VmDeviceCdromAdd{Image: "/iso/tools.iso", Iface: "nvme"}}, wantError: "iface"},

		// net
		{name: "net shared", request: &VmDeviceAddRequest{Type: "net", Net: &VmDeviceNetAdd{NetType: "shared"}}},
		{name: "net host_only full", request: &VmDeviceAddRequest{Type: "net", Net: &VmDeviceNetAdd{NetType: "host_only", Mac: "auto", AdapterType: "e1000"}}},
		{name: "net missing type", request: &VmDeviceAddRequest{Type: "net", Net: &VmDeviceNetAdd{}}, wantError: "net_type is required"},
		{name: "net bad type", request: &VmDeviceAddRequest{Type: "net", Net: &VmDeviceNetAdd{NetType: "private"}}, wantError: "net_type"},
		{name: "net mac auto", request: &VmDeviceAddRequest{Type: "net", Net: &VmDeviceNetAdd{NetType: "bridged", Mac: "auto"}}},
		{name: "net mac dotted", request: &VmDeviceAddRequest{Type: "net", Net: &VmDeviceNetAdd{NetType: "bridged", Mac: "00:1C:42:AA:BB:CC"}}},
		{name: "net mac bare", request: &VmDeviceAddRequest{Type: "net", Net: &VmDeviceNetAdd{NetType: "bridged", Mac: "001C42BDD238"}}},
		{name: "net mac garbage", request: &VmDeviceAddRequest{Type: "net", Net: &VmDeviceNetAdd{NetType: "bridged", Mac: "zz:zz"}}, wantError: "mac"},
		{name: "net bad adapter", request: &VmDeviceAddRequest{Type: "net", Net: &VmDeviceNetAdd{NetType: "shared", AdapterType: "wi-fi"}}, wantError: "adapter_type"},

		// serial: exactly one of output / socket
		{name: "serial output", request: &VmDeviceAddRequest{Type: "serial", Serial: &VmDeviceSerialAdd{Output: "/tmp/qa1-serial.log"}}},
		{name: "serial socket server", request: &VmDeviceAddRequest{Type: "serial", Serial: &VmDeviceSerialAdd{Socket: "/tmp/sock", SocketMode: "server"}}},
		{name: "serial socket no mode", request: &VmDeviceAddRequest{Type: "serial", Serial: &VmDeviceSerialAdd{Socket: "/tmp/sock"}}},
		{name: "serial both", request: &VmDeviceAddRequest{Type: "serial", Serial: &VmDeviceSerialAdd{Output: "/tmp/a", Socket: "/tmp/s"}}, wantError: "exactly one of output / socket"},
		{name: "serial neither", request: &VmDeviceAddRequest{Type: "serial", Serial: &VmDeviceSerialAdd{}}, wantError: "exactly one of output / socket"},
		{name: "serial mode without socket", request: &VmDeviceAddRequest{Type: "serial", Serial: &VmDeviceSerialAdd{Output: "/tmp/a", SocketMode: "client"}}, wantError: "only allowed with socket"},
		{name: "serial bad mode", request: &VmDeviceAddRequest{Type: "serial", Serial: &VmDeviceSerialAdd{Socket: "/tmp/s", SocketMode: "peer"}}, wantError: "socket_mode"},
		{name: "serial relative output", request: &VmDeviceAddRequest{Type: "serial", Serial: &VmDeviceSerialAdd{Output: "tmp/a"}}, wantError: "absolute path"},

		// sound / usb
		{name: "sound empty object", request: &VmDeviceAddRequest{Type: "sound", Sound: &VmDeviceSoundAdd{}}},
		{name: "sound output input", request: &VmDeviceAddRequest{Type: "sound", Sound: &VmDeviceSoundAdd{Output: "Default", Input: "Default"}}},
		{name: "sound flag-smuggling output", request: &VmDeviceAddRequest{Type: "sound", Sound: &VmDeviceSoundAdd{Output: "--device-del"}}, wantError: "must not start with '-'"},
		{name: "sound newline output", request: &VmDeviceAddRequest{Type: "sound", Sound: &VmDeviceSoundAdd{Output: "a\nb"}}, wantError: "control characters"},
		{name: "usb singleton no object", request: &VmDeviceAddRequest{Type: "usb"}},
		{name: "usb with object rejected", request: &VmDeviceAddRequest{Type: "usb", Hdd: &VmDeviceHddAdd{SizeMB: 1}}, wantError: "only the usb object"},

		// discriminator
		{name: "unknown type", request: &VmDeviceAddRequest{Type: "fdd", Hdd: &VmDeviceHddAdd{SizeMB: 1}}, wantError: "field type must be one of"},
		{name: "empty type", request: &VmDeviceAddRequest{}, wantError: "field type must be one of"},
		{name: "wrong object for type", request: &VmDeviceAddRequest{Type: "hdd", Cdrom: &VmDeviceCdromAdd{Image: "/iso/x.iso"}}, wantError: "field hdd is required"},
		{name: "extra object for type", request: &VmDeviceAddRequest{Type: "hdd", Hdd: &VmDeviceHddAdd{SizeMB: 1}, Net: &VmDeviceNetAdd{NetType: "shared"}}, wantError: "only the hdd object"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.request.Validate()
			checkValidate(t, err, tc.wantError)
		})
	}
}

func TestVmDevicePatchRequestValidate(t *testing.T) {
	cases := []struct {
		name      string
		request   *VmDevicePatchRequest
		wantError string
	}{
		{name: "enabled true", request: &VmDevicePatchRequest{Enabled: boolPtr(true)}},
		{name: "enabled false", request: &VmDevicePatchRequest{Enabled: boolPtr(false)}},
		{name: "hdd grow", request: &VmDevicePatchRequest{Hdd: &VmDeviceHddPatch{SizeMB: i64Ptr(2048)}}},
		{name: "hdd zero size", request: &VmDevicePatchRequest{Hdd: &VmDeviceHddPatch{SizeMB: i64Ptr(0)}}, wantError: "size_mb must be > 0"},
		{name: "hdd negative size", request: &VmDevicePatchRequest{Hdd: &VmDeviceHddPatch{SizeMB: i64Ptr(-64)}}, wantError: "size_mb must be > 0"},
		{name: "hdd online_compact only", request: &VmDevicePatchRequest{Hdd: &VmDeviceHddPatch{OnlineCompact: boolPtr(false)}}},
		{name: "hdd empty object", request: &VmDevicePatchRequest{Hdd: &VmDeviceHddPatch{}}, wantError: "hdd patch is empty"},
		{name: "net mac only", request: &VmDevicePatchRequest{Net: &VmDeviceNetPatch{Mac: "auto"}}},
		{name: "net empty", request: &VmDevicePatchRequest{Net: &VmDeviceNetPatch{}}, wantError: "net patch is empty"},
		{name: "net bad type", request: &VmDevicePatchRequest{Net: &VmDeviceNetPatch{NetType: "private"}}, wantError: "net_type"},
		{name: "serial output", request: &VmDevicePatchRequest{Serial: &VmDeviceSerialPatch{Output: "/tmp/serial.log"}}},
		{name: "serial both", request: &VmDevicePatchRequest{Serial: &VmDeviceSerialPatch{Output: "/tmp/a", Socket: "/tmp/s"}}, wantError: "exactly one of output / socket"},
		{name: "serial empty", request: &VmDevicePatchRequest{Serial: &VmDeviceSerialPatch{}}, wantError: "requires output or socket"},
		{name: "sound output", request: &VmDevicePatchRequest{Sound: &VmDeviceSoundPatch{Output: "Default"}}},
		{name: "sound empty", request: &VmDevicePatchRequest{Sound: &VmDeviceSoundPatch{}}, wantError: "sound patch is empty"},
		{name: "enabled plus hdd", request: &VmDevicePatchRequest{Enabled: boolPtr(true), Hdd: &VmDeviceHddPatch{SizeMB: i64Ptr(512)}}},
		{name: "empty body", request: &VmDevicePatchRequest{}, wantError: "at least one field"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.request.Validate()
			checkValidate(t, err, tc.wantError)
		})
	}
}

func TestVmDeviceRemoveQueryValidate(t *testing.T) {
	cases := []struct {
		name      string
		query     *VmDeviceRemoveQuery
		wantError string
	}{
		{name: "empty defaults to detach", query: &VmDeviceRemoveQuery{}},
		{name: "detach", query: &VmDeviceRemoveQuery{Image: "detach"}},
		{name: "destroy", query: &VmDeviceRemoveQuery{Image: "destroy"}},
		{name: "destroy_force with confirm", query: &VmDeviceRemoveQuery{Image: "destroy_force", Confirm: "hdd1"}},
		{name: "destroy_force without confirm", query: &VmDeviceRemoveQuery{Image: "destroy_force"}, wantError: "requires confirm"},
		{name: "confirm without destroy_force", query: &VmDeviceRemoveQuery{Image: "detach", Confirm: "hdd1"}, wantError: "only meaningful with image=destroy_force"},
		{name: "unknown image mode", query: &VmDeviceRemoveQuery{Image: "wipe"}, wantError: "image"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.query.Validate()
			checkValidate(t, err, tc.wantError)
		})
	}
}

func checkValidate(t *testing.T, err error, wantError string) {
	t.Helper()
	if wantError == "" {
		if err != nil {
			t.Fatalf("expected pass, got %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", wantError)
	}
	if !strings.Contains(err.Error(), wantError) {
		t.Fatalf("expected error containing %q, got %q", wantError, err.Error())
	}
	if coder, ok := err.(interface{ Code() int }); ok && coder.Code() != 400 {
		t.Fatalf("validation failures must be 400, got %d", coder.Code())
	}
}
