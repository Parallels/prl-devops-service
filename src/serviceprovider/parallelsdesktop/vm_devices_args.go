package parallelsdesktop

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/Parallels/prl-devops-service/errors"
	"github.com/Parallels/prl-devops-service/models"
)

// Everything that speaks prlctl's device CLI for the v2 API is built or parsed
// in this file and vm_devices_parse.go, so wording drift is a one-file fix.
// Builders return the argv **after** `set <vmId>`; the caller adds `set`, the
// id and AsUser. Rules (card 04): every value is exactly one argv element,
// never joined, never through a shell; `add` carries the type word, never a
// name (E1); request spellings are translated here via the models mapper.

// vmDeviceName matches the device keys a mutation can address. `usb` is the
// one key without an index (E13).
var vmDeviceName = regexp.MustCompile(`^(hdd|cdrom|net|serial|sound|fdd)[0-9]+$|^usb$`)

// vmDeviceArgValue is defence in depth behind models.Validate: a value that
// starts with '-' or carries a NUL would turn into an injected prlctl option.
func vmDeviceArgValue(field, value string) error {
	if strings.HasPrefix(value, "-") || strings.ContainsRune(value, 0) {
		return errors.NewWithCodef(400, "value of %s is not accepted", field)
	}
	return nil
}

// vmDeviceAppendOption appends `--option value` as exactly two argv elements
// after checking the value cannot masquerade as an option.
func vmDeviceAppendOption(args *[]string, option, field, value string) error {
	if err := vmDeviceArgValue(field, value); err != nil {
		return err
	}
	*args = append(*args, option, value)
	return nil
}

// BuildVmDeviceAddArgs implements `--device-add <type> …` for the six v2
// types (fdd and parallel are rejected in models; E8 shows prlctl rejects
// them too). The option order mirrors the prlctl help text.
func BuildVmDeviceAddArgs(req *models.VmDeviceAddRequest) ([]string, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}

	args := []string{"--device-add", req.Type}

	switch req.Type {
	case models.VmDeviceTypeHdd:
		a := req.Hdd
		if a.SizeMB > 0 {
			args = append(args, "--size", strconv.FormatInt(a.SizeMB, 10))
			if a.DiskType != "" {
				args = append(args, "--type", models.VmDiskTypeToArg(a.DiskType))
			}
			if a.Split {
				args = append(args, "--split")
			}
		} else {
			if err := vmDeviceArgValue("image", a.Image); err != nil {
				return nil, err
			}
			args = append(args, "--image", a.Image)
		}
		if a.Iface != "" {
			if err := vmDeviceArgValue("iface", a.Iface); err != nil {
				return nil, err
			}
			args = append(args, "--iface", a.Iface)
		}
		if a.Position != nil {
			args = append(args, "--position", strconv.Itoa(*a.Position))
		}
		if a.Subtype != "" {
			if err := vmDeviceArgValue("subtype", a.Subtype); err != nil {
				return nil, err
			}
			args = append(args, "--subtype", a.Subtype)
		}
		if a.OnlineCompact != nil {
			args = append(args, "--online-compact", models.VmBoolToOnOff(*a.OnlineCompact))
		}
		if a.AllocPolicy != "" {
			if err := vmDeviceArgValue("alloc_policy", a.AllocPolicy); err != nil {
				return nil, err
			}
			args = append(args, "--alloc-policy", a.AllocPolicy)
		}
	case models.VmDeviceTypeCdrom:
		a := req.Cdrom
		if err := vmDeviceArgValue("image", a.Image); err != nil {
			return nil, err
		}
		args = append(args, "--image", a.Image)
		if a.Iface != "" {
			if err := vmDeviceArgValue("iface", a.Iface); err != nil {
				return nil, err
			}
			args = append(args, "--iface", a.Iface)
		}
		if a.Position != nil {
			args = append(args, "--position", strconv.Itoa(*a.Position))
		}
		if a.Subtype != "" {
			if err := vmDeviceArgValue("subtype", a.Subtype); err != nil {
				return nil, err
			}
			args = append(args, "--subtype", a.Subtype)
		}
	case models.VmDeviceTypeNet:
		a := req.Net
		args = append(args, "--type", models.VmNetTypeToArg(a.NetType))
		if a.Iface != "" {
			if err := vmDeviceArgValue("iface", a.Iface); err != nil {
				return nil, err
			}
			args = append(args, "--iface", a.Iface)
		}
		if a.Mac != "" {
			if err := vmDeviceArgValue("mac", a.Mac); err != nil {
				return nil, err
			}
			args = append(args, "--mac", a.Mac)
		}
		if a.AdapterType != "" {
			if err := vmDeviceArgValue("adapter_type", a.AdapterType); err != nil {
				return nil, err
			}
			args = append(args, "--adapter-type", a.AdapterType)
		}
	case models.VmDeviceTypeSerial:
		a := req.Serial
		if a.Output != "" {
			if err := vmDeviceArgValue("output", a.Output); err != nil {
				return nil, err
			}
			args = append(args, "--output", a.Output)
		} else {
			if err := vmDeviceArgValue("socket", a.Socket); err != nil {
				return nil, err
			}
			args = append(args, "--socket", a.Socket)
			if a.SocketMode != "" {
				if err := vmDeviceArgValue("socket_mode", a.SocketMode); err != nil {
					return nil, err
				}
				args = append(args, "--socket-mode", a.SocketMode)
			}
		}
	case models.VmDeviceTypeSound:
		a := req.Sound
		if a.Output != "" {
			if err := vmDeviceArgValue("output", a.Output); err != nil {
				return nil, err
			}
			args = append(args, "--output", a.Output)
		}
		if a.Input != "" {
			if err := vmDeviceArgValue("input", a.Input); err != nil {
				return nil, err
			}
			args = append(args, "--input", a.Input)
		}
	case models.VmDeviceTypeUsb:
		// Singleton, no options (E13).
	}

	return args, nil
}

