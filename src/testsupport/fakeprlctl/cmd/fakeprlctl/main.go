// Command fakeprlctl is the fake Parallels Desktop command line that the prlctl
// integration suite runs the service against — and the installer for using it by
// hand.
//
// It has two modes, told apart by PRLCTL_FAKE_ROLE. With the role set (the shims
// installed by this program set it) the process *is* the fake CLI: it reads the
// JSON state file, answers as prlctl or prlsrvctl would, and appends the call to
// the log. Without it, the program installs a sandbox and prints the environment
// a DevOps host needs to run against that sandbox, so a developer can drive the
// real service, with its real command construction and its real parsing, on a
// machine without Parallels Desktop:
//
//	go build -o out/fakeprlctl ./testsupport/fakeprlctl/cmd/fakeprlctl
//	eval "$(out/fakeprlctl)"
//	prldevops host --verbose
//
// The printed block is valid shell; anything readable by a human goes to stderr,
// so `eval $(fakeprlctl)` works.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/Parallels/prl-devops-service/testsupport/fakeprlctl"
)

func main() {
	// Role mode: the shim exec'd us as prlctl, prlsrvctl, sudo or curl.
	if role := os.Getenv(fakeprlctl.EnvRole); role != "" {
		fakeprlctl.Dispatch()
		return
	}
	install()
}

func install() {
	var (
		binDir    = flag.String("dir", "", "directory for the shims and the state (default: a fresh sandbox)")
		stateFile = flag.String("state", "", "JSON hypervisor state to install instead of the seeded inventory")
		user      = flag.String("user", "", "account whose VMs the fake should report (default: $USER)")
	)
	flag.Parse()

	dir := *binDir
	if dir == "" {
		sandbox, err := fakeprlctl.MkSandbox("manual")
		if err != nil {
			fail("cannot create the sandbox: %v", err)
		}
		dir = sandbox
	}

	state := fakeprlctl.DefaultState()
	if *stateFile != "" {
		loaded, err := fakeprlctl.LoadState(*stateFile)
		if err != nil {
			fail("cannot read %s: %v", *stateFile, err)
		}
		state = loaded
	}
	if err := fakeprlctl.Install(dir, state); err != nil {
		fail("cannot install the fake into %s: %v", dir, err)
	}
	// The service stats a VM's config.pvs before it reaches prlctl, so the
	// inventory has to exist on disk too.
	if err := fakeprlctl.MaterialiseHomes(fakeprlctl.StatePath(dir), dir); err != nil {
		fail("cannot materialise the VM bundles: %v", err)
	}

	executable, err := os.Executable()
	if err != nil {
		fail("cannot resolve this binary: %v", err)
	}
	environment, err := fakeprlctl.Env(dir, executable)
	if err != nil {
		fail("cannot build the fake environment: %v", err)
	}
	if *user != "" {
		environment = append(environment, fakeprlctl.EnvUser+"="+*user)
	}

	fmt.Fprintf(os.Stderr, "fake prlctl installed in %s\n", dir)
	fmt.Fprintf(os.Stderr, "  state: %s\n", fakeprlctl.StatePath(dir))
	fmt.Fprintf(os.Stderr, "  calls: %s (every prlctl and prlsrvctl invocation lands here)\n", fakeprlctl.CallsPath(dir))
	fmt.Fprintf(os.Stderr, "  stop pretending afterwards: unset PATH entry %s\n", dir)
	for _, entry := range environment {
		key, value, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		fmt.Printf("export %s=%q\n", key, value)
	}
	fmt.Printf("export PATH=%q:$PATH\n", dir)
}

func fail(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "fakeprlctl: "+format+"\n", args...)
	os.Exit(1)
}
