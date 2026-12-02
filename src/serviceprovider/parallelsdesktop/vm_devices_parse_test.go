package parallelsdesktop

import (
	"reflect"
	"testing"
)

// Fixtures below are verbatim prlctl 27.1.0 (58756) output from
// .ai-agents/features/vm-devices-api-v2/experiments.md (E3–E13). The
// classifier contract: exit code decides failure, stderr carries the text
// (E9), progress lines prove nothing.

const (
	fixtureHddAdd     = "Creating hdd1 (+) sata:2\nCreated hdd1 (+) sata:2 image='/Users/dev/Parallels/qa-1.pvm/harddisk2.hdd' type='expanded' 1024Mb online-compact=on\nThe VM has been successfully configured."
	fixtureNetAdd     = "Created net1 (+) type=shared mac=001C425B96F2 card=virtio\nThe VM has been successfully configured."
	fixtureSerialAdd  = "Created serial0 (+) output='/tmp/qa1-serial.log' state=disconnected\nThe VM has been successfully configured."
	fixtureSoundAdd   = "Created sound0 (+) output='Default' mixer='Default'\nThe VM has been successfully configured."
	fixtureUsbAdd     = "Creating usb.\nCreated usb (+)\nThe VM has been successfully configured."
	fixtureHddDisable = "Configured hdd3 (-) sata:4 image='/Users/dev/Parallels/qa-1.pvm/harddisk6.hdd' type='expanded' 128Mb online-compact=on\nThe VM has been successfully configured."
	fixtureHddEnable  = "Configured hdd3 (+) sata:4 image='/Users/dev/Parallels/qa-1.pvm/harddisk6.hdd' type='expanded' 128Mb online-compact=on\nThe VM has been successfully configured."
	fixtureHddGrow    = "Resize disk image '/Users/dev/Parallels/qa-1.pvm/harddisk4.hdd' up to 256\nConfigured hdd1 (+) sata:2 image='/Users/dev/Parallels/qa-1.pvm/harddisk4.hdd' type='expanded' 256Mb online-compact=on\nThe VM has been successfully configured."
	fixtureDel        = "Remove the hdd1 device.\nThe VM has been successfully configured."
	// E6 round 1: restart notice **between** Creating and Created, final
	// Created carries state=disconnected.
	fixtureHddAddRunning = "Creating hdd4 (+) sata:5 image='/Users/dev/Parallels/qa-1.pvm/harddisk8.hdd'\nThe changes will take effect after you restart the virtual machine. To apply the changes, shut down your guest operating system and then start the virtual machine again.\nCreated hdd4 (+) sata:5 image='/Users/dev/Parallels/qa-1.pvm/harddisk8.hdd' type='expanded' 128Mb online-compact=on state=disconnected\nThe VM has been successfully configured."
	// E6 final: restart notice **before** Configured (set hdd1 --disable on
	// a running VM).
	fixtureHddDisableRunning = "The changes will take effect after you restart the virtual machine. To apply the changes, shut down your guest operating system and then start the virtual machine again.\nConfigured hdd1 (-) sata:2 image='/Users/dev/Parallels/qa-1.pvm/harddisk1.hdd' type='expanded' 1024Mb online-compact=on\nThe VM has been successfully configured."
	// E13: the serial set prints a Creating line before the final Configured.
	fixtureSerialSet = "Creating serial0 (+) output='/tmp/qa1-serial2.log'\nConfigured serial0 (+) output='/tmp/qa1-serial2.log' state=disconnected\nThe VM has been successfully configured."
)

