# Task 04a — Keychain ACL provisioning and upgrade survival

**Depends on: 04 · blocks: 08 · size: M**

Read [00-implementation-guide.md](00-implementation-guide.md) first (decisions, verification commands, what you cannot test off-macOS).

Off-macOS split: items 3 and 4 (command `prldevops tls trust`, error text, `lastReloadError`) are buildable and unit-testable here; items 1, 2 and 5 are procedures the **human** runs on macOS: write them as exact scripts/checklists (extend `../reference/run-as-root-system.sh`), do not attempt them yourself.

Why: S1b/S1d proved `-T <binary>` plus the team-ID partition list works and survives a rebuild on a user keychain, but on the real System keychain we **cannot set the partition list** (its password is machine-generated), and `-T <path>` alone broke after a rebuild (experiments row 13). A service upgrade can therefore make the daemon fail with `-25308` until trust is re-established.

Deliverables
1. **Upgrade experiment on the real System keychain** (extend `spike/keychain-https/run-as-root-system.sh`): after an upgrade-style replace of the binary (same team ID, new bytes, same path), does the daemon still sign? Try in order: (a) plain replace; (b) installer re-runs `security import`-style trust (`-T`) for the new binary; (c) a different path.
2. **Find a way to set or refresh the ACL without the System keychain password**: candidates are a root `security add-trusted-app`-style step in the installer/`prldevops` self-upgrade, MDM-owned key ACL, or running the ACL step as part of identity enrolment. Record what works.
3. **Provisioning doc and command**: `prldevops tls trust` (or documented script) that grants the running binary access to the configured identity, safe to re-run after every upgrade. Never takes or stores a keychain password.
4. **Failure UX**: on `-25308` after an upgrade, `lastReloadError` and `prldevops tls inspect` say exactly "binary no longer trusted for this key; run <command>" and the service keeps serving the previous certificate (cached) until the next successful reload.
5. Add to the QA runbook: sleep/wake and reboot checks, and the upgrade check, on a Jamf/SCEP-enrolled canary host.

Open dependency: what the Jamf SCEP payload can set on the key (OQ2). If MDM can own the ACL, items 2 and 3 shrink.
