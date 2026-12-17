package fakeprlctl

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/models"
	"github.com/google/uuid"
)

// deviceName matches a prlctl device id (hdd0, cdrom1, net0, sound0, serial0, fdd0).
var deviceName = regexp.MustCompile(`^(hdd|cdrom|net|serial|sound|fdd)[0-9]+$`)

// snapshotIDLine is the sentence prlctl prints after creating a snapshot; the
// service pulls the id out of the first {…} group.
const snapshotIDLine = "The snapshot with id {%s} has been successfully created."

func runPrlctl(argv []string) int {
	verb := argv[1]
	rest := argv[2:]

	switch verb {
	case "--version", "-v", "version":
		fmt.Println(Version())
		return 0
	case "list":
		return cmdList(argv, rest)
	case "start", "stop", "suspend", "resume", "reset", "restart", "pause":
		return cmdState(argv, verb, rest)
	case "clone":
		return cmdClone(argv, rest)
	case "delete":
		return cmdRemove(argv, rest, "delete")
	case "unregister":
		return cmdRemove(argv, rest, "unregister")
	case "register":
		return cmdRegister(argv, rest)
	case "set":
		return cmdSet(argv, rest)
	case "pack", "unpack":
		return cmdPack(argv, rest, verb == "pack")
	case "reset-uptime", "install-tools", "archive", "unarchive", "encrypt", "decrypt":
		return cmdMachineVerb(argv, verb, rest)
	case "snapshot":
		return cmdSnapshot(argv, rest)
	case "snapshot-list":
		return cmdSnapshotList(argv, rest)
	case "snapshot-delete":
		return cmdSnapshotDelete(argv, rest)
	case "snapshot-switch":
		return cmdSnapshotSwitch(argv, rest)
	case "exec":
		return cmdExec(argv, rest)
	case "monitor-events":
		return cmdMonitorEvents(argv, rest)
	default:
		fmt.Fprintf(os.Stderr, "LIST-E00087: Unknown command %s\n", verb)
		return 1
	}
}

// Version is the string reported by `prlctl --version`.
func Version() string {
	state, err := LoadState(os.Getenv(EnvState))
	if err != nil || state.Version == "" {
		return DefaultVersion
	}
	return state.Version
}

// ── list ────────────────────────────────────────────────────────────────────

func cmdList(argv, rest []string) int {
	var id string
	statusOnly := false
	for _, arg := range rest {
		switch {
		case strings.HasPrefix(arg, "-"):
			if arg == "-f" {
				statusOnly = true
			}
		case id == "":
			id = arg
		}
	}

	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), false, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		if id != "" {
			record := state.FindVisible(id)
			if record == nil {
				stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
				exit = 1
				return nil
			}
			vms := []models.ParallelsVM{record.VM}
			if statusOnly {
				stdout = outFormat(statusOf(vms))
			} else {
				stdout = outFormat(vms)
			}
			return nil
		}
		mine := state.VisibleVMs()
		vms := make([]models.ParallelsVM, 0, len(mine))
		for _, record := range mine {
			vms = append(vms, record.VM)
		}
		if statusOnly {
			stdout = outFormat(statusOf(vms))
			return nil
		}
		if state.Options.BulkOmitsHome {
			// Parallels Desktop leaves "Home" out of the bulk list; the
			// service's patch engine exists because of it, so the fake keeps
			// the bug.
			for i := range vms {
				vms[i].Home = ""
				vms[i].HomePath = ""
			}
		}
		stdout = outFormat(vms)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

func statusOf(vms []models.ParallelsVM) []models.VirtualMachineStatus {
	out := make([]models.VirtualMachineStatus, 0, len(vms))
	for _, vm := range vms {
		out = append(out, models.VirtualMachineStatus{
			UUID:         vm.ID,
			Status:       vm.State,
			IPConfigured: vm.InternalIpAddress,
			Name:         vm.Name,
		})
	}
	return out
}

// ── state transitions ───────────────────────────────────────────────────────

