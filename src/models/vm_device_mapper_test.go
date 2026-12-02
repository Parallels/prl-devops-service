package models

import (
	"encoding/json"
	"reflect"
	"testing"
)

// e13HardwareJSON is the Hardware section of the qa-1 VM in the E13 round of
// .ai-agents/features/vm-devices-api-v2/experiments.md: the verbatim E1 block
// (scalars, hdd0/hdd1, cdrom0, net0, sound0, usb) plus hdd2/hdd3, net1
// (type "host" — the read-back spelling) and serial0 in its post-set state.
// Written compact and key-sorted: the codec must re-emit these bytes exactly.
// com0 is an unknown key that must survive in Extras verbatim.
const e13HardwareJSON = `{
	"cpu": {"cpus": 4, "auto": "on", "VT-x": true, "hotplug": false, "accl": "high", "mode": "64", "type": "arm"},
	"memory": {"size": "9216Mb", "auto": "on", "hotplug": false},
	"video": {"adapter-type": "virtio", "size": "0Mb", "3d-acceleration": "highest", "vertical-sync": "on", "high-resolution": "off", "high-resolution-in-guest": "on", "native-scaling-in-guest": "off", "automatic-video-memory": "on"},
	"memory_quota": {"auto": "yes"},
	"hdd0": {"enabled": true, "port": "sata:0", "image": "/Users/dev/Parallels/qa-1.pvm/empty-test-vm-0.hdd", "type": "expanded", "size": "65536Mb", "online-compact": "on"},
	"hdd1": {"enabled": true, "port": "sata:2", "image": "/Users/dev/Parallels/qa-1.pvm/harddisk1.hdd", "type": "expanded", "size": "1024Mb", "online-compact": "on"},
	"hdd2": {"enabled": true, "port": "sata:3", "image": "/Users/dev/Parallels/qa-1.pvm/harddisk5.hdd", "type": "expanded", "size": "1024Mb", "online-compact": "on"},
	"hdd3": {"enabled": true, "port": "sata:4", "image": "/Users/dev/Parallels/qa-1.pvm/harddisk6.hdd", "type": "expanded", "size": "128Mb", "online-compact": "on"},
	"cdrom0": {"enabled": true, "port": "sata:1", "image": "", "state": "disconnected"},
	"net0": {"enabled": true, "type": "shared", "mac": "001C42BDD238", "card": "virtio"},
	"net1": {"enabled": true, "type": "host", "mac": "001C425B96F2", "card": "virtio"},
	"serial0": {"enabled": true, "output": "/tmp/qa1-serial2.log", "state": "disconnected"},
	"sound0": {"enabled": true, "output": "Default", "mixer": "Default"},
	"usb": {"enabled": true},
	"com0": {"enabled": true, "port": "harley-diag"}
}`

