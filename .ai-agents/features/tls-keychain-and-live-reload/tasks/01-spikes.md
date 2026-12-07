# Task 01 — Spikes S1, S2, S3 (write findings to `../experiments.md`)

**Depends on: nothing · blocks: 05, 06, 07 · size: S · no production code merged**

> **Status 2026-12-02: S1 is DONE** (experiments rows 1-28, `../reference/`). **S2 and S3 below are for the implementing agent on a non-macOS machine.** Skip the macOS-only commands. S3 is done by code reading and a Linux sqlite test, see below. Read [00-implementation-guide.md](00-implementation-guide.md) first.

Record each result in `../experiments.md` in the style of `vm-devices-api-v2/experiments.md` (command, output, conclusion).
Run S1 and S3 on a **dev Mac** (never a shared or production host). Every command below is a starting point; fix flags to the macOS version in use and record what actually worked.

Secrets rule (org policy): never write a keychain or p12 password into a file, a commit or `experiments.md`. Generate it into a shell variable and discard it:
`P12_PASS="$(openssl rand -hex 16)"`. Test keys are throwaway; delete them at the end (cleanup block).

## S1 — Keychain signer, ACL, cgo decision

### Quick path (do this first; ~5 steps)

Goal: one throwaway Go program proves "HTTPS served with a Keychain key we cannot export, no dialog". Nothing else is needed until this fails.

1. Make a self-signed cert and import it into the System keychain with a non-exportable key (step 1 and 2 below; use `/usr/bin/openssl` or import `.key` and `.crt` separately if the p12 import fails).
2. Write `spike/keychain-https/main.go` (not in `src/`, not merged): find the identity by label, build a `crypto.Signer` over its `SecKeyRef`, return it from `tls.Config.GetCertificate`, serve HTTPS on a local port.
3. Build it twice: `CGO_ENABLED=0` with `purego` (O1) and `CGO_ENABLED=1` (O2). Sign with the existing Developer ID, same flags as the Makefile `sign-macos-app`.
4. Run as root with `sudo ./keychain-https`, then `curl -vk https://localhost:5443/` and `openssl s_client` with `-tls1_2` and `-tls1_3`. Pass means: handshake completes, no dialog, no hang.
5. Run it once as a LaunchDaemon (step 6 below) to match production. Record: O1 or O2, which ACL import variant worked, and what error appears when the ACL is wrong.

Everything below this line is reference for when a quick-path step fails. Do not run it all up front.

### Reference: full commands

### Tools needed

| Tool | Use | Check |
|---|---|---|
| `openssl` | create test keys, certs, PKCS#12 | `openssl version`. Homebrew OpenSSL 3 needs `-legacy` on `pkcs12 -export` or `security import` rejects the file; macOS LibreSSL does not |
| `security` | import into the System keychain, list identities, ACL | `security -h` |
| `codesign`, `spctl` | signature, identifier, team ID, designated requirement | `codesign --version` |
| `launchctl`, `plutil` | run the binary as a root LaunchDaemon | `launchctl help` |
| `log` | catch securityd / SecurityAgent prompts | `log help` |
| `go` (>= module version), `xcode-select`, `otool`, `lipo` | build, confirm cgo vs purego linkage, architecture | `go env CGO_ENABLED`, `xcode-select -p` |

### Steps and commands

1. **Create non-exportable test identities (RSA-2048 and ECDSA-P256).** These are stand-ins for the customer's Venafi host certificate (the TLS server identity the service will serve on 5001). They are **not** code-signing keys; the executable is signed with the existing Developer ID, see step 5. The key is made non-extractable at import time with `security import -x`.
   ```bash
   mkdir -p "$TMPDIR/s1" && cd "$TMPDIR/s1"
   P12_PASS="$(openssl rand -hex 16)"

   # WARNING: with OpenSSL 3 (Homebrew) a default p12 makes `security import` fail with
   # "MAC verification failed during PKCS12 import (wrong password?)". Add -legacy to every
   # `pkcs12 -export` below, or call /usr/bin/openssl (LibreSSL). Run all steps in ONE shell:
   # a new tab loses $P12_PASS (check with: echo "${#P12_PASS}" -> 32).

   # RSA-2048 self-signed
   /usr/bin/openssl req -x509 -newkey rsa:2048 -nodes -keyout rsa.key -out rsa.crt \
     -subj "/CN=prl-spike-rsa" -days 30 \
     -addext "subjectAltName=DNS:localhost" -addext "extendedKeyUsage=serverAuth"
   /usr/bin/openssl pkcs12 -export -inkey rsa.key -in rsa.crt -out rsa.p12 -passout "pass:$P12_PASS"   # add -legacy if OpenSSL 3

   # ECDSA P-256 self-signed
   /usr/bin/openssl ecparam -name prime256v1 -genkey -noout -out ec.key
   /usr/bin/openssl req -x509 -new -key ec.key -out ec.crt -subj "/CN=prl-spike-ec" -days 30 \
     -addext "subjectAltName=DNS:localhost" -addext "extendedKeyUsage=serverAuth"
   /usr/bin/openssl pkcs12 -export -inkey ec.key -in ec.crt -out ec.p12 -passout "pass:$P12_PASS"
   ```
