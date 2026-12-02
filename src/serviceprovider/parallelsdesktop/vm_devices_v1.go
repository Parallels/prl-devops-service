package parallelsdesktop

import (
	"regexp"

	"github.com/Parallels/prl-devops-service/errors"
)

// v1 device/remove argv builder (hotfix).
//
// Every other v1 operation feeds op.GetCmdArgs() straight to prlctl, which is
// the free-form passthrough (any request flag reaches the CLI). `remove` is
// new behaviour — nothing worked through this path before — so it gets a
// strict builder instead: a fixed device-name grammar and an allow-list of
// image flags, never GetCmdArgs. That keeps a request from smuggling an
// unrelated prlctl flag through a device removal.

// v1DeviceDelName matches the prlctl device keys a removal can name. `usb` is
// the one key without an index and is accepted explicitly.
var v1DeviceDelName = regexp.MustCompile(`^(hdd|cdrom|net|serial|sound)[0-9]+$`)

// v1DeviceDelImageFlags is the complete allow-list of request flags for
// device/remove. Detaching only (image kept) is prlctl's own default, so no
// flag means detach (measured, experiments E3).
var v1DeviceDelImageFlags = map[string]string{
	"detach-only":         "--detach-only",
	"destroy-image":       "--destroy-image",
	"destroy-image-force": "--destroy-image-force",
}

// buildV1DeviceDelArgs builds the argv for `prlctl set <vmId>` implementing
// device/remove: name is the op.Value device name, flags the op.Flags list.
// At most one image flag may be chosen; anything else is a 400. Options are
// rejected by the caller — they are free-form key/value passthrough and have
// no meaning for a removal.
func buildV1DeviceDelArgs(name string, flags []string) ([]string, error) {
	if name != "usb" && !v1DeviceDelName.MatchString(name) {
		return nil, errors.NewWithCodef(400, "invalid device name %s", name)
	}

	args := []string{"--device-del", name}

	imageFlag := ""
	for _, flag := range flags {
		arg, ok := v1DeviceDelImageFlags[flag]
		if !ok {
			return nil, errors.NewWithCodef(400, "flag %s is not allowed on device remove", flag)
		}
		if imageFlag != "" {
			return nil, errors.NewWithCodef(400, "only one image flag is allowed on device remove")
		}
		imageFlag = arg
	}
	if imageFlag != "" {
		args = append(args, imageFlag)
	}

	return args, nil
}
