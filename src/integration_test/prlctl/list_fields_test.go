//go:build prlctl_integration

package prlctl_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
	"github.com/Parallels/prl-devops-service/testsupport/pdenv"
)

// TestVmRecord_DecodesEveryWireField is the list-fields contract.
//
// models.ParallelsVM is decoded straight out of `prlctl list <id> -a -i
// --json`, and the service later re-marshals large parts of it. A renamed or
// mistyped tag does not fail compilation and does not fail loudly: the field
// just becomes zero, and the first anyone hears about it is a user whose VM
// reports the wrong CPU count or a clone that boots without a disk. So the
// canonical payload is asserted field by field, through the service, in one
// table.
func TestVmRecord_DecodesEveryWireField(t *testing.T) {
	env := pdenv.Boot(t)

	vm, err := env.Service.GetVmSync(env.Ctx, fakeprlctl.UbuntuID)
	if err != nil {
		t.Fatalf("GetVmSync: %v", err)
	}

	type check struct {
		name string
		got  interface{}
		want interface{}
	}
	checks := []check{
		{"ID", vm.ID, fakeprlctl.UbuntuID},
		{"Name", vm.Name, fakeprlctl.UbuntuName},
		{"Description", vm.Description, "Ubuntu 24.04 LTS"},
		{"Type", vm.Type, "virtual machine"},
		{"State", vm.State, "running"},
		{"OS", vm.OS, "ubuntu"},
		{"Template", vm.Template, "no"},
		{"Uptime", vm.Uptime, "01:23:45"},
		{"Restore Image", vm.RestoreImage, ""},

		{"GuestTools.state", vm.GuestTools.State, "ok"},
		{"GuestTools.version", vm.GuestTools.Version, "2.0.1-57373"},

		{"Mouse and Keyboard.smart mouse", vm.MouseAndKeyboard.SmartMouseOptimizedForGames, "no"},
		{"Mouse and Keyboard.smooth scrolling", vm.MouseAndKeyboard.SmoothScrolling, "yes"},
		{"Mouse and Keyboard.keyboard mode", vm.MouseAndKeyboard.KeyboardOptimizationMode, "auto"},

		{"USB and Bluetooth/cameras", vm.USBAndBluetooth.AutomaticSharingCameras, "ask"},
		{"USB and Bluetooth/usb 3", vm.USBAndBluetooth.SupportUSB30, "yes"},

		{"Startup/autostart", vm.StartupAndShutdown.Autostart, "no"},
		{"Startup/autostart delay", vm.StartupAndShutdown.AutostartDelay, int64(0)},
		{"Startup/autostop", vm.StartupAndShutdown.Autostop, "hide"},
		{"Startup/on shutdown", vm.StartupAndShutdown.OnShutdown, "save"},

		{"Optimization/hypervisor type", vm.Optimization.HypervisorType, "auto"},
		{"Optimization/nested virt", vm.Optimization.NestedVirtualization, "no"},
		{"Optimization/PMU virt", vm.Optimization.PMUVirtualization, "no"},

		{"Travel mode/enter condition", vm.TravelMode.EnterCondition, "never"},
		{"Travel mode/enter threshold", vm.TravelMode.EnterThreshold, int64(0)},

		{"Security/encrypted", vm.Security.Encrypted, "no"},
		{"Security/TPM enabled", vm.Security.TPMEnabled, "no"},
		{"Security/packed", vm.Security.Packed, "no"},
		{"Security/archived", vm.Security.Archived, "no"},

		{"Modality/opacity", vm.Modality.OpacityPercentage, int64(100)},
		{"Modality/show on all spaces", vm.Modality.ShowOnAllSpaces, "no"},

		{"Fullscreen/gamma", vm.Fullscreen.GammaControl, "default"},
		{"Coherence/aero", vm.Coherence.DisableAero, "no"},

		{"Time sync/enabled", vm.TimeSynchronization.Enabled, true},
		{"Time sync/smart mode", vm.TimeSynchronization.SmartMode, "on"},
		{"Time sync/interval", vm.TimeSynchronization.IntervalInSeconds, int64(3600)},

		{"Boot order", vm.BootOrder, "hdd0 cdrom0"},
		{"BIOS type", vm.BIOSType, "efi-arm64"},
		{"EFI Secure boot", vm.EFISecureBoot, "on"},
		{"Allow select boot device", vm.AllowSelectBootDevice, "no"},

		{"SMBIOS/BIOS version", vm.SMBIOSSettings.BIOSVersion, "1.0.0"},
		{"SMBIOS/serial", vm.SMBIOSSettings.SystemSerialNumber, "C02XV1F9JG5H"},

		{"Hardware/cpu cpus", vm.Hardware.CPU.Cpus, int64(4)},
		{"Hardware/cpu auto", vm.Hardware.CPU.Auto, "false"},
		{"Hardware/cpu VT-x", vm.Hardware.CPU.VTX, true},
		{"Hardware/memory size", vm.Hardware.Memory.Size, "4096Mb"},
		{"Hardware/video adapter", vm.Hardware.Video.AdapterType, "vga"},
		{"Hardware/video 3d", vm.Hardware.Video.The3DAcceleration, "high"},
		{"Hardware/usb enabled", vm.Hardware.USB.Enabled, true},

		{"Advanced/rosetta", vm.Advanced.RosettaLinux, "off"},
		{"Advanced/swipe from edges", vm.Advanced.SwipeFromEdges, "yes"},

		{"Print Management/sync", vm.PrintManagement.SynchronizeWithHostPrinters, "no"},
		{"Guest Shared Folders/enabled", vm.GuestSharedFolders.Enabled, false},
		{"Guest Shared Folders/automount", vm.GuestSharedFolders.Automount, "no"},

		{"Miscellaneous Sharing/clipboard", vm.MiscellaneousSharing.SharedClipboard, "readwrite"},
		{"SmartMount/enabled", vm.SmartMount.Enabled, true},
		{"Shared Applications/enabled", vm.SharedApplications.Enabled, false},
		{"Host defined sharing", vm.HostDefinedSharing, "no"},
	}
	for _, c := range checks {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s = %#v, want %#v", c.name, c.got, c.want)
		}
	}

	// Home and HomePath are relocated by the harness into its own sandbox, so
	// their literal values are not the contract — the invariants are: the two
	// agree, the bundle exists on disk, and the config file is where prlctl
	// claims it is. Cloning, renaming and deleting all stat those paths first,
	// and a Home that does not exist is the difference between "VM not found"
	// and a half-deleted VM.
	if vm.Home == "" {
		t.Fatal("Home is empty; the service cannot locate the VM bundle")
	}
	if want := filepath.Join(vm.Home, "config.pvs"); vm.HomePath != want {
		t.Errorf("Home path = %q, want %q", vm.HomePath, want)
	}
	if info, err := os.Stat(vm.Home); err != nil || !info.IsDir() {
		t.Errorf("Home %q is not a directory: %v", vm.Home, err)
	}
	if _, err := os.Stat(vm.HomePath); err != nil {
		t.Errorf("the bundle has no config file at %q: %v", vm.HomePath, err)
	}

	// The devices are the part the model builds by hand in
	// Hardware.UnmarshalJSON: each map is keyed by device name, so a mistake
	// there silently loses a disk or a NIC.
	hdd, ok := vm.Hardware.Hdds["hdd0"]
	if !ok {
		t.Fatalf("hdd0 is missing from Hardware.Hdds: %v", vm.Hardware.Hdds)
	}
	if hdd.Port != "sata:0" || hdd.Type != "expanded" || hdd.Size != "50000Mb" || !hdd.Enabled {
		t.Errorf("hdd0 decoded as %+v", hdd)
	}
	if hdd.OnlineCompact != "on" {
		t.Errorf("hdd0 online-compact = %q, want on", hdd.OnlineCompact)
	}
	cdrom, ok := vm.Hardware.CdRoms["cdrom0"]
	if !ok {
		t.Fatalf("cdrom0 is missing: %v", vm.Hardware.CdRoms)
	}
	if cdrom.State != "disconnected" {
		t.Errorf("cdrom0 state = %q, want disconnected", cdrom.State)
	}
	net, ok := vm.Hardware.Nets["net0"]
	if !ok {
		t.Fatalf("net0 is missing: %v", vm.Hardware.Nets)
	}
	if net.MAC != "001C428260AA" || net.Type != "shared" || net.Card != "e1000" {
		t.Errorf("net0 decoded as %+v", net)
	}
	sound, ok := vm.Hardware.Sounds["sound0"]
	if !ok || sound.Output != "Default" || sound.Mixer != "Default" {
		t.Errorf("sound0 decoded as %+v (present: %v)", sound, ok)
	}
	serial, ok := vm.Hardware.Serials["serial0"]
	if !ok || serial.Output != "/tmp/devops-it-serial.log" {
		t.Errorf("serial0 decoded as %+v (present: %v)", serial, ok)
	}
	if !strings.Contains(string(vm.Hardware.Extras["tpm"]), `"v2"`) {
		t.Errorf("the unknown hardware key tpm was dropped: %v", vm.Hardware.Extras)
	}

	// Shared folders are a free-form map on purpose.
	if _, ok := vm.HostSharedFolders["Shares"]; !ok {
		t.Errorf("the Shares folder is missing from %v", vm.HostSharedFolders)
	}

	// And the guest address comes from the nested Network block, which the
	// service promotes into InternalIpAddress.
	if len(vm.NetworkInformation.IPAddresses) != 1 || vm.NetworkInformation.IPAddresses[0].IP != fakeprlctl.UbuntuIP {
		t.Errorf("Network.ipAddresses decoded as %+v", vm.NetworkInformation.IPAddresses)
	}
}

