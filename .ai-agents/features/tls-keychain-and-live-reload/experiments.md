# Experiments — TLS Keychain and live reload

Environment: macOS 27.0.1 (arm64), Go 1.27.1, Xcode CLT, `/usr/bin/openssl` = LibreSSL 3.3.6.
Spike code: `spike/keychain-https/` (throwaway, not part of `src/`, never merged; do not commit the built binary).

## S1 — Keychain signer (cgo / O2 variant) — 2026-12-02

| # | Test | Result |
|---|---|---|
| 1 | Homebrew `openssl` 4.1.0 `pkcs12 -export` then `security import` | **Fails**: `MAC verification failed during PKCS12 import (wrong password?)`. Use `/usr/bin/openssl` (LibreSSL). |
| 2 | `security import -x` makes key non-extractable | **Confirmed**: `security export ...` -> `The contents of this item cannot be retrieved.` |
| 3 | ECDSA P-256 identity, TLS 1.2 and 1.3, key stays in Keychain | **Pass**. Peer signature `ecdsa_secp256r1_sha256`. |
| 4 | RSA-2048 identity, TLS 1.2 and 1.3 | **Pass**. Peer signature `rsa_pss_rsae_sha256` (PSS, digest signing via `kSecKeyAlgorithmRSASignatureDigestPSSSHA256`). |
| 5 | Identity lookup by `kSecAttrLabel` | **Unreliable**: asking for the RSA label served the EC cert. Replaced by listing all identities (`kSecMatchLimitAll`) and filtering on certificate CN + validity in Go (latest `NotBefore` wins). That is the plan's selection rule and it works. |
| 6 | Wrong label | Clear error: `no valid identity with CN="nope" among 2 identities in <keychain>` |
| 7 | **Prompt when caller is not on the ACL** | **Dialog appeared** ("<binary> wants to sign using key ... enter the keychain password"). Trigger: binary rebuilt after import with `-T <path>`; unsigned binary is trusted by hash, which changed. |
| 8 | `kSecUseAuthenticationUIFail` | Suppresses UI during **lookup only**. It did **not** stop the dialog at **sign** time. Production needs another guard (LAContext `interactionNotAllowed` via `kSecUseAuthenticationContext`, and/or a hard timeout around `Sign()`). Headless root daemon has no GUI session so the prompt cannot be answered; must fail fast, not hang. |
| 9 | Same ad-hoc binary, unchanged since import with `-T` | **No dialog**, full pass (rows 3, 4). Shows trust-by-hash works while the binary is unchanged. |
| 10 | System `curl` | No TLS 1.3 support (`--tlsv1.3` exit 4). Use `openssl s_client -tls1_3` for 1.3 checks. |

## S1 part 2 — signing identity and ACL routes — 2026-12-02

Signed the spike with `Developer ID Application: Parallels International GmbH (4C6364ACXT)`, `--options=runtime --entitlements prldevops.entitlements` (as the release does). Designated requirement:
`identifier "keychain-https-cgo" and anchor apple generic and ... certificate leaf[subject.OU] = "4C6364ACXT"`.
`TeamIdentifier=4C6364ACXT`. The Makefile names a personal identity (`Carlos Lapao (KXLX56937Q)`) that is not installed; CI signs releases with company secrets, so the production team ID is very likely `4C6364ACXT` (confirm against the CI secret).

| # | Variant | Result |
|---|---|---|
| 11 | Hardened runtime + entitlements + cgo Security.framework, signed | **Works**, no entitlement problem for calling the Keychain. |
| 12 | Route 1: import with `-T <signed binary>`, run | **Pass**, no dialog. |
| 13 | Route 1, then **rebuild and re-sign** (same identity), no re-import | **Hung at sign time** (almost certainly a dialog). Trust by `-T <path>` does **not** survive a rebuild/upgrade. Not a usable answer for production upgrades. |
| 14 | Route 2: import with `-x -A`, `set-key-partition-list -S teamid:4C6364ACXT`; run, rebuild+re-sign twice, no re-import | **Pass every time, no dialog.** |
| 15 | Negative control for 14: **ad-hoc signed copy (no team ID)** | **Also signed successfully.** The partition list did **not** block it. So row 14 proves only that `-A` (route 3, allow all apps) works; it does **not** prove a team-ID gate. |

