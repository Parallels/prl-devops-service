package models

import (
	"regexp"
	"strings"

	"github.com/Parallels/prl-devops-service/errors"
)

// v2 devices API DTOs (plan §3). Request bodies use request spellings
// (`host_only`, `adapter_type`, `expand`); responses carry the same spellings,
// mapped from prlctl's read-back values by vm_device_mapper.go (F11).

// Device types creatable through POST /v2/machines/{id}/devices. `fdd` and
// `parallel` are readable but not creatable (E8), and are absent here.
const (
	VmDeviceTypeHdd    = "hdd"
	VmDeviceTypeCdrom  = "cdrom"
	VmDeviceTypeNet    = "net"
	VmDeviceTypeSerial = "serial"
	VmDeviceTypeSound  = "sound"
	VmDeviceTypeUsb    = "usb"
)

// Error slugs for the v2 devices API (plan §3.5). The shared error DTO has no
// string-code field, so the slug travels in Stack[0].Error (see
// controllers.ReturnApiError usage in the v2 controllers); these constants are
// the canonical spelling shared by the service classifier and the handlers.
const (
	DeviceSlugInvalidRequest  = "invalid_request"
	DeviceSlugPrlctlFailed    = "prlctl_failed"
	DeviceSlugRestartRequired = "restart_required"
	DeviceSlugVmRunning       = "vm_running"
	DeviceSlugSnapshotInUse   = "snapshot_in_use"
	DeviceSlugImageInUse      = "image_in_use"
	DeviceSlugAlreadyExists   = "already_exists"
	DeviceSlugNotFound        = "not_found"
	DeviceSlugInvalidImage    = "invalid_image"
)

var vmDeviceMacPattern = regexp.MustCompile(`^([0-9A-Fa-f]{2}[:-]?){5}[0-9A-Fa-f]{2}$`)

// ---- responses ----

// VmDevice is one normalised device in the v2 list/get response, using
// request spellings. Every field except name/type/enabled is type-specific
// and omitted when not applicable.
type VmDevice struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	Enabled       bool   `json:"enabled"`
	Port          string `json:"port,omitempty"`           // hdd, cdrom, fdd
	Image         string `json:"image,omitempty"`          // hdd, cdrom, fdd
	DiskType      string `json:"disk_type,omitempty"`      // hdd: expand|plain
	SizeMB        int64  `json:"size_mb,omitempty"`        // hdd
	OnlineCompact *bool  `json:"online_compact,omitempty"` // hdd
	NetType       string `json:"net_type,omitempty"`       // net: shared|bridged|host_only
	Mac           string `json:"mac,omitempty"`            // net
	AdapterType   string `json:"adapter_type,omitempty"`   // net (read back as `card`)
	Output        string `json:"output,omitempty"`         // serial, sound
	Input         string `json:"input,omitempty"`          // sound
	Socket        string `json:"socket,omitempty"`         // serial
	SocketMode    string `json:"socket_mode,omitempty"`    // serial
	State         string `json:"state,omitempty"`          // hdd (only when pending), cdrom, serial, fdd
}

// VmDeviceList is the GET /devices body.
type VmDeviceList struct {
	Devices   []VmDevice `json:"devices"`
	BootOrder string     `json:"boot_order,omitempty"`
	VmState   string     `json:"vm_state,omitempty"`
}

// RemovedDevice is the DELETE echo of what disappeared.
type RemovedDevice struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	Image        string `json:"image,omitempty"`
	ImageDeleted bool   `json:"image_deleted"`
}

// VmDeviceMutationResponse is returned by POST/PATCH/DELETE/connect/disconnect
// (plan §3.4). device is null on remove; removed is remove-only;
// requires_restart is only ever set from prlctl's own notice (F10).
type VmDeviceMutationResponse struct {
	Operation       string         `json:"operation"`
	VmID            string         `json:"vm_id"`
	VmState         string         `json:"vm_state"`
	Device          *VmDevice      `json:"device,omitempty"`
	Removed         *RemovedDevice `json:"removed,omitempty"`
	BootOrder       string         `json:"boot_order,omitempty"`
	RequiresRestart bool           `json:"requires_restart"`
	Warnings        []string       `json:"warnings,omitempty"`
}

