package fakeprlctl

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Parallels/prl-devops-service/models"
)

// MaterialiseHomes gives every VM in the inventory a directory on disk, the way
// a real registration does: prlctl keeps config.pvs in the VM's Home, and parts
// of the service stat that file (cloning, renaming, deleting) before it will
// talk to the CLI at all.
//
// Home and HomePath are rewritten to live under root, so a test never reads or
// writes a real Parallels folder; root is normally the sandbox directory, which
// the harness already removes afterwards.
func MaterialiseHomes(statePath, root string) error {
	return WithState(statePath, true, func(state *State) error {
		for i := range state.VMs {
			record := &state.VMs[i]
			dir := filepath.Join(root, "vms", sanitizePrefix(record.VM.Name))
			record.VM.Home = dir
			record.VM.HomePath = filepath.Join(dir, "config.pvs")
			if err := writeBundle(dir, record.VM.Name); err != nil {
				return err
			}
		}
		return nil
	})
}

// AddVMOnDisk adds a VM and gives it the directory a registered VM would have.
func AddVMOnDisk(statePath, root string, record VMRecord) error {
	if err := AddVM(statePath, record); err != nil {
		return err
	}
	return WithState(statePath, true, func(state *State) error {
		found := state.FindVM(record.VM.ID)
		if found == nil {
			return fmt.Errorf("fakeprlctl: %s is not in the inventory", record.VM.ID)
		}
		dir := filepath.Join(root, "vms", sanitizePrefix(found.VM.Name))
		found.VM.Home = dir
		found.VM.HomePath = filepath.Join(dir, "config.pvs")
		return writeBundle(dir, found.VM.Name)
	})
}

func writeBundle(dir, name string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	config := []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<_parallel_server version=\"1.0\"/>\n")
	if err := os.WriteFile(filepath.Join(dir, "config.pvs"), config, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name+".pvm"), []byte("PVM Bundle\n"), 0o600)
}

// EnsureParallelsUser makes the host report an extra Parallels Desktop account in
// `prlsrvctl user list`, with the VM home a real account has.
//
// The service reads that list to answer "where does this user keep its machines"
// (GetUserHome, and through it the disk-space figure of the capacity snapshot),
// and it fails for an account the hypervisor has never heard of. A suite that
// boots under whatever account the machine happens to have therefore has to
// register that account, the way installing Parallels would.
func EnsureParallelsUser(statePath, username, defVMHome string) error {
	if username == "" {
		return fmt.Errorf("fakeprlctl: EnsureParallelsUser needs a username")
	}
	return WithState(statePath, true, func(state *State) error {
		users := []models.ParallelsDesktopUser{}
		if len(state.SrvctlUsers) > 0 {
			if err := json.Unmarshal(state.SrvctlUsers, &users); err != nil {
				return fmt.Errorf("fakeprlctl: the user list is not a models.ParallelsDesktopUser array: %w", err)
			}
		} else if err := json.Unmarshal(CanonicalUsers(), &users); err != nil {
			return fmt.Errorf("fakeprlctl: the checked-in user list does not decode: %w", err)
		}
		for _, user := range users {
			if strings.EqualFold(strings.Split(user.Name, "@")[0], username) {
				return nil
			}
		}
		if defVMHome != "" {
			if err := os.MkdirAll(defVMHome, 0o755); err != nil {
				return err
			}
		}
		users = append(users, models.ParallelsDesktopUser{
			Name:        username,
			MNGSettings: "MANAGED",
			DefVMHome:   defVMHome,
		})
		raw, err := json.Marshal(users)
		if err != nil {
			return err
		}
		state.SrvctlUsers = raw
		return nil
	})
}