### Conclusion so far
- Working today: **route 3 (`-A`, any app)**. Weakest security; the customer's Identity team may refuse it.
- Failing: route 1 (`-T <path>`) across rebuilds.
- **Superseded by S1b:** (was: route 2 unproven). Why the ad-hoc copy was allowed is unexplained (partition list not enforced for this keychain/user, `-A` overriding it, or the set command not applying to the key). Do not claim team-ID gating to the customer.

## S1b — ACL routes retested with a negative control — 2026-12-02

Same Parallels-signed spike binary (team `4C6364ACXT`), EC key, temp keychain file, user session.

| # | Setup | Parallels-signed binary | Ad-hoc copy (no team ID) |
|---|---|---|---|
| 16 | Exp 1: import `-x` only (no `-A`, no `-T`) + `set-key-partition-list -S teamid:4C6364ACXT` | **Blocked** (prompt/denial) | Blocked |
| 17 | Exp 2: import `-x -T <signed binary>` + `set-key-partition-list -S teamid:4C6364ACXT` | **Allowed**, no dialog | **Blocked** |
| 18 | Exp 2 after **rebuilding the binary and re-signing** with the same identity, no re-import | **Allowed**, no dialog | Blocked |

### Conclusion
- **Working, gated, upgrade-safe combination: `-T <app>` (legacy ACL entry) + team-ID partition list.** Neither alone is enough: the partition list alone is blocked (row 16), `-T` alone breaks on rebuild (row 13).
- `-A` (allow any app) **bypasses the partition list** (row 15: ad-hoc copy was allowed). So the customer must NOT use "allow all apps" if they want team-ID gating.
- The gate keys on the **team ID**, so the release signing team must stay `4C6364ACXT` (confirm the CI secret's identity) or the ACL must be updated.

### Customer-facing recipe (for the docs, validate on a real SCEP identity)
1. Import or enrol the identity into the System keychain with the key non-extractable and the `prldevops` binary as the trusted application (`security import ... -x -T /path/to/prldevops`).
2. `security set-key-partition-list -S "teamid:4C6364ACXT" -s -k <keychain password> /Library/Keychains/System.keychain`.
Open: how to get the same result when **Jamf/SCEP creates the key** (not `security import`) and whether the payload exposes the trusted-app list; the System keychain password needed for step 2 (OQ2).

## S1c — as root, including a real launchd system daemon — 2026-12-02

Run with `sudo bash spike/keychain-https/run-as-root.sh`. Throwaway keychain **file** created as root (not the System keychain), identity imported `-x -T <binary>` + partition list `teamid:4C6364ACXT`. Daemon = `launchctl bootstrap system` plist, uid 0, no GUI session.

| # | Run | Result |
|---|---|---|
| 19 | A: Parallels-signed binary as root from a terminal | **Allowed**, 0 s |
| 20 | A: ad-hoc copy as root from a terminal | Blocked; a password dialog appeared (GUI session reachable), ended by the 25 s watchdog. Expected negative control. |
| 21 | B1: signed binary under launchd, keychain unlocked only in the *terminal's* session | **Blocked in 0 s**: `SecKeyCreateSignature failed (code -25308)` = `errSecInteractionNotAllowed`. |
| 22 | B2: signed binary under launchd, process calls `SecKeychainUnlock` itself | **Allowed**, 0 s, no dialog. |
| 23 | B3: ad-hoc copy under launchd, keychain unlocked | **Blocked in 0 s**, same `-25308`. The team-ID gate holds for a daemon. |

### Conclusions
- **A root LaunchDaemon can sign with a non-exportable Keychain key with no human interaction**, with `-T <binary>` + `teamid` partition list, provided the keychain is **unlocked in the daemon's security session** (row 21 vs 22).
- **Failure is fast and explicit** (0 s, `-25308`). No hang under launchd. The sign-time timeout from task 04 is still worth keeping as a backstop (rows 20: GUI-reachable sessions can hang on a dialog).
- The deciding variable is the **lock state**, not root and not the ACL.
- Design rule: **do not store a keychain password** in the service config, plist or env (org rule: no secrets). Rely on the System keychain being unlocked by the OS. On `-25308` the provider keeps the previous certificate, logs an admin-readable message ("keychain locked or ACL denies this binary: check -T and teamid partition list") and exposes it as `lastReloadError`.

## S1d — REAL System keychain, launchd system daemon, no unlock — 2026-12-02

`sudo bash spike/keychain-https/run-as-root-system.sh`. One test identity (`CN=prl-spike-s1d-delete-me`) imported into `/Library/Keychains/System.keychain` with `-x -T <signed binary>`, removed afterwards (verified). Daemon: uid 0, `launchctl bootstrap system`, **no unlock call, no password anywhere**.

| # | Run | Result |
|---|---|---|
| 24 | System keychain info | `lock-on-sleep timeout=300s`, search list = System only |
| 25 | `set-key-partition-list -S teamid:4C6364ACXT -k ""` | **Failed**: `SecKeychainUnlock: The user name or passphrase you entered is not correct.` System keychain password is machine-generated and unknown; an empty password does not work. |
| 26 | D1: Parallels-signed binary under launchd, real System keychain | **Allowed**, 0 s, no dialog, no unlock call. |
| 28 | **D1 again after 330 s idle** (past the 300 s lock-on-sleep timeout), same daemon, no unlock | **Allowed**, 1 s (vs 0 s). The System keychain relocks and is auto-unlocked by the OS for the daemon; no password, no dialog. |
| 27 | D2: ad-hoc copy, same | **Blocked** in 0 s, `-25308`. Gated by the `-T` trusted-app entry only (partition list was not set). |

### Conclusions
- **The customer scenario works on the real System keychain as root with no interaction**, for an unchanged signed binary. This closes the "root / System keychain" risk.
- **The partition-list half of the gate cannot be set by us on the System keychain** (password unknown). Therefore the survive-a-rebuild property (rows 17, 18) is **unproven** here. Row 13 says `-T` alone breaks on rebuild. This matters at every service upgrade.

### Remaining gaps (ordered by risk)
1. ~~Idle relock~~ **Closed (row 28): works after 330 s idle.** Still open, for the customer canary checklist: sleep/wake and reboot (not testable from the script).
2. **Upgrade survival on System keychain:** how an admin or Jamf can set the team-ID partition list without the machine-generated System keychain password (or whether `-T` is re-established by the installer/MDM at upgrade). Decide before promising upgrades are seamless. Candidates: re-run `security import`/`add-trusted-app` in the installer, or have MDM own the key ACL (OQ2).
3. Jamf/SCEP-created key: does the payload set `-T` and the partition list (OQ2).
4. `purego` variant (cgo works).

### Not proven (the remaining gap)
- That the **real `/Library/Keychains/System.keychain`** is unlocked in the daemon's session at boot and after sleep/wake, with no password supplied. This is the key assumption behind row 22 in production. Needs a run on the real System keychain (imports a test identity, deleted afterwards).
- A Jamf/SCEP-created key: does the payload set `-T` and the partition list (OQ2).
- Rebuild/re-sign under launchd (row 18 covered it as a user).
- `purego` variant (cgo works).

### Still open
- purego (O1) variant not built; cgo works. Only matters for keeping `CGO_ENABLED=0` release builds.
- Real System keychain + root + `launchd`.
- Renewal re-resolve over time, locked keychain, expired identity negative cases.