// ---- requests ----

type VmDeviceHddAdd struct {
	SizeMB        int64  `json:"size_mb"`
	Image         string `json:"image"`
	DiskType      string `json:"disk_type"` // expand|plain
	Split         bool   `json:"split"`
	Iface         string `json:"iface"` // ide|scsi|sata|nvme
	Position      *int   `json:"position"`
	Subtype       string `json:"subtype"` // buslogic|lsi-spi|lsi-sas
	OnlineCompact *bool  `json:"online_compact"`
	AllocPolicy   string `json:"alloc_policy"` // prealloc|sparse
}

type VmDeviceCdromAdd struct {
	Image    string `json:"image"` // required
	Iface    string `json:"iface"` // ide|scsi|sata
	Position *int   `json:"position"`
	Subtype  string `json:"subtype"`
}

type VmDeviceNetAdd struct {
	NetType     string `json:"net_type"` // required: shared|bridged|host_only
	Iface       string `json:"iface"`
	Mac         string `json:"mac"` // auto|address
	AdapterType string `json:"adapter_type"`
}

type VmDeviceSerialAdd struct {
	Output     string `json:"output"`
	Socket     string `json:"socket"`
	SocketMode string `json:"socket_mode"` // server|client, only with socket
}

type VmDeviceSoundAdd struct {
	Output string `json:"output"`
	Input  string `json:"input"`
}

// VmDeviceAddRequest is the POST body. `type` selects the one sub-object that
// may be set; `usb` has none.
type VmDeviceAddRequest struct {
	Type   string             `json:"type"`
	Hdd    *VmDeviceHddAdd    `json:"hdd,omitempty"`
	Cdrom  *VmDeviceCdromAdd  `json:"cdrom,omitempty"`
	Net    *VmDeviceNetAdd    `json:"net,omitempty"`
	Serial *VmDeviceSerialAdd `json:"serial,omitempty"`
	Sound  *VmDeviceSoundAdd  `json:"sound,omitempty"`
}

type VmDeviceHddPatch struct {
	SizeMB        *int64 `json:"size_mb"`
	NoFsResize    *bool  `json:"no_fs_resize"`
	OnlineCompact *bool  `json:"online_compact"`
}

type VmDeviceNetPatch struct {
	NetType     string `json:"net_type"`
	Iface       string `json:"iface"`
	Mac         string `json:"mac"`
	AdapterType string `json:"adapter_type"`
}

type VmDeviceSerialPatch struct {
	Output     string `json:"output"`
	Socket     string `json:"socket"`
	SocketMode string `json:"socket_mode"`
}

type VmDeviceSoundPatch struct {
	Output string `json:"output"`
	Input  string `json:"input"`
}

// VmDevicePatchRequest is the PATCH body: `enabled` for any type, plus the
// partial sub-object matching the device named in the path (the service,
// guard G2, rejects a sub-object whose type does not match the name).
type VmDevicePatchRequest struct {
	Enabled *bool                `json:"enabled,omitempty"`
	Hdd     *VmDeviceHddPatch    `json:"hdd,omitempty"`
	Net     *VmDeviceNetPatch    `json:"net,omitempty"`
	Serial  *VmDeviceSerialPatch `json:"serial,omitempty"`
	Sound   *VmDeviceSoundPatch  `json:"sound,omitempty"`
}

// VmDeviceRemoveQuery is the DELETE query (image mode; confirm for
// destroy_force — the service additionally requires confirm == device name).
type VmDeviceRemoveQuery struct {
	Image   string
	Confirm string
}

// ---- validation ----

