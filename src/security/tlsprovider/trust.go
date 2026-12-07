package tlsprovider

// The ACL repair path (`prldevops tls trust`, task 04a). After a service
// upgrade replaces the binary, the keychain ACL keyed on the old code
// signature stops silent signing with OSStatus -25308 (experiments row 13).
// The repair is `security set-key-partition-list` with the team-ID
// partition spec. This never takes, prompts for, or stores a keychain
// password (decision D9): the System keychain accepts the empty password,
// and where that is refused the error is surfaced verbatim so the operator
// reaches one of the documented routes (import -T, MDM key ACL).

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

const securityBinaryPath = "/usr/bin/security"

// BasePartitionSpecs are the partition owners every repair includes; team
// IDs are appended by the caller.
var BasePartitionSpecs = []string{"apple-tool:", "apple:", "codesign:"}

// SetKeychainPartitionList applies the partition list to a keychain. With
// dryRun it only renders the command that would run, so operators (and the
// QA runbook) can see exactly what changes before touching a System
// keychain. The empty -k argument is deliberate: no password crosses this
// process, ever.
func SetKeychainPartitionList(keychainPath string, teamIDs []string, dryRun bool) (string, error) {
	specs := append([]string{}, BasePartitionSpecs...)
	for _, teamID := range teamIDs {
		teamID = strings.TrimSpace(teamID)
		if teamID == "" {
			continue
		}
		specs = append(specs, "teamid:"+teamID)
	}

	args := []string{"set-key-partition-list", "-S", strings.Join(specs, ","), "-s", "-k", "", keychainPath}
	rendered := securityBinaryPath + " " + strings.Join(quoteArgs(args), " ")

	if dryRun {
		return rendered, nil
	}

	if runtime.GOOS != "darwin" {
		return "", fmt.Errorf("%w: granting keychain access requires macOS (running %s); the command would be: %s",
			ErrUnsupportedPlatform, runtime.GOOS, rendered)
	}

	output, err := exec.Command(securityBinaryPath, args...).CombinedOutput()
	text := strings.TrimSpace(string(output))
	if err != nil {
		return text, fmt.Errorf("%s failed: %v%s", securityBinaryPath, err, outputTail(text))
	}

	return text, nil
}

func quoteArgs(args []string) []string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "" {
			quoted = append(quoted, "''")
			continue
		}
		quoted = append(quoted, arg)
	}

	return quoted
}

func outputTail(text string) string {
	if text == "" {
		return ""
	}

	return " — " + text
}
