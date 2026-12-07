package models

import (
	"sort"
	"strconv"
	"strings"

	"github.com/Parallels/prl-devops-service/helpers"
)

// The single place where request spellings, prlctl arguments and prlctl
// read-back values are reconciled (F11, measured on prlctl 27 in
// .ai-agents/features/vm-devices-api-v2/experiments.md):
//
//	request value   prlctl argument   Hardware read-back
//	host_only       --type host-only  type: "host"
//	shared/bridged  --type shared/…   same (bridged read-back unverified, E-check card 09)
//	expand          --type expand     type: "expanded"
//	plain           --type plain      type: "plain" (E10)
//	adapter_type    --adapter-type    field `card`
//	online_compact  --online-compact  "on"/"off"
//	size_mb         --size <MB>       size: "1024Mb"

// VmNetTypeToArg maps a request net_type to the prlctl --type value.
func VmNetTypeToArg(netType string) string {
	if netType == "host_only" {
		return "host-only"
	}
	return netType
}

// VmNetTypeFromRead maps a Hardware `type` read-back to the request spelling.
// Unseen values pass through unchanged (never fail a listing on a spelling
// this build has not observed, e.g. a future `bridged`).
func VmNetTypeFromRead(value string) string {
	switch value {
	case "host":
		return "host_only"
	default:
		return value
	}
}

// VmDiskTypeToArg maps a request disk_type to the prlctl --type value.
func VmDiskTypeToArg(diskType string) string {
	return diskType
}

// VmDiskTypeFromRead maps a Hardware `type` read-back for hdd to the request
// spelling ("expanded" → expand, E1). Unknown values pass through.
func VmDiskTypeFromRead(value string) string {
	switch value {
	case "expanded":
		return "expand"
	default:
		return value
	}
}

// VmOnOffToBool converts prlctl's on/off strings; ok is false for anything
// else, so callers can leave the field unset rather than guess.
func VmOnOffToBool(value string) (bool, bool) {
	switch strings.ToLower(value) {
	case "on", "yes", "true":
		return true, true
	case "off", "no", "false":
		return false, true
	default:
		return false, false
	}
}

// VmBoolToOnOff renders a bool as the prlctl option value.
func VmBoolToOnOff(value bool) string {
	if value {
		return "on"
	}
	return "off"
}

// VmDeviceSizeFromRead parses a Hardware size string ("1024Mb", "65536Mb")
// into whole megabytes. ok is false for empty or unparsable values.
func VmDeviceSizeFromRead(size string) (int64, bool) {
	if size == "" {
		return 0, false
	}
	bytes, err := helpers.GetSizeByteFromString(size)
	if err != nil || bytes < 0 {
		return 0, false
	}
	mb := helpers.ConvertByteToMegabyte(bytes)
	return int64(mb), true
}

// vmDeviceTypeOrder is the deterministic listing order (card 03): stable for
// clients and tests. fdd stays readable (v1 parity) though v2 cannot create
// one (E8).
var vmDeviceTypeOrder = []string{"hdd", "cdrom", "net", "serial", "fdd", "sound", "usb"}

// HardwareToVmDevices normalises a VM's Hardware into the flat device list:
// deterministic order (type order above, numeric index within a type), usb as
// the singleton it is in Hardware.
func HardwareToVmDevices(h Hardware) []VmDevice {
	devices := make([]VmDevice, 0, 8)
	for _, deviceType := range vmDeviceTypeOrder {
		devices = append(devices, hardwareDevicesOfType(h, deviceType)...)
	}
	return devices
}

// HardwareToVmDevice finds one device by name (GET /devices/{name}); ok is
// false when no device carries that key.
func HardwareToVmDevice(h Hardware, name string) (VmDevice, bool) {
	for _, device := range HardwareToVmDevices(h) {
		if device.Name == name {
			return device, true
		}
	}
	return VmDevice{}, false
}

func hardwareDevicesOfType(h Hardware, deviceType string) []VmDevice {
	switch deviceType {
	case VmDeviceTypeHdd:
		return mapDevices(h.Hdds, func(name string, d Hdd) VmDevice {
			device := VmDevice{Name: name, Type: VmDeviceTypeHdd, Enabled: d.Enabled,
				Port: d.Port, Image: d.Image, DiskType: VmDiskTypeFromRead(d.Type), State: d.State}
			if size, ok := VmDeviceSizeFromRead(d.Size); ok {
				device.SizeMB = size
			}
			if on, ok := VmOnOffToBool(d.OnlineCompact); ok {
				device.OnlineCompact = &on
			}
			return device
		})
	case VmDeviceTypeCdrom:
		return mapDevices(h.CdRoms, func(name string, d Cdrom) VmDevice {
			return VmDevice{Name: name, Type: VmDeviceTypeCdrom, Enabled: d.Enabled,
				Port: d.Port, Image: d.Image, State: d.State}
		})
	case VmDeviceTypeNet:
		return mapDevices(h.Nets, func(name string, d Net) VmDevice {
			return VmDevice{Name: name, Type: VmDeviceTypeNet, Enabled: d.Enabled,
				NetType: VmNetTypeFromRead(d.Type), Mac: d.MAC, AdapterType: d.Card}
		})
	case VmDeviceTypeSerial:
		return mapDevices(h.Serials, func(name string, d SerialPort) VmDevice {
			return VmDevice{Name: name, Type: VmDeviceTypeSerial, Enabled: d.Enabled,
				Output: d.Output, Socket: d.Socket, SocketMode: d.SocketMode, State: d.State}
		})
	case "fdd":
		return mapDevices(h.Fdds, func(name string, d Fdd) VmDevice {
			return VmDevice{Name: name, Type: "fdd", Enabled: d.Enabled,
				Port: d.Port, Image: d.Image, State: d.State}
		})
	case VmDeviceTypeSound:
		return mapDevices(h.Sounds, func(name string, d Sound) VmDevice {
			return VmDevice{Name: name, Type: VmDeviceTypeSound, Enabled: d.Enabled, Output: d.Output}
		})
	case VmDeviceTypeUsb:
		// Singleton: prlctl always reports the usb block (E1).
		return []VmDevice{{Name: VmDeviceTypeUsb, Type: VmDeviceTypeUsb, Enabled: h.USB.Enabled}}
	}
	return nil
}

// mapDevices emits one typed device map sorted by numeric index (hdd2 before
// hdd10), falling back to the name for keys without a trailing index.
func mapDevices[T any](m map[string]T, build func(name string, d T) VmDevice) []VmDevice {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := deviceIndex(names[i]), deviceIndex(names[j])
		if a != b {
			return a < b
		}
		return names[i] < names[j]
	})

	devices := make([]VmDevice, 0, len(names))
	for _, name := range names {
		devices = append(devices, build(name, m[name]))
	}
	return devices
}

func deviceIndex(name string) int {
	digits := strings.TrimLeft(name, "abcdefghijklmnopqrstuvwxyz")
	if digits == "" {
		return -1
	}
	index, err := strconv.Atoi(digits)
	if err != nil {
		return -1
	}
	return index
}
