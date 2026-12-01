package parallelsdesktop

import (
	"reflect"
	"strings"
	"testing"
)

// The contract of the v1 hotfix: buildV1DeviceDelArgs is the only path a
// device/remove request takes to prlctl, so everything outside the allow-list
// must be a refusal, and every accepted value must stay one argv element (no
// shell, no flag smuggling). Fixtures mirror the measured prlctl 27.1 surface
// (experiments E3/E5).
func TestBuildV1DeviceDelArgs(t *testing.T) {
	cases := []struct {
		name      string
		device    string
		flags     []string
		want      []string
		wantError string
	}{
		{
			name:   "no flag is plain detach (prlctl default)",
			device: "hdd1",
			want:   []string{"--device-del", "hdd1"},
		},
		{
			name:   "detach-only is accepted explicitly",
			device: "hdd1",
			flags:  []string{"detach-only"},
			want:   []string{"--device-del", "hdd1", "--detach-only"},
		},
		{
			name:   "destroy-image",
			device: "cdrom2",
			flags:  []string{"destroy-image"},
			want:   []string{"--device-del", "cdrom2", "--destroy-image"},
		},
		{
			name:   "destroy-image-force",
			device: "net0",
			flags:  []string{"destroy-image-force"},
			want:   []string{"--device-del", "net0", "--destroy-image-force"},
		},
		{
			name:   "serial and sound names are valid",
			device: "serial0",
			want:   []string{"--device-del", "serial0"},
		},
		{
			name:   "sound name is valid",
			device: "sound0",
			want:   []string{"--device-del", "sound0"},
		},
		{
			name:   "usb is the one unindexed key",
			device: "usb",
			want:   []string{"--device-del", "usb"},
		},
		{
			name:      "two image flags are refused",
			device:    "hdd1",
			flags:     []string{"detach-only", "destroy-image"},
			wantError: "only one image flag",
		},
		{
			name:      "the same image flag twice is still two flags",
			device:    "hdd1",
			flags:     []string{"destroy-image", "destroy-image"},
			wantError: "only one image flag",
		},
		{
			name:      "unknown flag is refused",
			device:    "hdd1",
			flags:     []string{"destroy-image-force", "nonsense"},
			wantError: "not allowed on device remove",
		},
		{
			name:      "a flag that is a raw prlctl option is refused",
			device:    "hdd1",
			flags:     []string{"--destroy-image-force"},
			wantError: "not allowed on device remove",
		},
		{
			name:      "flag smuggling is refused",
			device:    "hdd1",
			flags:     []string{"destroy-image-force", "device-del", "hdd0"},
			wantError: "not allowed on device remove",
		},
		{
			name:      "arbitrary name foo is refused",
			device:    "foo",
			wantError: "invalid device name",
		},
		{
			name:      "type without index is refused",
			device:    "hdd",
			wantError: "invalid device name",
		},
		{
			name:      "path traversal name is refused",
			device:    "../x",
			wantError: "invalid device name",
		},
		{
			name:      "flag-like name is refused",
			device:    "-hdd1",
			wantError: "invalid device name",
		},
		{
			name:      "empty name is refused",
			device:    "",
			wantError: "invalid device name",
		},
		{
			name:      "name with trailing junk is refused",
			device:    "hdd0x",
			wantError: "invalid device name",
		},
		{
			name:      "name with embedded space is refused",
			device:    "hdd 1",
			wantError: "invalid device name",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildV1DeviceDelArgs(tc.device, tc.flags)

			if tc.wantError != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got args %v", tc.wantError, got)
				}
				if !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("expected error containing %q, got %q", tc.wantError, err.Error())
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			// Defence in depth: no argv element may start with '-' except the
			// two we put there ourselves, and the name is always one element.
			if got[0] != "--device-del" {
				t.Fatalf("first arg must be --device-del, got %q", got[0])
			}
			if got[1] != tc.device {
				t.Fatalf("device name must be its own argv element, got %q", got[1])
			}
		})
	}
}
