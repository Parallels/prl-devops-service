package fakeprlctl

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// EnvExternalIP makes the fake answer the host's external-IP probe (system
// service runs `curl --fail --silent ... https://ifconfig.me/ip`).
const EnvExternalIP = "PRLCTL_FAKE_EXTERNAL_IP"

// DefaultExternalIP is TEST-NET-3 (RFC 5737): routable-looking, never real.
const DefaultExternalIP = "203.0.113.10"

// shims are written into the bin dir and prepended to PATH. Each one re-executes
// the test binary (PRLCTL_FAKE_BIN) tagged with its role, so the fake is the
// consumer's own process: no build step, nothing to keep in sync, and the
// service resolves it through the same `which prlctl` it uses in production.
var shims = map[string]string{
	"prlctl": `#!/bin/sh
export PRLCTL_FAKE_ROLE=prlctl
[ -x "$PRLCTL_FAKE_BIN" ] || { echo "fakeprlctl: PRLCTL_FAKE_BIN is not executable" >&2; exit 2; }
exec "$PRLCTL_FAKE_BIN" "$@"
`,
	"prlsrvctl": `#!/bin/sh
export PRLCTL_FAKE_ROLE=prlsrvctl
[ -x "$PRLCTL_FAKE_BIN" ] || { echo "fakeprlctl: PRLCTL_FAKE_BIN is not executable" >&2; exit 2; }
exec "$PRLCTL_FAKE_BIN" "$@"
`,
	// The service only prefixes `sudo -u <user>` when it runs as root; the shim
	// keeps that per-user distinction (host service runs as root) without
	// needing privileges, and swallows the cosmetic sudo calls the installer
	// makes (chflags/xattr/chown/inittool).
	"sudo": `#!/bin/sh
if [ "$1" = "-u" ]; then
  export FAKE_PRLCTL_USER="$2"
  shift 2
fi
case "$1" in
  */prlctl|prlctl)     export PRLCTL_FAKE_ROLE=prlctl; shift; exec "$PRLCTL_FAKE_BIN" "$@" ;;
  */prlsrvctl|prlsrvctl) export PRLCTL_FAKE_ROLE=prlsrvctl; shift; exec "$PRLCTL_FAKE_BIN" "$@" ;;
  *) exit 0 ;;
esac
`,
	// The host service resolves its external IP with curl (falling back to
	// wget); answering it keeps tests off the network and makes
	// host_external_ip_address assertable.
	"curl": `#!/bin/sh
case "$*" in
  *ifconfig.me*) printf '%s\n' "${PRLCTL_FAKE_EXTERNAL_IP:-` + DefaultExternalIP + `}"; exit 0 ;;
esac
[ -x /usr/bin/curl ] || exit 0
exec /usr/bin/curl "$@"
`,
	"wget": `#!/bin/sh
case "$*" in
  *ifconfig.me*) printf '%s\n' "${PRLCTL_FAKE_EXTERNAL_IP:-` + DefaultExternalIP + `}"; exit 0 ;;
esac
[ -x /usr/bin/wget ] || exit 0
exec /usr/bin/wget "$@"
`,
}

// EnvSandboxRoot overrides where the fake installs its bin dir.
const EnvSandboxRoot = "PRLCTL_FAKE_ROOT"

// SandboxRoot is where fake installs are created.
//
// Deliberately inside the repository and not os.TempDir(): on the Linux
// runners used here /tmp is mounted noexec, so a shim written there cannot be
// executed at all (exit 126). The go toolchain is pointed at the same tree
// through GOTMPDIR so test binaries are executable too.
func SandboxRoot() string {
	if configured := os.Getenv(EnvSandboxRoot); configured != "" {
		return configured
	}
	// Follow the go toolchain when it is pointed at the repository's own
	// scratch tree (see the test-prlctl targets in the Makefile).
	if gotmp := os.Getenv("GOTMPDIR"); gotmp != "" {
		return filepath.Join(gotmp, "pdenv-fake")
	}
	wd, err := os.Getwd()
	if err != nil {
		wd = "."
	}
	return filepath.Join(wd, ".gotmp", "pdenv-fake")
}

