package parallelsdesktop

import (
	"regexp"
	"strings"

	"github.com/Parallels/prl-devops-service/models"
)

// Success parsers over prlctl stdout and the error classifier (plan §3.5).
// Exit code is the truth; these functions only **extract** — progress lines
// like `Creating …` print even when the operation then fails (E5a, E6), so a
// match here never implies success. All fixtures in the tests are verbatim
// prlctl 27.1.0 (58756) output from
// .ai-agents/features/vm-devices-api-v2/experiments.md.

const vmRestartNoticeText = "The changes will take effect after you restart the virtual machine"

var (
	// Last match wins: some ops print a `Creating …`/`Configure …` line
	// first, and the serial set prints `Creating serial0 (+)` before the
	// final `Configured` (E13).
	vmCreatedRe       = regexp.MustCompile(`(?m)^Created (\S+) \(\+\)`)
	vmConfiguredRe    = regexp.MustCompile(`(?m)^Configured (\S+) \((\+|-)\)`)
	vmRemovedRe       = regexp.MustCompile(`(?m)^Remove the (\S+) device\.`)
	vmSnapshotNamesRe = regexp.MustCompile(`in use by the following snapshots: ([^.\n]*)\.?`)
)

// ParseCreatedName returns the name from the last `Created <name> (+)` line.
func ParseCreatedName(stdout string) (string, bool) {
	m := vmCreatedRe.FindAllStringSubmatch(stdout, -1)
	if len(m) == 0 {
		return "", false
	}
	return m[len(m)-1][1], true
}

// ParseConfiguredName returns the name and enabled flag from the last
// `Configured <name> (+|-)` line. (+) is enabled, (-) disabled (E13).
func ParseConfiguredName(stdout string) (name string, enabled bool, ok bool) {
	m := vmConfiguredRe.FindAllStringSubmatch(stdout, -1)
	if len(m) == 0 {
		return "", false, false
	}
	return m[len(m)-1][1], m[len(m)-1][2] == "+", true
}

// ParseRemovedName returns the name from `Remove the <name> device.` — note
// this line also prints on failures (E5a), so use the exit code to decide.
func ParseRemovedName(stdout string) (string, bool) {
	m := vmRemovedRe.FindStringSubmatch(stdout)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// HasRestartNotice reports prlctl's own restart notice (E6). Never set from
// its absence — absence is not proof a change is live.
func HasRestartNotice(stdout string) bool {
	return strings.Contains(stdout, vmRestartNoticeText)
}

// CreatedDisconnected reports `state=disconnected` on the last Created line:
// an add accepted on a running VM that is not live (E6, hdd and cdrom).
func CreatedDisconnected(stdout string) bool {
	idx := strings.LastIndex(stdout, "\nCreated ")
	line := ""
	if idx >= 0 {
		line = stdout[idx+1:]
	} else if strings.HasPrefix(stdout, "Created ") {
		line = stdout
	}
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = line[:nl]
	}
	return line != "" && strings.Contains(line, "Created ") && strings.Contains(line, "state=disconnected")
}

// PrlctlErrorKind is the classification of a failed prlctl run; its values
// are the plan §3.5 error slugs the controllers put in Stack[0].Error.
type PrlctlErrorKind string

const (
	PrlctlErrorNotFound         PrlctlErrorKind = models.DeviceSlugNotFound
	PrlctlErrorAlreadyExists    PrlctlErrorKind = models.DeviceSlugAlreadyExists
	PrlctlErrorImageInUse       PrlctlErrorKind = models.DeviceSlugImageInUse
	PrlctlErrorSnapshotInUse    PrlctlErrorKind = models.DeviceSlugSnapshotInUse
	PrlctlErrorVmRunning        PrlctlErrorKind = models.DeviceSlugVmRunning
	PrlctlErrorRestartRequired  PrlctlErrorKind = models.DeviceSlugRestartRequired
	PrlctlErrorInvalidParameter PrlctlErrorKind = models.DeviceSlugInvalidRequest
	PrlctlErrorUnknown          PrlctlErrorKind = models.DeviceSlugPrlctlFailed
)

// PrlctlError is a classified prlctl failure. Message is the first error
// line, Detail the verbatim stderr (the plan keeps it for prlctl_failed and
// for diagnostics), SnapshotNames only for SnapshotInUse.
type PrlctlError struct {
	Kind          PrlctlErrorKind
	Message       string
	Detail        string
	SnapshotNames []string
}

// ClassifyPrlctlError maps a failed run to a kind. Read **stderr first**: all
// prlctl error text is there (E9); stdout is consulted only when stderr is
// empty, to enrich. Classification uses text plus exit code — the exit code
// alone cannot classify (E4: 1 vs 255 both mean failure). Never parse disk
// numbers from messages (`Hard Disk 2` ≠ `hdd1`, E5a/E7): we don't.
func ClassifyPrlctlError(exitCode int, stderr, stdout string) PrlctlError {
	if exitCode == 0 {
		return PrlctlError{}
	}

	text := stderr
	if strings.TrimSpace(text) == "" {
		text = stdout
	}
	trimmed := strings.TrimSpace(text)

	err := PrlctlError{Message: firstNonEmptyLine(trimmed), Detail: trimmed}

	switch {
	case strings.Contains(text, "in use by the following snapshots:"):
		err.Kind = PrlctlErrorSnapshotInUse
		if m := vmSnapshotNamesRe.FindStringSubmatch(text); m != nil {
			for _, name := range strings.Split(m[1], ",") {
				name = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(name), "."))
				if name != "" {
					err.SnapshotNames = append(err.SnapshotNames, name)
				}
			}
		}
	case (strings.Contains(text, "Failed to connect device:") || strings.Contains(text, "Failed to disconnect device:")) &&
		strings.Contains(text, vmRestartNoticeText):
		err.Kind = PrlctlErrorRestartRequired
	case strings.Contains(text, "cannot be added or removed while the virtual machine is running") ||
		strings.Contains(text, "virtual machine is busy") ||
		strings.Contains(text, "currently running"):
		err.Kind = PrlctlErrorVmRunning
	case strings.Contains(text, "does not exist"):
		err.Kind = PrlctlErrorNotFound
	case strings.Contains(text, "already exists"):
		err.Kind = PrlctlErrorAlreadyExists
	case strings.Contains(text, "specified source is already used"):
		err.Kind = PrlctlErrorImageInUse
	case strings.Contains(text, "incorrect parameter for --device-add") ||
		strings.Contains(text, "parameter is not specified") ||
		strings.Contains(text, "device type is not specified"):
		err.Kind = PrlctlErrorInvalidParameter
	default:
		err.Kind = PrlctlErrorUnknown
	}

	return err
}

func firstNonEmptyLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	return ""
}