func TestHardwareCodecE13Fixture(t *testing.T) {
	var h Hardware
	if err := json.Unmarshal([]byte(e13HardwareJSON), &h); err != nil {
		t.Fatalf("fixture must decode: %v", err)
	}

	if len(h.Hdds) != 4 || len(h.CdRoms) != 1 || len(h.Nets) != 2 || len(h.Sounds) != 1 {
		t.Fatalf("typed map sizes wrong: hdds=%d cdroms=%d nets=%d sounds=%d",
			len(h.Hdds), len(h.CdRoms), len(h.Nets), len(h.Sounds))
	}
	if h.Hdds["hdd1"].Size != "1024Mb" || h.Hdds["hdd1"].Type != "expanded" {
		t.Errorf("hdd1 decoded wrong: %+v", h.Hdds["hdd1"])
	}
	if h.Nets["net1"].Type != "host" || h.Nets["net1"].Card != "virtio" {
		t.Errorf("net1 decoded wrong: %+v", h.Nets["net1"])
	}
	if !h.USB.Enabled {
		t.Errorf("usb singleton must decode enabled: %+v", h.USB)
	}

	// The point of the task: serial0 is typed, no longer Extras debris.
	if len(h.Serials) != 1 {
		t.Fatalf("serial0 must land in Serials, got %+v", h.Serials)
	}
	want := SerialPort{Enabled: true, Output: "/tmp/qa1-serial2.log", State: "disconnected"}
	if got := h.Serials["serial0"]; got != want {
		t.Errorf("serial0 decoded wrong: got %+v want %+v", got, want)
	}
	if _, leaked := h.Extras["serial0"]; leaked {
		t.Errorf("serial0 must not appear in Extras")
	}
	// Unknown keys still pass through verbatim.
	if raw, ok := h.Extras["com0"]; !ok || string(raw) != `{"enabled": true, "port": "harley-diag"}` {
		t.Errorf("unknown key must survive verbatim in Extras, got %q", string(raw))
	}

	// Re-encode byte-compatible per device key: no invented fields (an
	// untagged Socket would add `socket:""` and break prlctl parity).
	out, err := json.Marshal(h)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var original, reencoded map[string]json.RawMessage
	if err := json.Unmarshal([]byte(e13HardwareJSON), &original); err != nil {
		t.Fatalf("original parse: %v", err)
	}
	if err := json.Unmarshal(out, &reencoded); err != nil {
		t.Fatalf("reencoded parse: %v", err)
	}
	for key, wantRaw := range original {
		gotRaw, ok := reencoded[key]
		if !ok {
			t.Fatalf("key %q lost on re-encode", key)
		}
		if canonical(wantRaw) != canonical(gotRaw) {
			t.Errorf("key %q re-encoded changed:\n got %s\nwant %s", key, canonical(gotRaw), canonical(wantRaw))
		}
	}
}

func canonical(raw json.RawMessage) string {
	var v interface{}
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(out)
}

func TestHardwareToVmDevicesFixture(t *testing.T) {
	var h Hardware
	if err := json.Unmarshal([]byte(e13HardwareJSON), &h); err != nil {
		t.Fatalf("fixture must decode: %v", err)
	}

	devices := HardwareToVmDevices(h)

	on := true
	want := []VmDevice{
		{Name: "hdd0", Type: "hdd", Enabled: true, Port: "sata:0", Image: "/Users/dev/Parallels/qa-1.pvm/empty-test-vm-0.hdd", DiskType: "expand", SizeMB: 65536, OnlineCompact: &on},
		{Name: "hdd1", Type: "hdd", Enabled: true, Port: "sata:2", Image: "/Users/dev/Parallels/qa-1.pvm/harddisk1.hdd", DiskType: "expand", SizeMB: 1024, OnlineCompact: &on},
		{Name: "hdd2", Type: "hdd", Enabled: true, Port: "sata:3", Image: "/Users/dev/Parallels/qa-1.pvm/harddisk5.hdd", DiskType: "expand", SizeMB: 1024, OnlineCompact: &on},
		{Name: "hdd3", Type: "hdd", Enabled: true, Port: "sata:4", Image: "/Users/dev/Parallels/qa-1.pvm/harddisk6.hdd", DiskType: "expand", SizeMB: 128, OnlineCompact: &on},
		{Name: "cdrom0", Type: "cdrom", Enabled: true, Port: "sata:1", Image: "", State: "disconnected"},
		{Name: "net0", Type: "net", Enabled: true, NetType: "shared", Mac: "001C42BDD238", AdapterType: "virtio"},
		{Name: "net1", Type: "net", Enabled: true, NetType: "host_only", Mac: "001C425B96F2", AdapterType: "virtio"},
		{Name: "serial0", Type: "serial", Enabled: true, Output: "/tmp/qa1-serial2.log", State: "disconnected"},
		{Name: "sound0", Type: "sound", Enabled: true, Output: "Default"},
		{Name: "usb", Type: "usb", Enabled: true},
	}
	if !reflect.DeepEqual(devices, want) {
		for i := range devices {
			if i >= len(want) || devices[i] != want[i] {
				t.Fatalf("device %d:\n got %+v\nwant %+v", i, devices[i], want[i])
			}
		}
		t.Fatalf("list length %d, want %d", len(devices), len(want))
	}
}