2. **Import into the System keychain, non-extractable.** Variant A trusts nobody by default; variants B and C are ACL routes 1 and 3 from plan §3.
   ```bash
   BIN=/usr/local/bin/prldevops      # path of the signed release binary under test
   # A: no app trusted (expect a prompt or denial when used) 
   sudo security import rsa.p12 -k /Library/Keychains/System.keychain -P "$P12_PASS" -x
   # B: trust the signed binary (ACL route 1)
   sudo security import ec.p12  -k /Library/Keychains/System.keychain -P "$P12_PASS" -x -T "$BIN"
   # C: allow any app (ACL route 3, weakest; test only to compare)
   sudo security import rsa.p12 -k /Library/Keychains/System.keychain -P "$P12_PASS" -x -A
   ```
   Route 2 (partition list). Needs the keychain password; record how the System keychain password is obtained, it is not a normal login password:
   ```bash
   sudo security set-key-partition-list -S "apple-tool:,apple:,teamid:<TEAMID>" -s -k "<keychain password>" /Library/Keychains/System.keychain
   ```
   Prove the key is really non-exportable (this export must fail or prompt):
   ```bash
   security export -k /Library/Keychains/System.keychain -t identities -f pkcs12 -P x -o "$TMPDIR/s1/out.p12"
   ```