// BuildVmDeviceSetArgs implements `--device-set <name> …` including the
// undocumented but working --enable/--disable (E13). The caller has already
// matched the sub-object against the name's type; the shrink guard (G6) lives
// in the service.
func BuildVmDeviceSetArgs(name string, req *models.VmDevicePatchRequest) ([]string, error) {
	if !vmDeviceName.MatchString(name) {
		return nil, errors.NewWithCodef(400, "invalid device name %s", name)
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}

	args := []string{"--device-set", name}
	if req.Enabled != nil {
		if *req.Enabled {
			args = append(args, "--enable")
		} else {
			args = append(args, "--disable")
		}
	}

	if req.Hdd != nil {
		if req.Hdd.SizeMB != nil {
			args = append(args, "--size", strconv.FormatInt(*req.Hdd.SizeMB, 10))
			if req.Hdd.NoFsResize != nil && *req.Hdd.NoFsResize {
				args = append(args, "--no-fs-resize")
			}
		}
		if req.Hdd.OnlineCompact != nil {
			args = append(args, "--online-compact", models.VmBoolToOnOff(*req.Hdd.OnlineCompact))
		}
	}
	if req.Net != nil {
		if req.Net.NetType != "" {
			args = append(args, "--type", models.VmNetTypeToArg(req.Net.NetType))
		}
		if req.Net.Iface != "" {
			if err := vmDeviceAppendOption(&args, "--iface", "iface", req.Net.Iface); err != nil {
				return nil, err
			}
		}
		if req.Net.Mac != "" {
			if err := vmDeviceAppendOption(&args, "--mac", "mac", req.Net.Mac); err != nil {
				return nil, err
			}
		}
		if req.Net.AdapterType != "" {
			if err := vmDeviceAppendOption(&args, "--adapter-type", "adapter_type", req.Net.AdapterType); err != nil {
				return nil, err
			}
		}
	}
	if req.Serial != nil {
		if req.Serial.Output != "" {
			if err := vmDeviceAppendOption(&args, "--output", "output", req.Serial.Output); err != nil {
				return nil, err
			}
		} else {
			if err := vmDeviceAppendOption(&args, "--socket", "socket", req.Serial.Socket); err != nil {
				return nil, err
			}
			if req.Serial.SocketMode != "" {
				if err := vmDeviceAppendOption(&args, "--socket-mode", "socket_mode", req.Serial.SocketMode); err != nil {
					return nil, err
				}
			}
		}
	}
	if req.Sound != nil {
		if req.Sound.Output != "" {
			if err := vmDeviceAppendOption(&args, "--output", "output", req.Sound.Output); err != nil {
				return nil, err
			}
		}
		if req.Sound.Input != "" {
			if err := vmDeviceAppendOption(&args, "--input", "input", req.Sound.Input); err != nil {
				return nil, err
			}
		}
	}

	return args, nil
}

// BuildVmDeviceDelArgs implements `--device-del <name> [image flag]`. The
// documented order is name first, then the flag (E3b: both orders accepted;
// we keep the documented one). Empty mode is the default detach and is sent
// explicitly as --detach-only.
func BuildVmDeviceDelArgs(name, imageMode string) ([]string, error) {
	if !vmDeviceName.MatchString(name) {
		return nil, errors.NewWithCodef(400, "invalid device name %s", name)
	}

	args := []string{"--device-del", name}
	switch imageMode {
	case "", models.VmDeviceRemoveImageDetach:
		args = append(args, "--detach-only")
	case models.VmDeviceRemoveImageDestroy:
		args = append(args, "--destroy-image")
	case models.VmDeviceRemoveImageDestroyForce:
		args = append(args, "--destroy-image-force")
	default:
		return nil, errors.NewWithCodef(400, "invalid image mode %s", imageMode)
	}

	return args, nil
}

// BuildVmDeviceConnectArgs implements connect/disconnect. No options are
// accepted: the name is the whole request (E12).
func BuildVmDeviceConnectArgs(name string, connect bool) ([]string, error) {
	if !vmDeviceName.MatchString(name) {
		return nil, errors.NewWithCodef(400, "invalid device name %s", name)
	}
	if connect {
		return []string{"--device-connect", name}, nil
	}
	return []string{"--device-disconnect", name}, nil
}