func TestHardwareToVmDeviceByName(t *testing.T) {
	var h Hardware
	if err := json.Unmarshal([]byte(e13HardwareJSON), &h); err != nil {
		t.Fatalf("fixture must decode: %v", err)
	}

	device, ok := HardwareToVmDevice(h, "serial0")
	if !ok || device.Type != "serial" || device.Output != "/tmp/qa1-serial2.log" {
		t.Fatalf("serial0 lookup wrong: %+v ok=%v", device, ok)
	}
	if _, ok := HardwareToVmDevice(h, "hdd9"); ok {
		t.Errorf("hdd9 does not exist in the fixture")
	}
	if _, ok := HardwareToVmDevice(h, "com0"); ok {
		t.Errorf("unknown Extras keys are not devices")
	}
}

func TestVmDeviceEnumMapperBothDirections(t *testing.T) {
	cases := []struct {
		name     string
		toArg    func(string) string
		fromRead func(string) string
		request  string
		arg      string
		readBack string
	}{
		{name: "net host_only", toArg: VmNetTypeToArg, fromRead: VmNetTypeFromRead, request: "host_only", arg: "host-only", readBack: "host"},
		{name: "net shared", toArg: VmNetTypeToArg, fromRead: VmNetTypeFromRead, request: "shared", arg: "shared", readBack: "shared"},
		{name: "net bridged unverified passthrough", toArg: VmNetTypeToArg, fromRead: VmNetTypeFromRead, request: "bridged", arg: "bridged", readBack: "bridged"},
		{name: "hdd expand", toArg: VmDiskTypeToArg, fromRead: VmDiskTypeFromRead, request: "expand", arg: "expand", readBack: "expanded"},
		{name: "hdd plain", toArg: VmDiskTypeToArg, fromRead: VmDiskTypeFromRead, request: "plain", arg: "plain", readBack: "plain"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.toArg(tc.request); got != tc.arg {
				t.Errorf("request %q -> arg %q, want %q", tc.request, got, tc.arg)
			}
			if got := tc.fromRead(tc.readBack); got != tc.request {
				t.Errorf("read-back %q -> request %q, want %q", tc.readBack, got, tc.request)
			}
		})
	}

	// An unseen read-back spelling must pass through, never error a listing.
	if got := VmNetTypeFromRead("some_future_type"); got != "some_future_type" {
		t.Errorf("unknown net read-back must pass through, got %q", got)
	}
	if got := VmDiskTypeFromRead("some_future_type"); got != "some_future_type" {
		t.Errorf("unknown disk type must pass through, got %q", got)
	}
}

func TestVmDeviceOnOffAndSize(t *testing.T) {
	if v, ok := VmOnOffToBool("on"); !ok || !v {
		t.Errorf(`"on" must be true`)
	}
	if v, ok := VmOnOffToBool("off"); !ok || v {
		t.Errorf(`"off" must be false`)
	}
	if _, ok := VmOnOffToBool("maybe"); ok {
		t.Errorf("unknown value must not decode")
	}
	if VmBoolToOnOff(true) != "on" || VmBoolToOnOff(false) != "off" {
		t.Errorf("bool rendering wrong")
	}

	sizeCases := []struct {
		in     string
		want   int64
		wantOK bool
	}{
		{"1024Mb", 1024, true},
		{"65536Mb", 65536, true},
		{"128Mb", 128, true},
		{"40Gb", 40960, true},
		{"", 0, false},
		{"abc", 0, false},
	}
	for _, tc := range sizeCases {
		got, ok := VmDeviceSizeFromRead(tc.in)
		if ok != tc.wantOK || (ok && got != tc.want) {
			t.Errorf("size %q: got (%d,%v) want (%d,%v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestDeviceIndexNumericOrder(t *testing.T) {
	if deviceIndex("hdd2") >= deviceIndex("hdd10") {
		t.Errorf("hdd2 must sort before hdd10")
	}
	if deviceIndex("usb") != -1 {
		t.Errorf("unindexed key must sort by name fallback")
	}
}