// MkSandbox creates one throwaway install directory under SandboxRoot. The
// caller removes it.
func MkSandbox(prefix string) (string, error) {
	root := SandboxRoot()
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(root, sanitizePrefix(prefix)+"-")
	if err != nil {
		return "", fmt.Errorf("fakeprlctl: cannot create a sandbox under %s: %w", root, err)
	}
	return dir, nil
}

// sanitizePrefix makes a test name usable as an os.MkdirTemp pattern, which
// must not contain a path separator ("TestX/sub" is a common case).
func sanitizePrefix(prefix string) string {
	replacement := func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}
	sanitized := strings.Map(replacement, prefix)
	if sanitized == "" {
		return "fake"
	}
	// The literal "prlctl" must not survive: the service derives the prlsrvctl
	// path from the prlctl path with a plain string replacement, so a directory
	// named that way sends it looking for a binary that does not exist.
	if len(sanitized) > 40 {
		sanitized = sanitized[:40]
	}
	return strings.ReplaceAll(sanitized, "prlctl", "cli")
}

// Install lays the shims down in binDir and seeds the state, calls and events
// files. The caller is responsible for putting binDir first on PATH and for
// exporting Env() (the pdenv harness does both and restores them).
//
// state may be nil, which seeds the default inventory.
func Install(binDir string, state *State) error {
	if binDir == "" {
		return fmt.Errorf("fakeprlctl: Install needs a bin dir")
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	for name, script := range shims {
		path := filepath.Join(binDir, name)
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			return fmt.Errorf("fakeprlctl: writing shim %s: %w", name, err)
		}
	}
	if state == nil {
		state = DefaultState()
	}
	// The state path has to exist before the service starts: FindPath runs
	// immediately and a missing file would look like a corrupt hypervisor.
	return WriteState(StatePath(binDir), state)
}

// StatePath is where the fake hypervisor state lives for a bin dir.
func StatePath(binDir string) string { return filepath.Join(binDir, "fake-state.json") }

// CallsPath is the call log for a bin dir.
func CallsPath(binDir string) string { return filepath.Join(binDir, "fake-calls.jsonl") }

// EventsPath is the monitor-events queue for a bin dir.
func EventsPath(binDir string) string { return filepath.Join(binDir, "fake-events.ndjson") }

// Env returns the environment the fake needs, given the bin dir it was
// installed into and the executable that implements it (the test binary).
func Env(binDir, fakeBin string) ([]string, error) {
	if fakeBin == "" {
		resolved, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("fakeprlctl: cannot resolve the fake binary: %w", err)
		}
		fakeBin = resolved
	}
	env := []string{
		EnvBin + "=" + fakeBin,
		EnvState + "=" + StatePath(binDir),
		EnvCalls + "=" + CallsPath(binDir),
		EnvEvents + "=" + EventsPath(binDir),
		EnvExternalIP + "=" + DefaultExternalIP,
	}
	sort.Strings(env)
	return env, nil
}

// Apply exports env into the current process and returns a function that puts
// the previous values back. PATH gets binDir prepended, which is what makes
// FindPath's `which prlctl` find the fake.
func Apply(binDir string, env []string) (restore func()) {
	keys := make([]string, 0, len(env)+1)
	saved := map[string]string{}
	savedHas := map[string]bool{}

	set := func(key, value string) {
		keys = append(keys, key)
		if previous, ok := os.LookupEnv(key); ok {
			saved[key] = previous
			savedHas[key] = true
		} else {
			savedHas[key] = false
		}
		_ = os.Setenv(key, value)
	}

	for _, pair := range env {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		set(key, value)
	}

	currentPath := os.Getenv("PATH")
	set("PATH", binDir+string(os.PathListSeparator)+currentPath)

	return func() {
		for i := len(keys) - 1; i >= 0; i-- {
			key := keys[i]
			if savedHas[key] {
				_ = os.Setenv(key, saved[key])
			} else {
				_ = os.Unsetenv(key)
			}
		}
	}
}