// TestBulkListPatchesTheMissingHome covers the Parallels quirk and the two
// code paths that work around it: a bulk list has no Home, so the service
// either takes it from the cache or pays for one slow list per VM.
func TestBulkListPatchesTheMissingHome(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithoutBackgroundWorkers())

	// The fake must keep the prlctl bug, or the patch engine stops being
	// exercised and this whole test quietly proves nothing. prlctl leaves the
	// value out; the JSON key may still be there, empty.
	stdout, code := env.RunCli(t, "list", "-a", "-i", "--json")
	if code != 0 {
		t.Fatalf("the fake rejected its own bulk list, exit %d", code)
	}
	var bulk []models.ParallelsVM
	if err := json.Unmarshal([]byte(stdout), &bulk); err != nil {
		t.Fatalf("the bulk list is not VM JSON: %q", stdout)
	}
	if len(bulk) != 3 {
		t.Fatalf("the bulk list returned %d VMs, want 3", len(bulk))
	}
	for _, vm := range bulk {
		if vm.Home != "" || vm.HomePath != "" {
			t.Fatalf("the fake leaked Home for %s: %q", vm.Name, vm.Home)
		}
	}

	// The cache was filled at boot, when there was nothing to patch from, so
	// every VM must have cost one slow list. That is the slow path firing.
	if got := env.CountCalls(t, pdenv.Argv("prlctl", "list", fakeprlctl.UbuntuID, "-a", "-i", "--json")...); got == 0 {
		t.Error("no per-VM list was run while priming the cache, so the Home fallback never happened")
	}

	// Now that the cache knows the Home paths, a second bulk fetch must not
	// shell out per VM again, and Home must still be there.
	env.ClearCalls(t)
	vms, err := env.Service.GetVms(env.Ctx, "")
	if err != nil {
		t.Fatalf("GetVms: %v", err)
	}
	for _, vm := range vms {
		if vm.Home == "" {
			t.Errorf("%s has no Home even though the cache knows it", vm.Name)
		}
		if vm.HomePath != vm.Home+"/config.pvs" {
			t.Errorf("%s Home path = %q, want %q", vm.Name, vm.HomePath, vm.Home+"/config.pvs")
		}
	}
	if got := env.CountCalls(t, pdenv.Argv("prlctl", "list")...); got != 1 {
		t.Errorf("the cached bulk fetch ran %d list calls, want exactly 1 (the bulk one)", got)
	}
}