// validateDeviceFreeString rejects values that could masquerade as prlctl
// options or break the one-value-per-argv-element rule: leading '-', control
// characters, newlines.
func validateDeviceFreeString(field, value string) error {
	if value == "" {
		return nil
	}
	if strings.HasPrefix(value, "-") {
		return errors.NewWithCodef(400, "field %s must not start with '-'", field)
	}
	if strings.IndexFunc(value, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return errors.NewWithCodef(400, "field %s must not contain control characters", field)
	}
	return nil
}

// validateDevicePath is syntax-only: canonicalisation, existence and
// containment are the service's job (card 05, guard G4).
func validateDevicePath(field, value string) error {
	if err := validateDeviceFreeString(field, value); err != nil {
		return err
	}
	if value == "" {
		return errors.NewWithCodef(400, "field %s must not be empty", field)
	}
	if !strings.HasPrefix(value, "/") {
		return errors.NewWithCodef(400, "field %s must be an absolute path", field)
	}
	return nil
}

func validateDeviceEnum(field, value string, allowed ...string) error {
	if value == "" {
		return nil
	}
	for _, a := range allowed {
		if value == a {
			return nil
		}
	}
	return errors.NewWithCodef(400, "field %s must be one of %s", field, strings.Join(allowed, "|"))
}

func validateDevicePosition(field string, position *int) error {
	if position != nil && *position < 0 {
		return errors.NewWithCodef(400, "field %s must be >= 0", field)
	}
	return nil
}

// Validate enforces plan §3.1. All failures are 400s with the
// invalid_request slug semantics of plan §3.5.
func (r *VmDeviceAddRequest) Validate() error {
	if r == nil {
		return errors.NewWithCode("request body is empty", 400)
	}

	switch r.Type {
	case VmDeviceTypeHdd:
		if r.Hdd == nil {
			return errors.NewWithCode("field hdd is required for type hdd", 400)
		}
		if err := r.Hdd.validate(); err != nil {
			return err
		}
	case VmDeviceTypeCdrom:
		if r.Cdrom == nil {
			return errors.NewWithCode("field cdrom is required for type cdrom", 400)
		}
		if err := r.Cdrom.validate(); err != nil {
			return err
		}
	case VmDeviceTypeNet:
		if r.Net == nil {
			return errors.NewWithCode("field net is required for type net", 400)
		}
		if err := r.Net.validate(); err != nil {
			return err
		}
	case VmDeviceTypeSerial:
		if r.Serial == nil {
			return errors.NewWithCode("field serial is required for type serial", 400)
		}
		if err := r.Serial.validate(); err != nil {
			return err
		}
	case VmDeviceTypeSound:
		if r.Sound == nil {
			return errors.NewWithCode("field sound is required for type sound", 400)
		}
		if err := r.Sound.validate(); err != nil {
			return err
		}
	case VmDeviceTypeUsb:
		// Singleton, no body object.
	default:
		return errors.NewWithCodef(400, "field type must be one of %s",
			strings.Join([]string{VmDeviceTypeHdd, VmDeviceTypeCdrom, VmDeviceTypeNet, VmDeviceTypeSerial, VmDeviceTypeSound, VmDeviceTypeUsb}, "|"))
	}

	// Only the sub-object matching `type` may be set (unknown extras → 400).
	setObjects := make([]string, 0, 5)
	for name, set := range map[string]bool{
		"hdd":    r.Hdd != nil,
		"cdrom":  r.Cdrom != nil,
		"net":    r.Net != nil,
		"serial": r.Serial != nil,
		"sound":  r.Sound != nil,
	} {
		if set {
			setObjects = append(setObjects, name)
		}
	}
	if len(setObjects) == 1 && setObjects[0] == r.Type {
		return nil
	}
	if len(setObjects) == 0 {
		if r.Type == VmDeviceTypeUsb {
			return nil
		}
		return errors.NewWithCodef(400, "field %s is required for type %s", r.Type, r.Type)
	}
	return errors.NewWithCodef(400, "only the %s object may be set for type %s", r.Type, r.Type)
}

