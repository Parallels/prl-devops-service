package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/security/tlsprovider"
	"github.com/cjlapao/common-go/helper"
)

// runTlsTrust re-grants silent-signing access to the configured keychain
// after an upgrade replaced the service binary (task 04a: OSStatus -25308
// after upgrade, experiments row 13). Safe to re-run after every upgrade.
// It never takes or stores a keychain password (decision D9): the empty
// password is passed to /usr/bin/security, and refusal is reported verbatim
// with the documented alternative routes.
func runTlsTrust(keychainPath string, filter tlsprovider.KeychainFilter) int {
	teamIDs := splitList(helper.GetFlagValue(constants.TEAM_ID_FLAG, ""))
	dryRun := helper.GetFlagSwitch(constants.DRY_RUN_FLAG, false)

	if dryRun {
		rendered, err := tlsprovider.SetKeychainPartitionList(keychainPath, teamIDs, true)
		if err != nil {
			fmt.Printf("%v\n", err)
			return 1
		}
		fmt.Printf("would run: %s\n", rendered)
		fmt.Println("(the empty '' argument is the keychain password slot: this tool never handles a password)")
		return 0
	}

	output, err := tlsprovider.SetKeychainPartitionList(keychainPath, teamIDs, false)
	if err != nil {
		fmt.Printf("could not set the partition list on %s: %v\n", keychainPath, err)
		printTrustAlternatives()
		if errors.Is(err, tlsprovider.ErrUnsupportedPlatform) {
			return 2
		}

		return 1
	}
	if output != "" {
		fmt.Println(output)
	}
	fmt.Printf("partition list applied to %s\n", keychainPath)

	if filter.IsEmpty() {
		fmt.Println()
		fmt.Printf("Verify with:  %s tls inspect --keychain=%s --label=<CN>\n",
			constants.ExecutableName, keychainPath)
		return 0
	}

	fmt.Printf("Verifying silent signing (filter: %s) ... ", describeFilter(filter))
	if err := tlsprovider.TestSignKeychain(keychainPath, filter); err != nil {
		fmt.Println("FAILED")
		fmt.Printf("  %v\n", err)
		printKeychainGuidance(err)
		return 1
	}
	fmt.Println("OK — the binary can sign with the selected key without prompts")

	return 0
}

func printTrustAlternatives() {
	fmt.Println()
	fmt.Println("The partition-list route was refused. The three ACL routes are:")
	fmt.Println("  1. Re-import the identity with the binary as a trusted app (needs the .p12):")
	fmt.Println("       sudo /usr/bin/security import identity.p12 -k <keychain> -P <pw> -x -T <binary-path>")
	fmt.Println("  2. Set the partition list (this command) on keychains that accept it — the")
	fmt.Println("     System keychain accepts the empty password; a login keychain may not.")
	fmt.Println("  3. MDM/configuration-profile owned key ACL (Jamf/SCEP): see")
	fmt.Println("     docs/docs/devops/security/tls-certificates.md (OQ2).")
	fmt.Println("Never store the keychain password in the service configuration (D9).")
}

func splitList(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}

	parts := strings.Split(value, ",")
	trimmed := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			trimmed = append(trimmed, part)
		}
	}

	return trimmed
}

func processTlsTrustHelp() {
	fmt.Println("Re-grants the service binary silent signing access to the configured keychain")
	fmt.Println("(safe to re-run after every upgrade; never handles a keychain password).")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Printf("  %v %v %v <options>\n", constants.ExecutableName, constants.TLS_COMMAND, constants.TLS_TRUST_SUBCOMMAND)
	fmt.Println()
	fmt.Println("Options:")
	fmt.Printf("  --%s\t\t keychain path (default: TLS_KEYCHAIN, else the System keychain)\n", constants.KEYCHAIN_FLAG)
	fmt.Printf("  --%s\t Developer Team IDs to add to the partition list (comma separated)\n", constants.TEAM_ID_FLAG)
	fmt.Printf("  --%s\t\t print the exact /usr/bin/security command without running it\n", constants.DRY_RUN_FLAG)
	fmt.Println("  --label/--sha1/--issuer-cn  identity to verify by test-signing afterwards")
	fmt.Println()
}