func TestParseCreatedName(t *testing.T) {
	cases := []struct {
		name   string
		stdout string
		want   string
		wantOK bool
	}{
		{"hdd add takes the Created line not Creating", fixtureHddAdd, "hdd1", true},
		{"net add", fixtureNetAdd, "net1", true},
		{"serial add", fixtureSerialAdd, "serial0", true},
		{"sound add singleton", fixtureSoundAdd, "sound0", true},
		{"usb add singleton matches the same regex (E13 final)", fixtureUsbAdd, "usb", true},
		{"running-VM add: Created after the restart notice", fixtureHddAddRunning, "hdd4", true},
		{"set output has no Created line", fixtureHddGrow, "", false},
		{"failed net add on running VM printed only Creating (E6) — no Created line to trust", "Creating net1 (+) type=shared mac=001C42578065 card=virtio", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseCreatedName(tc.stdout)
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("got (%q,%v) want (%q,%v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestParseConfiguredName(t *testing.T) {
	cases := []struct {
		name        string
		stdout      string
		want        string
		wantEnabled bool
		wantOK      bool
	}{
		{"disable prints (-)", fixtureHddDisable, "hdd3", false, true},
		{"enable prints (+)", fixtureHddEnable, "hdd3", true, true},
		{"grow (+)", fixtureHddGrow, "hdd1", true, true},
		{"serial set skips the Creating line, last line wins", fixtureSerialSet, "serial0", true, true},
		{"running-VM disable with notice first", fixtureHddDisableRunning, "hdd1", false, true},
		{"add output has no Configured line", fixtureHddAdd, "", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, enabled, ok := ParseConfiguredName(tc.stdout)
			if name != tc.want || enabled != tc.wantEnabled || ok != tc.wantOK {
				t.Fatalf("got (%q,%v,%v) want (%q,%v,%v)", name, enabled, ok, tc.want, tc.wantEnabled, tc.wantOK)
			}
		})
	}
}

func TestParseRemovedAndNotice(t *testing.T) {
	if name, ok := ParseRemovedName(fixtureDel); !ok || name != "hdd1" {
		t.Fatalf("del fixture: got (%q,%v)", name, ok)
	}
	// E5a step 4: the Remove line also prints on a **failed** destroy. The
	// parser matches; only the exit code knows the truth (tested below).
	failed := "Remove the hdd1 device.\nUnable to commit VM configuration: Unable to delete Hard Disk 2.This disk is in use by the following snapshots: e5."
	if name, ok := ParseRemovedName(failed); !ok || name != "hdd1" {
		t.Fatalf("failed destroy still prints the progress line, got (%q,%v)", name, ok)
	}
	if _, ok := ParseRemovedName(fixtureHddAdd); ok {
		t.Fatalf("add output must not match the del parser")
	}

	if !HasRestartNotice(fixtureHddAddRunning) || !HasRestartNotice(fixtureHddDisableRunning) {
		t.Fatalf("restart notice must be found between Creating/Created and before Configured")
	}
	if HasRestartNotice(fixtureHddAdd) || HasRestartNotice(fixtureDel) {
		t.Fatalf("stopped-VM output has no notice")
	}

	if !CreatedDisconnected(fixtureHddAddRunning) {
		t.Fatalf("running-VM add ends state=disconnected")
	}
	if CreatedDisconnected(fixtureHddAdd) || CreatedDisconnected(fixtureHddDisableRunning) {
		t.Fatalf("no state=disconnected on the stopped-VM add or on set")
	}
	// state=disconnected on a serial add is normal, not a restart signal —
	// only the Created line is inspected.
	if !CreatedDisconnected(fixtureSerialAdd) {
		t.Fatalf("serial add legitimately shows state=disconnected")
	}
}

func TestClassifyPrlctlError(t *testing.T) {
	cases := []struct {
		name     string
		exit     int
		stderr   string
		stdout   string
		want     PrlctlErrorKind
		wantName []string
	}{
		{
			name:   "success is not an error",
			exit:   0,
			stderr: "whatever",
			want:   "",
		},
		{
			name:   "missing device (E3b step 4, exit 1, stderr — E9)",
			exit:   1,
			stderr: "The hdd1 device does not exist.\nFailed to configure the virtual machine.",
			want:   PrlctlErrorNotFound,
		},
		{
			name:   "singleton sound (E13)",
			exit:   255,
			stderr: "The sound0 device already exists.",
			want:   PrlctlErrorAlreadyExists,
		},
		{
			name:   "singleton usb (E13)",
			exit:   255,
			stderr: "The USB device already exists.",
			want:   PrlctlErrorAlreadyExists,
		},
		{
			name:   "shared image rejected by validation (E4 step 3)",
			exit:   255,
			stderr: "VM configuration validation result(s) :\n* The specified source is already used by hard disk 1.Specify any other available source for this device and try again.\nFailed to configure the virtual machine.",
			want:   PrlctlErrorImageInUse,
		},
		{
			name:     "snapshot blocks destroy (E5a step 4)",
			exit:     255,
			stderr:   "Unable to commit VM configuration: Unable to delete Hard Disk 2.This disk is in use by the following snapshots: e5.\nFailed to configure the virtual machine.",
			stdout:   "Remove the hdd1 device.",
			want:     PrlctlErrorSnapshotInUse,
			wantName: []string{"e5"},
		},
		{
			name:     "snapshot names are comma separated (E7 hdd0 variant, two snapshots)",
			exit:     255,
			stderr:   "Unable to commit VM configuration: Unable to delete Hard Disk 1.This disk is in use by the following snapshots: e5, base.",
			want:     PrlctlErrorSnapshotInUse,
			wantName: []string{"e5", "base"},
		},
		{
			name:   "net add refused on running VM (E6)",
			exit:   255,
			stderr: "Unable to commit VM configuration: The device cannot be added or removed while the virtual machine is running.Stop the virtual machine and try again.\nFailed to configure the virtual machine.",
			stdout: "Creating net1 (+) type=shared mac=001C42578065 card=virtio",
			want:   PrlctlErrorVmRunning,
		},
		{
			name:   "resize on running VM (E6 busy)",
			exit:   255,
			stderr: "Failed to resize: Unable to perform the action because the virtual machine is busy. The virtual machine is currently running. Please try again later.\nFailed to configure the virtual machine.",
			stdout: "Resize disk image '/Users/dev/Parallels/qa-1.pvm/harddisk8.hdd' up to 256",
			want:   PrlctlErrorVmRunning,
		},
		{
			name:   "connect on a pending device is the restart notice (E12)",
			exit:   255,
			stderr: "Failed to connect device: The changes will take effect after you restart the virtual machine. To apply the changes, shut down your guest operating system and then start the virtual machine again.\nFailed to configure the virtual machine.",
			stdout: "Connect device: cdrom1",
			want:   PrlctlErrorRestartRequired,
		},
		{
			name:   "disconnect pending (E12)",
			exit:   255,
			stderr: "Failed to disconnect device: The changes will take effect after you restart the virtual machine. To apply the changes, shut down your guest operating system and then start the virtual machine again.",
			want:   PrlctlErrorRestartRequired,
		},
		{
			name:   "connect failure without the notice is not restart-required",
			exit:   255,
			stderr: "Failed to connect device: Access is denied.",
			want:   PrlctlErrorUnknown,
		},
		{
			name:   "unsupported device type (E13 fdd)",
			exit:   255,
			stderr: "An incorrect parameter for --device-add is specified: fdd",
			want:   PrlctlErrorInvalidParameter,
		},
		{
			name:   "cdrom add without image/device (E13)",
			exit:   255,
			stderr: "The device type is not specified. Use either the --device or --image option.\nFailed to configure the virtual machine.",
			want:   PrlctlErrorInvalidParameter,
		},
		{
			name:   "net add without --type (E9)",
			exit:   255,
			stderr: "The --type parameter is not specified.\nFailed to configure the virtual machine.",
			want:   PrlctlErrorInvalidParameter,
		},
		{
			name:   "anything else exit 255 is prlctl_failed",
			exit:   255,
			stderr: "Some future prlctl error nobody mapped yet.",
			want:   PrlctlErrorUnknown,
		},
		{
			name:   "empty stderr falls back to stdout for the text",
			exit:   255,
			stderr: "",
			stdout: "The sound0 device already exists.",
			want:   PrlctlErrorAlreadyExists,
		},
		{
			name:   "no text at all is unknown, not a guess",
			exit:   1,
			stderr: "",
			stdout: "",
			want:   PrlctlErrorUnknown,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyPrlctlError(tc.exit, tc.stderr, tc.stdout)
			if got.Kind != tc.want {
				t.Fatalf("kind: got %q want %q (err %+v)", got.Kind, tc.want, got)
			}
			if tc.want == "" {
				return
			}
			if tc.wantName != nil && !reflect.DeepEqual(got.SnapshotNames, tc.wantName) {
				t.Fatalf("snapshot names: got %v want %v", got.SnapshotNames, tc.wantName)
			}
			if tc.stderr != "" || tc.stdout != "" {
				if got.Detail == "" {
					t.Fatalf("detail must carry the verbatim text")
				}
				if got.Message == "" {
					t.Fatalf("message must carry the first error line")
				}
			}
		})
	}
}

func TestClassifyPrlctlErrorDetailIsVerbatim(t *testing.T) {
	stderr := "Unable to commit VM configuration: Unable to delete Hard Disk 2.This disk is in use by the following snapshots: e5.\nFailed to configure the virtual machine."
	got := ClassifyPrlctlError(255, stderr, "")
	if got.Detail != stderr {
		t.Fatalf("detail must be the verbatim stderr, got %q", got.Detail)
	}
	// E5a: `Hard Disk 2` ≠ hdd1 — the classifier never carries numbers.
	if len(got.SnapshotNames) != 1 || got.SnapshotNames[0] != "e5" {
		t.Fatalf("snapshot names: got %v", got.SnapshotNames)
	}
}