func (a *VmDeviceHddAdd) validate() error {
	if (a.SizeMB > 0) == (a.Image != "") {
		return errors.NewWithCode("exactly one of size_mb / image is required for hdd", 400)
	}
	if a.Image != "" {
		// Attaching an existing image: geometry is recovered from it (E4).
		if a.SizeMB > 0 || a.DiskType != "" || a.Split || a.AllocPolicy != "" {
			return errors.NewWithCode("size_mb, disk_type, split and alloc_policy are not allowed with image", 400)
		}
		if err := validateDevicePath("image", a.Image); err != nil {
			return err
		}
	} else {
		if a.SizeMB <= 0 {
			return errors.NewWithCode("field size_mb must be > 0 for hdd", 400)
		}
		if err := validateDeviceEnum("disk_type", a.DiskType, "expand", "plain"); err != nil {
			return err
		}
		if err := validateDeviceEnum("alloc_policy", a.AllocPolicy, "prealloc", "sparse"); err != nil {
			return err
		}
	}
	if err := validateDeviceEnum("iface", a.Iface, "ide", "scsi", "sata", "nvme"); err != nil {
		return err
	}
	if err := validateDeviceEnum("subtype", a.Subtype, "buslogic", "lsi-spi", "lsi-sas"); err != nil {
		return err
	}
	if err := validateDevicePosition("position", a.Position); err != nil {
		return err
	}
	return validateDeviceFreeString("iface", a.Iface)
}

func (a *VmDeviceCdromAdd) validate() error {
	if err := validateDevicePath("image", a.Image); err != nil {
		return err
	}
	if err := validateDeviceEnum("iface", a.Iface, "ide", "scsi", "sata"); err != nil {
		return err
	}
	if err := validateDeviceEnum("subtype", a.Subtype, "buslogic", "lsi-spi", "lsi-sas"); err != nil {
		return err
	}
	return validateDevicePosition("position", a.Position)
}

func (a *VmDeviceNetAdd) validate() error {
	if a.NetType == "" {
		return errors.NewWithCode("field net_type is required for net", 400)
	}
	if err := validateDeviceEnum("net_type", a.NetType, "shared", "bridged", "host_only"); err != nil {
		return err
	}
	if err := validateDeviceEnum("adapter_type", a.AdapterType, "virtio", "e1000", "rtl"); err != nil {
		return err
	}
	if a.Mac != "" && a.Mac != "auto" && !vmDeviceMacPattern.MatchString(a.Mac) {
		return errors.NewWithCode("field mac must be auto or a MAC address", 400)
	}
	return validateDeviceFreeString("iface", a.Iface)
}

func (a *VmDeviceSerialAdd) validate() error {
	if (a.Output != "") == (a.Socket != "") {
		return errors.NewWithCode("exactly one of output / socket is required for serial", 400)
	}
	if a.Output != "" {
		if err := validateDevicePath("output", a.Output); err != nil {
			return err
		}
		if a.SocketMode != "" {
			return errors.NewWithCode("socket_mode is only allowed with socket", 400)
		}
	} else {
		if err := validateDeviceFreeString("socket", a.Socket); err != nil {
			return err
		}
		if err := validateDeviceEnum("socket_mode", a.SocketMode, "server", "client"); err != nil {
			return err
		}
	}
	return nil
}

func (a *VmDeviceSoundAdd) validate() error {
	if err := validateDeviceFreeString("output", a.Output); err != nil {
		return err
	}
	return validateDeviceFreeString("input", a.Input)
}