func cmdState(argv []string, verb string, rest []string) int {
	id := firstPositional(rest)
	if id == "" {
		fmt.Fprintln(os.Stderr, "LIST-E00091: A virtual machine name or ID is required")
		return 1
	}
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		record := state.FindVisible(id)
		if record == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		current := strings.ToLower(record.VM.State)
		if state.Options.RejectBadTransitions {
			if problem := transitionProblem(verb, current); problem != "" {
				stderr = problem + "\n"
				exit = 1
				return nil
			}
		}
		switch verb {
		case "start", "resume":
			record.VM.State = "running"
			if record.VM.Uptime == "" {
				record.VM.Uptime = "00:00:02"
			}
		case "stop":
			record.VM.State = "stopped"
			record.VM.Uptime = ""
		case "pause":
			record.VM.State = "paused"
		case "suspend":
			record.VM.State = "suspended"
		case "reset", "restart":
			record.VM.State = "running"
			record.VM.Uptime = "00:00:01"
		}
		if state.Options.EchoEvents {
			queueStateEcho(state, record.VM.ID, record.VM.State)
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

// transitionProblem mirrors the errors prlctl itself raises for a transition
// the current state does not allow.
func transitionProblem(verb, current string) string {
	switch verb {
	case "start":
		if current == "running" {
			return "ERR Can't start the VM: The virtual machine is already started."
		}
		if current != "stopped" {
			return "ERR Can't start the VM: The virtual machine is not stopped."
		}
	case "stop":
		if current == "stopped" {
			return "ERR Can't stop the VM: The virtual machine is not running."
		}
	case "pause", "suspend":
		if current != "running" {
			return "ERR Can't " + verb + " the VM: The virtual machine is not running."
		}
	case "resume":
		if current != "paused" && current != "suspended" {
			return "ERR Can't resume the VM: The virtual machine is not paused or suspended."
		}
	case "reset", "restart":
		if current == "stopped" {
			return "ERR Can't " + verb + " the VM: The virtual machine is not running."
		}
	}
	return ""
}

func queueStateEcho(state *State, vmID, newState string) {
	state.echoEvent(models.ParallelsServiceEvent{
		Timestamp:      time.Now().UTC().Format("2006-01-02 15:04:05"),
		VMID:           vmID,
		EventName:      "vm_state_changed",
		AdditionalInfo: &models.AdditionalInfo{VmStateName: newState},
	})
}

func (s *State) echoEvent(event models.ParallelsServiceEvent) {
	path := os.Getenv(EnvEvents)
	if path == "" {
		return
	}
	// A real hypervisor reports an event to the monitor of the account that
	// owns the VM, so the echo is stamped with whoever ran this command.
	_ = QueueEvent(path, os.Getenv(EnvUser), event)
}

// ── clone / register / remove ───────────────────────────────────────────────

func cmdClone(argv, rest []string) int {
	id := firstPositional(rest)
	name := strings.Trim(flagValue(rest, "--name"), `"`)
	dst := flagValue(rest, "--dst")
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		record := state.FindVisible(id)
		if record == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		clone := record.VM
		clone.ID = uuid.New().String()
		if name != "" {
			clone.Name = name
		} else {
			clone.Name = record.VM.Name + "-clone"
		}
		if dst != "" {
			clone.Home = dst
			clone.HomePath = dst + "/config.pvs"
		}
		clone.State = "stopped"
		clone.Uptime = ""
		state.VMs = append(state.VMs, VMRecord{VM: clone})
		stdout = fmt.Sprintf("Clone  (PrlOpResult): Clone VM %s -> %s\n", record.VM.ID, clone.ID)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

func cmdRemove(argv, rest []string, verb string) int {
	id := firstPositional(rest)
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		if state.FindVisible(id) == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		state.RemoveVM(id)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

func cmdRegister(argv, rest []string) int {
	path := firstPositional(rest)
	newUUID := flagValue(rest, "--uuid")
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		if path == "" {
			stderr = "LIST-E00091: A .pvm directory is required\n"
			exit = 1
			return nil
		}
		id := newUUID
		if id == "" {
			id = uuid.New().String()
		}
		name := strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".pvm")
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		user := os.Getenv(EnvUser)
		vm := models.ParallelsVM{
			ID:          id,
			Name:        name,
			State:       "stopped",
			Type:        "virtual machine",
			User:        user,
			Home:        strings.TrimSuffix(path, "/"),
			Description: "registered by fakeprlctl",
		}
		vm.HomePath = vm.Home + "/config.pvs"
		state.VMs = append(state.VMs, VMRecord{VM: vm})
		stdout = fmt.Sprintf("INFO - Register succeed\n")
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

func cmdPack(argv, rest []string, pack bool) int {
	id := firstPositional(rest)
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		record := state.FindVisible(id)
		if record == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		record.Packed = pack
		if pack {
			record.VM.Template = "yes"
			record.VM.Security.Packed = "yes"
		} else {
			record.VM.Template = ""
			record.VM.Security.Packed = ""
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

// cmdMachineVerb handles the machine-level verbs ConfigureVm can reach through
// the "machine" group (and the "cmd" escape hatch). They change one observable
// thing each, so an integration test can tell whether the service asked for the
// operation it meant.
func cmdMachineVerb(argv []string, verb string, rest []string) int {
	id := firstPositional(rest)
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		record := state.FindVisible(id)
		if record == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		switch verb {
		case "reset-uptime":
			record.VM.Uptime = ""
		case "install-tools":
			record.VM.GuestTools.State = "installing"
		case "archive", "unarchive":
			record.VM.Security.Archived = "no"
			if verb == "archive" {
				record.VM.Security.Archived = "yes"
			}
		case "encrypt", "decrypt":
			record.VM.Security.Encrypted = "no"
			if verb == "encrypt" {
				record.VM.Security.Encrypted = "yes"
			}
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

// ── set ─────────────────────────────────────────────────────────────────────

func cmdSet(argv, rest []string) int {
	if len(rest) == 0 {
		fmt.Fprintln(os.Stderr, "LIST-E00091: A virtual machine name or ID is required")
		return 1
	}
	id := rest[0]
	flags := rest[1:]
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		record := state.FindVisible(id)
		if record == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		if unknown := unknownSetFlag(flags); unknown != "" {
			stderr = fmt.Sprintf("LIST-E00093: Unknown option %s\n", unknown)
			exit = 1
			return nil
		}
		applySetFlags(record, flags)
		if state.Options.EchoEvents {
			state.echoEvent(models.ParallelsServiceEvent{
				Timestamp: time.Now().UTC().Format("2006-01-02 15:04:05"),
				VMID:      record.VM.ID,
				EventName: "vm_config_changed",
			})
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

// setFlags is the whitelist of options the fake understands. Anything outside
// it makes the fake fail the way prlctl does, so a typo in the service's
// argument builder cannot pass unnoticed.
var setFlags = map[string]bool{
	"--name": true, "--description": true,
	"--cpus": true, "--cpu-type": true, "--memsize": true,
	"--device-bootorder": true, "--efi-secure-boot": true,
	"--select-boot-device": true, "--external-boot-device": true, "--bios-type": true,
	"--device-set": true, "--device-add": true, "--device-del": true,
	"--image": true, "--port": true, "--mac": true, "--type": true, "--card": true,
	"--enable": true, "--disable": true, "--state": true, "--ctls-vtx": true,
	"--shf-host-add": true, "--shf-host-set": true, "--shf-host-del": true,
	"--shf-host-enable": true, "--shf-host-disable": true, "--shared-profile": true,
	"--path": true, "--enabled": true,
	"--rosetta-linux": true,
	"--time-sync":     true, "--time-sync-smart-mode": true,
	"--disable-timezone-sync": true, "--time-sync-interval": true,
	"--nested-virt": true, "--longer-battery-life": true, "--auto-compress": true,
	"--faster-vm": true, "--hw-excl": true, "--ex-ioapic": true, "--accl": true,
	"--cpu-mode": true, "--memory-quot": true, "--video-size": true, "--three-d-accel": true,
	"--smartmouse": true, "--smooth-scrolling": true, "--keyboard-opt-mode": true,
	"--share-point": true, "--share-apps": true, "--share-profile": true,
	"--on-shutdown": true, "--on-window-close": true, "--autostart": true, "--autostop": true,
	"--startup-view": true, "--undo-disks": true, "--pause-idle": true,
	"--guest-tools-behavior": true, "--update-guest-tools": true,
}

func unknownSetFlag(flags []string) string {
	for _, flag := range flags {
		name := flag
		if i := strings.Index(flag, "="); i >= 0 {
			name = flag[:i]
		}
		if strings.HasPrefix(name, "-") && !setFlags[name] {
			return name
		}
	}
	return ""
}

func applySetFlags(record *VMRecord, flags []string) {
	vm := &record.VM
	for i := 0; i < len(flags); i++ {
		flag := flags[i]
		value := ""
		if i+1 < len(flags) && !strings.HasPrefix(flags[i+1], "-") {
			value = flags[i+1]
		}
		switch flag {
		case "--name":
			vm.Name = strings.Trim(value, `"`)
		case "--description":
			vm.Description = strings.Trim(value, `"`)
		case "--cpus":
			if value == "auto" {
				vm.Hardware.CPU.Auto = "true"
			} else if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				vm.Hardware.CPU.Cpus = n
				vm.Hardware.CPU.Auto = "false"
			}
		case "--cpu-type":
			vm.Hardware.CPU.Type = value
		case "--cpu-mode":
			vm.Hardware.CPU.Mode = value
		case "--accl":
			vm.Hardware.CPU.Accl = value
		case "--memsize":
			vm.Hardware.Memory.Size = value
			if value == "auto" {
				vm.Hardware.Memory.Auto = "true"
			} else {
				vm.Hardware.Memory.Auto = "false"
			}
		case "--memory-quot":
			vm.Hardware.MemoryQuota.Auto = value
		case "--device-bootorder":
			vm.BootOrder = value
		case "--bios-type":
			vm.BIOSType = value
		case "--efi-secure-boot":
			vm.EFISecureBoot = value
		case "--select-boot-device":
			vm.AllowSelectBootDevice = value
		case "--external-boot-device":
			vm.ExternalBootDevice = value
		case "--rosetta-linux":
			vm.Advanced.RosettaLinux = value
		case "--nested-virt":
			vm.Optimization.NestedVirtualization = value
		case "--faster-vm":
			vm.Optimization.FasterVirtualMachine = value
		case "--longer-battery-life":
			vm.Optimization.LongerBatteryLife = value
		case "--auto-compress":
			vm.Optimization.AutoCompressVirtualDisks = value
		case "--time-sync":
			vm.TimeSynchronization.Enabled = value == "on" || value == "true"
		case "--time-sync-smart-mode":
			vm.TimeSynchronization.SmartMode = value
		case "--disable-timezone-sync":
			vm.TimeSynchronization.TimezoneSynchronizationDisabled = value
		case "--time-sync-interval":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				vm.TimeSynchronization.IntervalInSeconds = n
			}
		case "--autostart":
			vm.StartupAndShutdown.Autostart = value
		case "--autostop":
			vm.StartupAndShutdown.Autostop = value
		case "--on-shutdown":
			vm.StartupAndShutdown.OnShutdown = value
		case "--on-window-close":
			vm.StartupAndShutdown.OnWindowClose = value
		case "--startup-view":
			vm.StartupAndShutdown.StartupView = value
		case "--device-set":
			applyDeviceSet(record, value, flags[i+1:])
		case "--device-add":
			applyDeviceAdd(record, value, flags[i+1:])
		case "--device-del":
			applyDeviceDel(record, value)
		case "--shf-host-add", "--shf-host-set":
			if vm.HostSharedFolders == nil {
				vm.HostSharedFolders = map[string]interface{}{}
			}
			if value != "" {
				vm.HostSharedFolders[value] = map[string]interface{}{"enabled": "true"}
			}
		case "--shf-host-del":
			if vm.HostSharedFolders != nil {
				delete(vm.HostSharedFolders, value)
			}
		}
	}
}

// deviceFlagsOf collects the option/flag pairs that follow --device-set <name>
// or --device-add <type> up to the next device option.
func applyDeviceSet(record *VMRecord, name string, tail []string) {
	if !deviceName.MatchString(name) {
		return
	}
	vm := &record.VM
	enabled := ""
	for i := 0; i < len(tail); i++ {
		switch tail[i] {
		case "--enable":
			enabled = "true"
		case "--disable":
			enabled = "false"
		}
	}
	switch {
	case strings.HasPrefix(name, "net"):
		if vm.Hardware.Nets == nil {
			vm.Hardware.Nets = map[string]models.Net{}
		}
		net := vm.Hardware.Nets[name]
		net.Enabled = enabled != "false"
		if mac := flagValue(tail, "--mac"); mac != "" {
			net.MAC = newMac(mac)
		}
		if t := flagValue(tail, "--type"); t != "" {
			net.Type = t
		}
		if c := flagValue(tail, "--card"); c != "" {
			net.Card = c
		}
		vm.Hardware.Nets[name] = net
	case strings.HasPrefix(name, "hdd"):
		if vm.Hardware.Hdds == nil {
			vm.Hardware.Hdds = map[string]models.Hdd{}
		}
		hdd := vm.Hardware.Hdds[name]
		hdd.Enabled = enabled != "false"
		if image := flagValue(tail, "--image"); image != "" {
			hdd.Image = image
		}
		if port := flagValue(tail, "--port"); port != "" {
			hdd.Port = port
		}
		if t := flagValue(tail, "--type"); t != "" {
			hdd.Type = t
		}
		if st := flagValue(tail, "--state"); st != "" {
			hdd.State = st
		}
		vm.Hardware.Hdds[name] = hdd
	case strings.HasPrefix(name, "cdrom"):
		if vm.Hardware.CdRoms == nil {
			vm.Hardware.CdRoms = map[string]models.Cdrom{}
		}
		cdrom := vm.Hardware.CdRoms[name]
		cdrom.Enabled = enabled != "false"
		if image := flagValue(tail, "--image"); image != "" {
			cdrom.Image = image
		}
		if port := flagValue(tail, "--port"); port != "" {
			cdrom.Port = port
		}
		if st := flagValue(tail, "--state"); st != "" {
			cdrom.State = st
		}
		vm.Hardware.CdRoms[name] = cdrom
	case strings.HasPrefix(name, "sound"):
		if vm.Hardware.Sounds == nil {
			vm.Hardware.Sounds = map[string]models.Sound{}
		}
		sound := vm.Hardware.Sounds[name]
		sound.Enabled = enabled != "false"
		if out := flagValue(tail, "--output"); out != "" {
			sound.Output = out
		}
		if m := flagValue(tail, "--mixer"); m != "" {
			sound.Mixer = m
		}
		vm.Hardware.Sounds[name] = sound
	case strings.HasPrefix(name, "serial"):
		if vm.Hardware.Serials == nil {
			vm.Hardware.Serials = map[string]models.SerialPort{}
		}
		serial := vm.Hardware.Serials[name]
		serial.Enabled = enabled != "false"
		if out := flagValue(tail, "--output"); out != "" {
			serial.Output = out
		}
		vm.Hardware.Serials[name] = serial
	}
}

func applyDeviceAdd(record *VMRecord, kind string, tail []string) {
	vm := &record.VM
	switch kind {
	case "hdd":
		if vm.Hardware.Hdds == nil {
			vm.Hardware.Hdds = map[string]models.Hdd{}
		}
		vm.Hardware.Hdds[nextFreeName(vm.Hardware.Hdds, "hdd")] = models.Hdd{
			Enabled: true, Port: "sata:9", Image: flagValue(tail, "--image"), Type: "expanded",
			Size: "1024Mb", OnlineCompact: "on", State: "disconnected",
		}
	case "cdrom":
		if vm.Hardware.CdRoms == nil {
			vm.Hardware.CdRoms = map[string]models.Cdrom{}
		}
		vm.Hardware.CdRoms[nextFreeName(vm.Hardware.CdRoms, "cdrom")] = models.Cdrom{
			Enabled: true, Port: "sata:9", Image: flagValue(tail, "--image"), State: "disconnected",
		}
	case "net":
		if vm.Hardware.Nets == nil {
			vm.Hardware.Nets = map[string]models.Net{}
		}
		vm.Hardware.Nets[nextFreeName(vm.Hardware.Nets, "net")] = models.Net{
			Enabled: true, Type: flagOr(flagValue(tail, "--type"), "shared"),
			MAC: newMac("auto"), Card: flagOr(flagValue(tail, "--card"), "e1000"),
		}
	case "sound":
		if vm.Hardware.Sounds == nil {
			vm.Hardware.Sounds = map[string]models.Sound{}
		}
		vm.Hardware.Sounds[nextFreeName(vm.Hardware.Sounds, "sound")] = models.Sound{
			Enabled: true, Output: "Default", Mixer: "Default",
		}
	case "serial":
		if vm.Hardware.Serials == nil {
			vm.Hardware.Serials = map[string]models.SerialPort{}
		}
		vm.Hardware.Serials[nextFreeName(vm.Hardware.Serials, "serial")] = models.SerialPort{
			Enabled: true, Output: flagValue(tail, "--output"), State: "disconnected",
		}
	case "fdd":
		if vm.Hardware.Fdds == nil {
			vm.Hardware.Fdds = map[string]models.Fdd{}
		}
		vm.Hardware.Fdds[nextFreeName(vm.Hardware.Fdds, "fdd")] = models.Fdd{
			Enabled: true, Image: flagValue(tail, "--image"),
		}
	}
}

func applyDeviceDel(record *VMRecord, name string) {
	vm := &record.VM
	switch {
	case strings.HasPrefix(name, "hdd"):
		delete(vm.Hardware.Hdds, name)
	case strings.HasPrefix(name, "cdrom"):
		delete(vm.Hardware.CdRoms, name)
	case strings.HasPrefix(name, "net"):
		delete(vm.Hardware.Nets, name)
	case strings.HasPrefix(name, "sound"):
		delete(vm.Hardware.Sounds, name)
	case strings.HasPrefix(name, "serial"):
		delete(vm.Hardware.Serials, name)
	case strings.HasPrefix(name, "fdd"):
		delete(vm.Hardware.Fdds, name)
	}
}

// deviceIndex splits a prlctl device key into its prefix and index.
var deviceIndex = regexp.MustCompile(`^([a-z]+)([0-9]+)$`)

// nextFreeName returns the next unused "<prefix><n>" device key, the way
// prlctl numbers a device added with --device-add.
func nextFreeName[T any](existing map[string]T, prefix string) string {
	highest := -1
	for key := range existing {
		match := deviceIndex.FindStringSubmatch(key)
		if match == nil || match[1] != prefix {
			continue
		}
		if n, err := strconv.Atoi(match[2]); err == nil && n > highest {
			highest = n
		}
	}
	return fmt.Sprintf("%s%d", prefix, highest+1)
}

func newMac(requested string) string {
	if requested != "" && requested != "auto" {
		return strings.ToUpper(strings.ReplaceAll(requested, ":", ""))
	}
	return fmt.Sprintf("001C42%06X", time.Now().UnixNano()&0xFFFFFF)
}

// ── exec ────────────────────────────────────────────────────────────────────

func cmdExec(argv, rest []string) int {
	if len(rest) == 0 {
		fmt.Fprintln(os.Stderr, "LIST-E00091: A virtual machine name or ID is required")
		return 1
	}
	id := rest[0]
	// Skip prlctl's own options; the remaining tokens are the guest command.
	guest := []string{}
	for i := 1; i < len(rest); i++ {
		switch rest[i] {
		case "--user", "--password", "--exec-timeout":
			i++
		default:
			if !strings.HasPrefix(rest[i], "-") {
				guest = append(guest, rest[i])
			}
		}
	}
	command := strings.Join(guest, " ")

	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), false, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		record := state.FindVisible(id)
		if record == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		if result, ok := record.Exec[command]; ok {
			stdout, stderr, exit = result.Stdout, result.Stderr, result.Exit
			return nil
		}
		if strings.HasPrefix(command, "ipconfig getifaddr ") {
			if record.VM.InternalIpAddress != "" {
				stdout = record.VM.InternalIpAddress + "\n"
				return nil
			}
			stderr = "command failed (The read operation timed out)\n"
			exit = 1
			return nil
		}
		stderr = fmt.Sprintf("EXP-E00010: Unable to execute %q in the guest\n", command)
		exit = 1
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

// ── snapshots ───────────────────────────────────────────────────────────────

func cmdSnapshot(argv, rest []string) int {
	id := firstPositional(rest)
	name := flagValue(rest, "-n")
	description := flagValue(rest, "-d")
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		record := state.FindVisible(id)
		if record == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		if name == "" {
			name = "Snapshot " + time.Now().UTC().Format("2006-01-02 15:04:05")
		}
		parent := ""
		for _, existing := range record.Snapshots {
			if existing.Current {
				parent = existing.ID
				break
			}
		}
		for i := range record.Snapshots {
			record.Snapshots[i].Current = false
		}
		created := models.VMSnapshot{
			ID:      uuid.New().String(),
			Name:    name,
			Date:    time.Now().UTC().Format("2006-01-02 15:04:05"),
			State:   record.VM.State,
			Current: true,
			Parent:  parent,
		}
		// prlctl keeps no description in the snapshot JSON; -d only shows up in
		// the name it derives, so the fake records it there to stay comparable.
		if description != "" && flagValue(rest, "-n") == "" {
			created.Name = description
		}
		record.Snapshots = append(record.Snapshots, created)
		if state.Options.EchoEvents {
			state.echoEvent(models.ParallelsServiceEvent{
				Timestamp: time.Now().UTC().Format("2006-01-02 15:04:05"),
				VMID:      record.VM.ID,
				EventName: "vm_snapshots_tree_changed",
			})
		}
		stdout = fmt.Sprintf(snapshotIDLine, created.ID)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

func cmdSnapshotList(argv, rest []string) int {
	id := firstPositional(rest)
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), false, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		record := state.FindVisible(id)
		if record == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		// prlctl keys the map by the braced uuid; the service trims the braces.
		out := map[string]map[string]interface{}{}
		for _, snapshot := range record.Snapshots {
			out["{"+snapshot.ID+"}"] = map[string]interface{}{
				"name":    snapshot.Name,
				"date":    snapshot.Date,
				"state":   snapshot.State,
				"current": snapshot.Current,
				"parent":  snapshot.Parent,
			}
		}
		stdout = outFormat(out)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

func cmdSnapshotDelete(argv, rest []string) int {
	id := firstPositional(rest)
	snapshotID := flagValue(rest, "--id")
	withChildren := hasFlag(rest, "-c")
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		record := state.FindVisible(id)
		if record == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		keep := make([]models.VMSnapshot, 0, len(record.Snapshots))
		for _, snapshot := range record.Snapshots {
			if snapshot.ID == snapshotID || (withChildren && snapshot.Parent == snapshotID) {
				continue
			}
			keep = append(keep, snapshot)
		}
		record.Snapshots = keep
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

func cmdSnapshotSwitch(argv, rest []string) int {
	id := firstPositional(rest)
	snapshotID := flagValue(rest, "--id")
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		record := state.FindVisible(id)
		if record == nil {
			stderr = fmt.Sprintf("LIST-E00152: Unable to find the virtual machine %s\n", id)
			exit = 1
			return nil
		}
		found := false
		for i := range record.Snapshots {
			record.Snapshots[i].Current = record.Snapshots[i].ID == snapshotID
			if record.Snapshots[i].Current {
				found = true
			}
		}
		if !found {
			stderr = fmt.Sprintf("SNAP-E00012: Snapshot %s not found\n", snapshotID)
			exit = 1
			return nil
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

// ── argv helpers ────────────────────────────────────────────────────────────

func firstPositional(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			if !strings.Contains(arg, "=") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
			continue
		}
		return arg
	}
	return ""
}

func flagValue(args []string, name string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == name && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], name+"=") {
			return strings.TrimPrefix(args[i], name+"=")
		}
	}
	return ""
}

func hasFlag(args []string, name string) bool {
	for _, arg := range args {
		if arg == name {
			return true
		}
	}
	return false
}

func flagOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func emit(stdout, stderr string) {
	if stdout != "" {
		fmt.Print(stdout)
		if !strings.HasSuffix(stdout, "\n") {
			fmt.Println()
		}
	}
	if stderr != "" {
		fmt.Fprint(os.Stderr, stderr)
	}
}