// TestVmList_ResolvesBothAddresses pins the two IP fields, which come from
// different places: the host's external address is probed over the network
// (here: the curl shim) and the guest address is lifted out of the nested
// Network block.
func TestVmList_ResolvesBothAddresses(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithoutBackgroundWorkers())

	vms, err := env.Service.GetVms(env.Ctx, "")
	if err != nil {
		t.Fatalf("GetVms: %v", err)
	}
	byName := map[string]string{}
	for _, vm := range vms {
		if vm.HostExternalIpAddress != fakeprlctl.DefaultExternalIP {
			t.Errorf("%s host_external_ip_address = %q, want the probe address %q",
				vm.Name, vm.HostExternalIpAddress, fakeprlctl.DefaultExternalIP)
		}
		byName[vm.Name] = vm.InternalIpAddress
	}

	if got := byName[fakeprlctl.UbuntuName]; got != fakeprlctl.UbuntuIP {
		t.Errorf("the linux guest internal IP = %q, want %q", got, fakeprlctl.UbuntuIP)
	}
	if got := byName[fakeprlctl.MacName]; got != "" {
		t.Errorf("the macOS guest reported %q before anything resolved it, want empty", got)
	}
}

// TestGetInfo_MapsTheServerPayload keeps the prlsrvctl contract honest: the
// license state in here is what makes the whole host advertise itself as
// usable, and the hardware id feeds the machine identity.
func TestGetInfo_MapsTheServerPayload(t *testing.T) {
	env := pdenv.Boot(t)

	info, err := env.Service.GetInfo()
	if err != nil {
		t.Fatalf("GetInfo: %v", err)
	}
	if info.Hostname != "mac-mini.local" {
		t.Errorf("Hostname = %q", info.Hostname)
	}
	if info.Version != fakeprlctl.DefaultVersion {
		t.Errorf("Version = %q, want %q", info.Version, fakeprlctl.DefaultVersion)
	}
	if info.OS != "macOS 15.3.1" {
		t.Errorf("OS = %q", info.OS)
	}
	if info.VMHome != "/Users/carlos/Parallels" {
		t.Errorf("VM home = %q", info.VMHome)
	}
	if info.License.State != "valid" {
		t.Errorf("License.State = %q; anything but valid makes the host report itself unlicensed", info.License.State)
	}
	if info.HardwareID == "" {
		t.Error("Hardware Id is empty; the host identity is derived from it")
	}
	if len(info.HardwareInfo) == 0 {
		t.Error("Hardware info is empty")
	}

	if version := env.Service.Version(); !strings.Contains(version, "26.2") {
		t.Errorf("Version() = %q, want the prlctl --version string", version)
	}
}