// Validate enforces plan §3.2: at least one field, and each present
// sub-object must itself carry at least one field.
func (r *VmDevicePatchRequest) Validate() error {
	if r == nil {
		return errors.NewWithCode("request body is empty", 400)
	}

	fields := 0
	if r.Enabled != nil {
		fields++
	}
	if r.Hdd != nil {
		fields++
		if r.Hdd.SizeMB == nil && r.Hdd.NoFsResize == nil && r.Hdd.OnlineCompact == nil {
			return errors.NewWithCode("hdd patch is empty", 400)
		}
		if r.Hdd.SizeMB != nil && *r.Hdd.SizeMB <= 0 {
			return errors.NewWithCode("field size_mb must be > 0", 400)
		}
	}
	if r.Net != nil {
		fields++
		if r.Net.NetType == "" && r.Net.Iface == "" && r.Net.Mac == "" && r.Net.AdapterType == "" {
			return errors.NewWithCode("net patch is empty", 400)
		}
		if err := validateDeviceEnum("net_type", r.Net.NetType, "shared", "bridged", "host_only"); err != nil {
			return err
		}
		if err := validateDeviceEnum("adapter_type", r.Net.AdapterType, "virtio", "e1000", "rtl"); err != nil {
			return err
		}
		if r.Net.Mac != "" && r.Net.Mac != "auto" && !vmDeviceMacPattern.MatchString(r.Net.Mac) {
			return errors.NewWithCode("field mac must be auto or a MAC address", 400)
		}
		if err := validateDeviceFreeString("iface", r.Net.Iface); err != nil {
			return err
		}
	}
	if r.Serial != nil {
		fields++
		if r.Serial.Output == "" && r.Serial.Socket == "" {
			return errors.NewWithCode("serial patch requires output or socket", 400)
		}
		if (r.Serial.Output != "") == (r.Serial.Socket != "") {
			return errors.NewWithCode("exactly one of output / socket is required for serial", 400)
		}
		if r.Serial.Output != "" {
			if err := validateDevicePath("output", r.Serial.Output); err != nil {
				return err
			}
			if r.Serial.SocketMode != "" {
				return errors.NewWithCode("socket_mode is only allowed with socket", 400)
			}
		} else {
			if err := validateDeviceFreeString("socket", r.Serial.Socket); err != nil {
				return err
			}
			if err := validateDeviceEnum("socket_mode", r.Serial.SocketMode, "server", "client"); err != nil {
				return err
			}
		}
	}
	if r.Sound != nil {
		fields++
		if r.Sound.Output == "" && r.Sound.Input == "" {
			return errors.NewWithCode("sound patch is empty", 400)
		}
		if err := validateDeviceFreeString("output", r.Sound.Output); err != nil {
			return err
		}
		if err := validateDeviceFreeString("input", r.Sound.Input); err != nil {
			return err
		}
	}

	if fields == 0 {
		return errors.NewWithCode("at least one field is required", 400)
	}
	return nil
}

const (
	VmDeviceRemoveImageDetach       = "detach"
	VmDeviceRemoveImageDestroy      = "destroy"
	VmDeviceRemoveImageDestroyForce = "destroy_force"
)

// Validate enforces plan §3.3. destroy_force additionally requires
// confirm == the device name, which only the service (G7) can check.
func (q *VmDeviceRemoveQuery) Validate() error {
	if q == nil {
		return nil
	}
	if err := validateDeviceEnum("image", q.Image, VmDeviceRemoveImageDetach, VmDeviceRemoveImageDestroy, VmDeviceRemoveImageDestroyForce); err != nil {
		return err
	}
	if q.Confirm != "" && q.Image != VmDeviceRemoveImageDestroyForce {
		return errors.NewWithCode("confirm is only meaningful with image=destroy_force", 400)
	}
	if q.Image == VmDeviceRemoveImageDestroyForce && q.Confirm == "" {
		return errors.NewWithCode("image=destroy_force requires confirm", 400)
	}
	return nil
}

// VmDeviceOperation names for the mutation response (plan §3.4).
const (
	VmDeviceOperationAdd        = "add"
	VmDeviceOperationSet        = "set"
	VmDeviceOperationRemove     = "remove"
	VmDeviceOperationConnect    = "connect"
	VmDeviceOperationDisconnect = "disconnect"
)
