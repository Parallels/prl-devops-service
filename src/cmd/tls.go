package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/config"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/security/tlsprovider"
	"github.com/cjlapao/common-go/helper"
)

// processTls implements `prldevops tls inspect|trust` (tasks 04/04a): the
// operator's diagnostic for the macOS Keychain TLS source. It is strictly
// non-interactive: listing never prompts (S1), signing goes through the
// fail-fast timeout wrapper, and the process never waits on a dialog.
func processTls(ctx basecontext.ApiContext, command string) {
	if helper.GetFlagSwitch(constants.HELP_FLAG, false) || helper.GetCommandAt(1) == "help" {
		processHelp(constants.TLS_COMMAND)
		os.Exit(0)
	}
	_ = os.Setenv(constants.SOURCE_ENV_VAR, command)

	processTelemetry(command)

	cfg := config.Get()
	keychainPath := helper.GetFlagValue(constants.KEYCHAIN_FLAG, "")
	if keychainPath == "" {
		keychainPath = cfg.TlsKeychain()
	}
	filter := tlsprovider.KeychainFilter{
		Label:    helper.GetFlagValue(constants.KEYCHAIN_LABEL_FLAG, cfg.TlsKeychainIdentityLabel()),
		SHA1:     strings.ToLower(helper.GetFlagValue(constants.KEYCHAIN_SHA1_FLAG, cfg.TlsKeychainIdentitySHA1())),
		IssuerCN: helper.GetFlagValue(constants.KEYCHAIN_ISSUER_CN_FLAG, cfg.TlsKeychainIssuerCN()),
	}

	subcommand := helper.GetCommandAt(1)
	switch subcommand {
	case "", constants.TLS_INSPECT_SUBCOMMAND:
		os.Exit(runTlsInspect(keychainPath, filter))
	case constants.TLS_TRUST_SUBCOMMAND:
		os.Exit(runTlsTrust(keychainPath, filter))
	default:
		fmt.Printf("unknown tls subcommand '%s' (expected 'inspect' or 'trust')\n", subcommand)
		os.Exit(2)
	}

	_ = ctx
}

func runTlsInspect(keychainPath string, filter tlsprovider.KeychainFilter) int {
	identities, err := tlsprovider.InspectKeychain(keychainPath)
	if err != nil {
		fmt.Printf("keychain '%s': %v\n", keychainPath, err)
		printKeychainGuidance(err)
		return 1
	}

	if len(identities) == 0 {
		fmt.Printf("keychain '%s' holds no identities\n", keychainPath)
		return 1
	}

	fmt.Printf("Identities in %s (%d)\n", keychainPath, len(identities))
	fmt.Printf("%-40s %-30s %s  %-20s %-20s %s\n", "CN", "ISSUER", "SHA-1", "NOT BEFORE", "NOT AFTER", "STATUS")
	now := time.Now()
	for _, identity := range identities {
		fmt.Printf("%-40s %-30s %s  %-20s %-20s %s\n",
			truncate(identity.CommonName, 40),
			truncate(identity.IssuerCN, 30),
			identity.SHA1,
			identity.NotBefore.Format(time.RFC3339),
			identity.NotAfter.Format(time.RFC3339),
			identityStatus(identity, now))
	}

	if filter.IsEmpty() {
		fmt.Println()
		fmt.Println("No filter given: pass --label/--sha1/--issuer-cn to select an identity and test signing (ACL).")
		return 0
	}

	fmt.Println()
	fmt.Printf("Test signing (filter: %s) ... ", describeFilter(filter))
	if err := tlsprovider.TestSignKeychain(keychainPath, filter); err != nil {
		fmt.Println("FAILED")
		fmt.Printf("  %v\n", err)
		printKeychainGuidance(err)
		return 1
	}
	fmt.Println("OK — this binary can sign with the selected key without prompts")

	return 0
}

// printKeychainGuidance turns the sentinel errors into the exact next
// command, the way the guide wants failures to read for an admin.
func printKeychainGuidance(err error) {
	switch {
	case errors.Is(err, tlsprovider.ErrKeychainLocked):
		fmt.Println()
		fmt.Println("The key is not silently usable by this binary. Run:")
		fmt.Printf("  %s tls trust --keychain=<path>\n", constants.ExecutableName)
		fmt.Println("to set the partition list / trusted-app ACL, and make sure the keychain is")
		fmt.Println("unlocked in the service's session (LaunchDaemon as root uses the System keychain).")
	case errors.Is(err, tlsprovider.ErrKeychainItemNotFound):
		fmt.Println("Check the filter against the listing above (prldevops tls inspect).")
	case errors.Is(err, tlsprovider.ErrKeychainNotFound):
		fmt.Println("Check TLS_KEYCHAIN: the path must name an existing keychain file.")
	case errors.Is(err, tlsprovider.ErrUnsupportedPlatform), errors.Is(err, tlsprovider.ErrBuiltWithoutKeychain):
		fmt.Println("The Keychain TLS source ships in macOS builds only.")
	}
}

func identityStatus(identity tlsprovider.KeychainIdentityInfo, now time.Time) string {
	switch {
	case now.Before(identity.NotBefore):
		return "not yet valid"
	case now.After(identity.NotAfter):
		return "EXPIRED"
	default:
		return "valid"
	}
}

func describeFilter(filter tlsprovider.KeychainFilter) string {
	parts := make([]string, 0, 3)
	if filter.Label != "" {
		parts = append(parts, "CN="+filter.Label)
	}
	if filter.SHA1 != "" {
		parts = append(parts, "sha1="+filter.SHA1)
	}
	if filter.IssuerCN != "" {
		parts = append(parts, "issuer="+filter.IssuerCN)
	}

	return strings.Join(parts, ", ")
}

func truncate(value string, width int) string {
	if len(value) <= width {
		return value
	}

	return value[:width-1] + "…"
}

func processTlsHelp() {
	fmt.Println("Inspects the macOS Keychain TLS source (beta): lists identities, and with a filter")
	fmt.Println("performs a real test-sign so operators can prove the silent-signing ACL works.")
	fmt.Println("Never interactive, never prints key material.")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Printf("  %v %v %v <options>\n", constants.ExecutableName, constants.TLS_COMMAND, constants.TLS_INSPECT_SUBCOMMAND)
	fmt.Println()
	fmt.Println("Options:")
	fmt.Printf("  --%s\t\t keychain path (default: TLS_KEYCHAIN, else the System keychain)\n", constants.KEYCHAIN_FLAG)
	fmt.Printf("  --%s\t\t certificate CN to select and test-sign\n", constants.KEYCHAIN_LABEL_FLAG)
	fmt.Printf("  --%s\t\t leaf SHA-1 fingerprint to select and test-sign\n", constants.KEYCHAIN_SHA1_FLAG)
	fmt.Printf("  --%s\t issuer CN filter\n", constants.KEYCHAIN_ISSUER_CN_FLAG)
	fmt.Println()
	fmt.Println("Example:")
	fmt.Printf("  %v %v %v --%s=host.example.com\n",
		constants.ExecutableName, constants.TLS_COMMAND, constants.TLS_INSPECT_SUBCOMMAND, constants.KEYCHAIN_LABEL_FLAG)
	fmt.Println()
	processTlsTrustHelp()
}
