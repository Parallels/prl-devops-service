# Task 09 — macOS QA runbook (deliverable: `../qa-runbook.md`)

**Depends on: 02-08 (write incrementally, finish last) · size: M**

Read [00-implementation-guide.md](00-implementation-guide.md) first. The human validates the whole feature on a Mac using **only this runbook**. You cannot run it; write it so someone who did not build the feature can run it and decide pass/fail without asking you.

## Format (follow `vm-devices-api-v2/tasks/09-qa-runbook.md` if present for tone)

`../qa-runbook.md` with: **Prerequisites**, **Build and sign**, one **scenario table**, **Cleanup**, **Report-back template**.

| Section | Must contain |
|---|---|
| Prerequisites | macOS version, admin/`sudo`, Parallels Desktop optional (only Q10), `openssl` choice (`/usr/bin/openssl` LibreSSL; Homebrew OpenSSL 3/4 cannot build a p12 `security import` accepts), free ports, how to get the binary: CI macOS artifact or `CGO_ENABLED=1 go build` then sign with the **company** Developer ID (team `4C6364ACXT`, never a personal identity); ad-hoc builds do not predict the ACL |
| Build and sign | exact commands, plus `codesign -dv --verbose=4`, `codesign -d -r-` and `codesign --verify --strict` to record the team ID and designated requirement |
| Each scenario | `ID`, goal, exact commands (copy-paste), **expected output**, pass/fail rule, cleanup. No step may need a password to be typed into a command line, a config file or the report. Test identities are named `*-delete-me` and each scenario ends with the exact removal command |
| Cleanup | removes every test identity (`security delete-identity -c <CN> /Library/Keychains/System.keychain`), plist, temp dirs, restores config |
| Report-back | table `ID / PASS|FAIL|SKIP / evidence (command output or log lines)`, the macOS version, binary version, signing team ID |

## Required scenarios (minimum; add more if a card introduces behaviour)

| ID | Scenario | Pass rule |
|---|---|---|
| Q1 | Cert hot reload, `env`/`file` source: serve cert A, replace with cert B, trigger by timer, SIGHUP and `POST /v1/config/tools/reload`, while a loop of `openssl s_client` runs | served serial changes to B; **zero failed handshakes**; no restart (PID unchanged) |
| Q1b | `file` source with a certbot-style layout (`live/` symlinks into `archive/`): renew by repointing the symlinks, once cert-first and once key-first | no failed handshake at any point; old cert keeps serving during the mismatch window; new cert served after the pair is consistent; no error log on a single transient poll |
| Q2 | Bad new cert (corrupt PEM, expired, key mismatch) | old cert keeps serving; `lastReloadError` set (`GET /v1/config/tls`); one error log per distinct failure |
| Q3 | Keychain identity: import self-signed identity with `security import ... -x` (non-extractable), `TLS_CERTIFICATE_SOURCE=keychain`; run `prldevops tls inspect` | key export attempt fails (`The contents of this item cannot be retrieved`); `tls inspect` shows the selected identity and a successful test-sign; handshake TLS 1.2 and 1.3, ECDSA and RSA |
| Q4 | **Root LaunchDaemon on the real System keychain, no unlock**: adapt `../reference/run-as-root-system.sh` to the real binary | signed binary ALLOWED with no dialog; ad-hoc copy BLOCKED in ~0 s with `-25308` |
| Q5 | Denied/locked key: binary not trusted for the key | service keeps the previous cert, error text names `-T` trusted app, the team-ID partition list and a locked keychain; no hang (reply within the sign timeout) |
| Q6 | Idle relock: probe, wait 330 s, probe | still signs, no password |
| Q7 | Renewal: import a **newer** identity with the same CN | served serial changes within `TLS_CERT_RELOAD_INTERVAL` without restart or failed handshake; an expired or not-yet-valid newer one is ignored |
| Q8 | Upgrade (card 04a): replace the binary (same team ID, new build, same path), then run `prldevops tls trust` if needed | documented outcome: signs, or clear error + the exact fix command that works; record which |
| Q9 | Config reload: change a Tier 1 key (e.g. log level) and a Tier 2 key (a module toggle) in `prldevops_config.yaml`; change a Tier 3 key (listen port) | Tier 1 applies with no restart; Tier 2 applies with **zero refused connections** during a `curl` loop; Tier 3 is reported in `needs_process_restart` and not applied; an invalid YAML changes nothing |
| Q10 | Drain and upgrade: start a long job (VM clone or catalog pull), `POST /v1/config/tools/drain`; watch `/health/probe` and the orchestrator host state; replace binary and `launchctl kickstart -k system/<label>` | probe shows `DRAINING`; orchestrator keeps last VM state and does not select the host; new jobs get 503 + `Retry-After`; running VMs unaffected (`prlctl list -a` before/after); job outcome matches the documented behaviour |
| Q11 | Sleep/wake and reboot with the daemon installed | signs after wake and after reboot with no interaction; record if it does not |
| Q12 | Customer canary pack: the short procedure the customer runs on one Jamf/SCEP-enrolled host | produces `prldevops tls inspect --json` output, the ACL result of a test sign, `notAfter`, `codesign -dv` of the installed binary, and the Jamf payload ACL settings; says exactly what to send back |

## Rules for the runbook

- Never print, store or ask for a keychain, p12 or API token value; use `read -rs VAR` and `unset`.
- State what each scenario proves **and what it does not** (e.g. Q3-Q7 use self-signed test identities, not Venafi/SCEP: only Q12 does).
- Mark Keychain sections "beta, validated on a macOS canary".
- Keep every command runnable as written; list the expected output next to it.
