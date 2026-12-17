package fakeprlctl

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

func runSrvctl(argv []string) int {
	if len(argv) < 2 {
		fmt.Fprintln(os.Stderr, "fakeprlctl: prlsrvctl requires a command")
		return 2
	}
	rest := argv[2:]
	switch argv[1] {
	case "info":
		return cmdSrvInfo(argv, rest)
	case "user":
		return cmdSrvUsers(argv, rest)
	case "install-license":
		return cmdSimple(argv, rest, "license installed", flagValue(rest, "-k"))
	case "uninstall-license":
		return cmdSimple(argv, rest, "license uninstalled", "")
	case "deactivate-license":
		return cmdSimple(argv, rest, "license deactivated", "")
	case "web-portal":
		return cmdSimple(argv, rest, "signed in", "")
	case "set":
		return cmdSimple(argv, rest, "", "")
	default:
		fmt.Fprintf(os.Stderr, "fakeprlctl: unknown prlsrvctl command %q\n", argv[1])
		return 1
	}
}

func cmdSrvInfo(argv, rest []string) int {
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), false, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		if hasFlag(rest, "--license") {
			if len(state.SrvctlLicense) == 0 {
				stdout = string(CanonicalLicense())
				return nil
			}
			stdout = string(state.SrvctlLicense)
			return nil
		}
		if len(state.SrvctlInfo) == 0 {
			stdout = string(CanonicalSrvctlInfo())
			return nil
		}
		stdout = string(state.SrvctlInfo)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

func cmdSrvUsers(argv, rest []string) int {
	if len(rest) == 0 || rest[0] != "list" {
		fmt.Fprintf(os.Stderr, "fakeprlctl: unsupported prlsrvctl user invocation %v\n", rest)
		return 1
	}
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), false, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		if len(state.SrvctlUsers) == 0 {
			stdout = string(CanonicalUsers())
			return nil
		}
		stdout = string(state.SrvctlUsers)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

// cmdSimple answers the write-only prlsrvctl verbs. A scripted failure is
// still honoured, and the key (when given) is echoed so a test can assert the
// license reached the CLI without scraping the call log.
func cmdSimple(argv []string, rest []string, message string, key string) int {
	var stdout, stderr string
	exit := 0
	err := WithState(os.Getenv(EnvState), true, func(state *State) error {
		if script, ok := state.takeScript(argv); ok {
			stdout, stderr, exit = script.Stdout, script.Stderr, script.Exit
			return nil
		}
		if key != "" {
			var license map[string]interface{}
			if len(state.SrvctlLicense) > 0 {
				_ = json.Unmarshal(state.SrvctlLicense, &license)
			}
			if license == nil {
				license = map[string]interface{}{}
			}
			license["serial"] = key
			license["status"] = "ACTIVE"
			if raw, err := json.Marshal(license); err == nil {
				state.SrvctlLicense = raw
			}
		}
		stdout = message
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeprlctl: ", err)
		return 1
	}
	emit(stdout, stderr)
	return exit
}

// SetSrvctlOutput lets a test replace what prlsrvctl answers (test side).
// field is one of "info", "license" or "users".
func SetSrvctlOutput(statePath, field string, payload json.RawMessage) error {
	return WithState(statePath, true, func(state *State) error {
		switch strings.ToLower(field) {
		case "info":
			state.SrvctlInfo = payload
		case "license":
			state.SrvctlLicense = payload
		case "users":
			state.SrvctlUsers = payload
		default:
			return fmt.Errorf("fakeprlctl: unknown prlsrvctl output %q", field)
		}
		return nil
	})
}
