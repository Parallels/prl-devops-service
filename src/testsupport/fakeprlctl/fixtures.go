package fakeprlctl

import (
	"embed"
	"encoding/json"
	"fmt"

	"github.com/Parallels/prl-devops-service/models"
)

//go:embed testdata/*.json
var fixtures embed.FS

// Fixture returns one of the checked-in prlctl payloads (testdata/*).
//
// vm_full.json is the canonical full record as prlctl prints it for
// `prlctl list <id> -a -i --json`, including a hardware key the model does not
// know (tpm) so the Extras path stays exercised. The bulk list variant is
// produced by the fake itself because it differs only by omitting "Home".
func Fixture(name string) ([]byte, error) {
	raw, err := fixtures.ReadFile("testdata/" + name)
	if err != nil {
		return nil, fmt.Errorf("fakeprlctl: no fixture %q: %w", name, err)
	}
	return raw, nil
}

// mustFixture panics; only used for the built-in defaults.
func mustFixture(name string) []byte {
	raw, err := Fixture(name)
	if err != nil {
		panic(err)
	}
	return raw
}

// CanonicalVM decodes the canonical full VM record.
func CanonicalVM() models.ParallelsVM {
	var vm models.ParallelsVM
	if err := json.Unmarshal(mustFixture("vm_full.json"), &vm); err != nil {
		panic(fmt.Errorf("fakeprlctl: vm_full.json does not decode into models.ParallelsVM: %w", err))
	}
	return vm
}

// CanonicalVMRaw returns the canonical record's raw JSON, for wire-format
// assertions that must not go through the model.
func CanonicalVMRaw() []byte { return mustFixture("vm_full.json") }

// CanonicalSrvctlInfo, CanonicalLicense and CanonicalUsers are the prlsrvctl
// payloads the fake answers with unless a test overrides them.
func CanonicalSrvctlInfo() json.RawMessage {
	return json.RawMessage(mustFixture("prlsrvctl_info.json"))
}
func CanonicalLicense() json.RawMessage {
	return json.RawMessage(mustFixture("prlsrvctl_license.json"))
}
func CanonicalUsers() json.RawMessage { return json.RawMessage(mustFixture("prlsrvctl_users.json")) }

// The identity of the three seeded guests. Tests refer to them by these names
// rather than by literal uuid, so a change to the inventory is one edit.
const (
	UbuntuID  = "1E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C01"
	MacID     = "2E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C02"
	WindowsID = "3E4B0C1B-9B4F-4A3A-9F2E-6E1E0A0B7C03"

	UbuntuName  = "devops-it-ubuntu"
	MacName     = "devops-it-macos"
	WindowsName = "devops-it-windows"

	UbuntuIP = "10.211.55.12"

	// OwnerA and OwnerB are the two accounts the inventory is split between.
	OwnerA = "carlos"
	OwnerB = "shared"
)

// vmVariation customises the canonical record for one seeded VM.
type vmVariation struct {
	id     string
	name   string
	os     string
	state  string
	typ    string
	user   string
	home   string
	ip     string
	uptime string
}

// DefaultVMs is the inventory a fresh fake boots with: a running Ubuntu guest
// with an IP, a stopped macOS guest without one, and a paused Windows guest
// owned by a second account with a snapshot tree.
//
// Every name starts with the devops-it- prefix so a test that ever points the
// fake at a real host cannot touch anything it was not given.
func DefaultVMs() []VMRecord {
	variations := []vmVariation{
		{
			id: UbuntuID, name: UbuntuName,
			os: "ubuntu", state: "running", typ: "virtual machine", user: OwnerA,
			home: "/Users/carlos/Parallels/Ubuntu 24.04-1", ip: UbuntuIP,
			uptime: "01:23:45",
		},
		{
			id: MacID, name: MacName,
			os: "macosx", state: "stopped", typ: "APPLE_VZ_VM", user: OwnerA,
			home: "/Users/carlos/Parallels/macOS 15-2",
		},
		{
			id: WindowsID, name: WindowsName,
			os: "windows", state: "paused", typ: "virtual machine", user: OwnerB,
			home: "/Users/shared/Parallels/Windows 11-3",
		},
	}

	records := make([]VMRecord, 0, len(variations))
	for _, variation := range variations {
		vm := CanonicalVM()
		vm.ID = variation.id
		vm.Name = variation.name
		vm.OS = variation.os
		vm.State = variation.state
		vm.Type = variation.typ
		vm.User = variation.user
		vm.Uptime = variation.uptime
		vm.Home = variation.home
		if variation.home != "" {
			vm.HomePath = variation.home + "/config.pvs"
		} else {
			vm.HomePath = ""
		}
		vm.InternalIpAddress = variation.ip
		vm.IpStatus = ""
		vm.IpStatusDetail = ""
		vm.HostExternalIpAddress = ""
		if variation.ip != "" {
			vm.NetworkInformation.IPAddresses = []models.NetworkInformationIPAddress{
				{Type: "ipv4", IP: variation.ip},
			}
		} else {
			vm.NetworkInformation.IPAddresses = nil
		}
		record := VMRecord{VM: vm}
		if variation.state == "paused" {
			record.Snapshots = DefaultSnapshots()
		}
		records = append(records, record)
	}
	return records
}

// DefaultSnapshots is a small tree: base -> child, with child current, which is
// what unflattenVMSnapshots needs to prove it can rebuild a hierarchy.
func DefaultSnapshots() []models.VMSnapshot {
	return []models.VMSnapshot{
		{
			ID: "5A000000-0000-4000-8000-000000000001", Name: "base",
			Date: "2026-01-04 10:00:00", State: "stopped", Current: false, Parent: "",
		},
		{
			ID: "5A000000-0000-4000-8000-000000000002", Name: "after-update",
			Date: "2026-01-05 11:30:00", State: "stopped", Current: true,
			Parent: "5A000000-0000-4000-8000-000000000001",
		},
	}
}

// DefaultState is the state a fresh fake starts from.
func DefaultState() *State {
	state := NewState()
	state.VMs = DefaultVMs()
	state.SrvctlInfo = CanonicalSrvctlInfo()
	state.SrvctlLicense = CanonicalLicense()
	state.SrvctlUsers = CanonicalUsers()
	return state
}