func TestGetUsers_MapsTheParallelsUserList(t *testing.T) {
	env := pdenv.Boot(t)

	users, err := env.Service.GetUsers(env.Ctx)
	if err != nil {
		t.Fatalf("GetUsers: %v", err)
	}
	// The host's own account is registered too — the suite does that on boot, the
	// way installing Parallels registers the account that installed it — so the
	// list is the seeded pair plus whoever is running the test.
	if len(users) < 2 {
		t.Fatalf("GetUsers returned %d accounts, want at least the two the host reports", len(users))
	}
	byName := map[string]*models.ParallelsDesktopUser{}
	for _, user := range users {
		byName[user.Name] = user
	}
	first, ok := byName[fakeprlctl.OwnerA]
	if !ok {
		t.Fatalf("the account %q the host reports is missing from GetUsers: %v", fakeprlctl.OwnerA, users)
	}
	if first.MNGSettings != "full" {
		t.Errorf("MNG_SETTINGS decoded as %q", first.MNGSettings)
	}
	if first.DefVMHome != "/Users/carlos/Parallels" {
		t.Errorf("DEF_VM_HOME decoded as %q", first.DefVMHome)
	}

	// The account running the service has to be answerable too: the capacity
	// snapshot asks for its VM home to measure the disk.
	home, err := env.Service.GetUserHome(env.Ctx, env.Login)
	if err != nil {
		t.Fatalf("GetUserHome(%s): %v", env.Login, err)
	}
	if home == "" {
		t.Errorf("the account running the service has no VM home")
	}

	home, err = env.Service.GetUserHome(env.Ctx, fakeprlctl.OwnerB)
	if err != nil {
		t.Fatalf("GetUserHome: %v", err)
	}
	if home != "/Users/Shared/Parallels" {
		t.Errorf("GetUserHome(shared) = %q", home)
	}
}

// TestNoCliMeansNotInstalled covers the degraded boot. On a Mac without
// Parallels, or before it is installed, the service must come up and say so
// rather than half-work against a missing binary.
func TestNoCliMeansNotInstalled(t *testing.T) {
	env := pdenv.Boot(t, pdenv.WithoutCli())

	if env.Service.FindPath() != "" {
		t.Fatalf("FindPath() = %q with no prlctl on PATH", env.Service.FindPath())
	}
	if env.Service.Installed() {
		t.Fatal("the service claims Parallels Desktop is installed without its CLI")
	}
	if _, err := env.Service.GetVms(env.Ctx, ""); err == nil {
		t.Error("GetVms succeeded without a CLI; callers rely on the error to fall back")
	}
}