3. **List and select identities** (what the provider's selection rule must reproduce):
   ```bash
   security find-identity -v -p ssl-server /Library/Keychains/System.keychain
   security find-identity -v /Library/Keychains/System.keychain
   security find-certificate -a -c prl-spike -Z -p /Library/Keychains/System.keychain   # -Z prints the SHA-1 and SHA-256 hashes
   ```
4. **Release binary signing (OQ1).** Identifier, team ID, designated requirement, and that nothing breaks on install/upgrade:
   ```bash
   codesign -dv --verbose=4 "$BIN" 2>&1 | grep -E 'Identifier|TeamIdentifier|Authority|Signature'
   codesign -d -r- "$BIN"                      # designated requirement, what ACL route 1 matches on
   codesign --verify --strict --verbose=2 "$BIN"
   spctl -a -vv -t exec "$BIN"
   codesign -dv --verbose=4 <previous-release-binary> 2>&1 | grep -E 'Identifier|TeamIdentifier'   # must match the current one
   ```
5. **Build both signer prototypes (O1 purego, O2 cgo) and compare.**
   ```bash
   go env CGO_ENABLED GOOS GOARCH
   xcode-select -p && xcrun --show-sdk-path
   CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o prl-purego ./...   # O1: must build with no cgo, as the release pipeline does
   CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -o prl-cgo ./...      # O2: needs the macOS SDK
   otool -L prl-purego prl-cgo | grep -E 'Security|CoreFoundation'        # cgo links the frameworks; purego loads them at runtime
   lipo -info prl-purego prl-cgo
   # Sign the test builds exactly like the release (Makefile sign-macos-app, line 284), so ACL route 1 sees the real Developer ID.
   # Do NOT use ad-hoc `codesign -s -`: the signature differs and the ACL result would not predict production.
   codesign --force --strict --options=runtime --entitlements prldevops.entitlements \
     --sign "Developer ID Application: Carlos Lapao (KXLX56937Q)" prl-purego prl-cgo
   codesign --verify --verbose prl-purego prl-cgo
   # Notarisation is not needed for a local run; skip `notarytool`.
   ```
6. **Run as root under launchd with no GUI session**, and watch for a prompt:
   ```bash
   # write a throwaway plist at /Library/LaunchDaemons/com.parallels.spike-tls.plist (RunAtLoad, KeepAlive false, stdout/stderr to a file in $TMPDIR)
   plutil -lint /Library/LaunchDaemons/com.parallels.spike-tls.plist
   sudo launchctl bootstrap system /Library/LaunchDaemons/com.parallels.spike-tls.plist
   sudo launchctl kickstart -k system/com.parallels.spike-tls
   sudo launchctl print system/com.parallels.spike-tls | grep -E 'state|pid|last exit'
   log stream --style compact --predicate 'process == "securityd" OR process == "SecurityAgent" OR process == "prldevops"'   # a SecurityAgent line = a dialog tried to appear
   log show --last 5m --predicate 'subsystem == "com.apple.securityd"'
   ```
7. **Handshake checks: TLS 1.2 and 1.3, RSA-PSS and ECDSA, and the served certificate.**
   ```bash
   openssl s_client -connect localhost:5001 -tls1_2 -servername localhost </dev/null 2>&1 | grep -E 'Protocol|Cipher|Verify'
   openssl s_client -connect localhost:5001 -tls1_3 -servername localhost </dev/null 2>&1 | grep -E 'Protocol|Cipher|Verify'
   openssl s_client -connect localhost:5001 -servername localhost </dev/null 2>/dev/null | openssl x509 -noout -serial -subject -dates
   curl -vk --tlsv1.3 https://localhost:5001/ -o /dev/null
   ```
8. **Renewal simulation.** Import a newer identity with the same CN, wait for the reload interval, confirm the serial served by `s_client` changed with **no restart and no failed handshake**:
   ```bash
   # repeat step 1-2 with a new serial for the same CN, then:
   while true; do openssl s_client -connect localhost:5001 </dev/null 2>/dev/null | openssl x509 -noout -serial; sleep 1; done
   ```
9. **Negative cases** (error text must tell the admin what to fix): key without ACL for the binary, locked keychain, expired identity, wrong CN filter, only an exportable key present. Lock test: `sudo security lock-keychain /Library/Keychains/System.keychain`.
10. **Cleanup** (always):
    ```bash
    sudo security delete-identity -c prl-spike-rsa /Library/Keychains/System.keychain
    sudo security delete-identity -c prl-spike-ec  /Library/Keychains/System.keychain
    sudo launchctl bootout system /Library/LaunchDaemons/com.parallels.spike-tls.plist
    sudo rm /Library/LaunchDaemons/com.parallels.spike-tls.plist; rm -rf "$TMPDIR/s1"; unset P12_PASS
    ```
11. **Exit:** choose O1/O2, record the exact `security` and Jamf steps that worked without a prompt, and list what could not be reproduced (the SCEP/Venafi ACL).

## S2 — config cache inventory

### Tools needed
`rg` (ripgrep), `go` (`go list`, `go vet`), the editor's LSP (`find references`), `sort`, `uniq`. No Mac needed.

### Commands
```bash
cd src
# 1. every config key constant
rg -n '^\s*[A-Z0-9_]+_ENV_VAR\s*=' constants/main.go
# 2. where each key is read; count per key, then per file
rg -o --no-filename 'constants\.[A-Z0-9_]+_ENV_VAR' --glob '!*_test.go' . | sort | uniq -c | sort -rn
rg -n 'constants\.[A-Z0-9_]+_ENV_VAR' --glob '!*_test.go' .
# 3. read-once patterns that defeat a reload
rg -n 'sync\.Once|sync\.OnceValue' --glob '!*_test.go' .
rg -n 'config\.Get\(\)' --glob '!*_test.go' -c . | sort -t: -k2 -rn | head -30
rg -n 'config\.Get\(\)' startup restapi/http_listener.go orchestrator/main.go jobs/main.go   # startup-time reads
# 4. typed accessors in config/ (a reload-safe read goes through one of these)
rg -n '^func \(c \*Config\) ' config/*.go
# 5. values copied into long-lived structs (fields assigned from cfg.*)
rg -n ':\s+(cfg|config\.Get\(\))\.(Get|Is)[A-Za-z]+\(' --glob '!*_test.go' .
```
Classify each key by reading the hit: **accessor each time** = already hot; **cached** (struct field, `sync.Once`, closure, goroutine start) = needs a subscriber. Output a table `key | read at (file:line) | cached? | proposed tier`. Feeds task 05 and the plan §5 table. Answers OQ6.

## S3 — jobs across a restart (non-macOS version)

Goal: answer "does a restart affect jobs in progress" from code and a test, no Mac and no `prlctl` needed.

1. Read `database/jobs.go`, `database/jobs_watcher.go` (`StartStaleJobWatcher`, `DetectStaleJobs`, `Recover`, `RecoverByNode`), `jobs/main.go` (`Start/Stop`, timeout handler) and the stale-window config. Write down: where job state lives, what marks a job stale, what `Recover*` does, what happens to a job whose process died.
2. Write a Linux test (sqlite, as `database/jobs_test.go` does): create a running job owned by this node, simulate a process restart (new `GormDatabase`/job manager on the same DB), and assert the resulting state (running/stale/failed/resumed) and the events emitted.
3. Check the orchestrator side: how long a host stays `unhealthy` after a restart (`orchestrator/get_hosts_health_check.go` interval and failure thresholds).
4. Record the result in `../experiments.md` under S3. Mark "child `prlctl` process behaviour after SIGTERM: not testable here, canary item".
Result feeds card 07 (drain timeout default, whether "mark interrupted" is needed).

## S3-macOS (human, optional, canary)
The original macOS procedure (kill -TERM/-9/`launchctl kickstart` while a real clone/pull job runs, watch `prlctl list -a`) stays valid for the human validation pass.
