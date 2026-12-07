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

## S2 — config cache inventory — 2026-12-03 (non-macOS, by code reading)

Method: every `*_ENV_VAR` constant in `constants/` was traced to its read
sites (`rg 'constants\.[A-Z0-9_]+_ENV_VAR'`, constructor and ticker audits,
`sync.Once` inventory). "hot" = re-resolved via `config.Get().GetKey/…` at
each use → a Tier 1 reload works as-is. "cached" = copied into a
long-lived struct/options/ticker/socket at startup → needs a subscriber or
the Tier 2 soft restart.

Ground truth that shapes the tiers:
- `GetKey` layer order (config/main.go:300-327): config file → CLI flag →
  env → **DB override resolver** (settings service). The settings service is
  the existing live-reload precedent; `Config.Refresh()` exists with **zero
  production callers** — the natural reload hook.
- `restapi` keeps a **second, independent config source** (common-go
  `ConfigurationService`, http_listener.go:198,602-606) that never sees the
  DB override layer — reload work must move those reads to `config.Get()`.
- The soft-restart machinery already exists: `cmd/api.go:84-94` restart loop
  + `HttpListener.Restart()`; `startup.Start` re-runs per restart tick.

### Cached-startup offenders (the subscriber list for task 05)
| offender | site | fix |
|---|---|---|
| `HttpListenerOptions` snapshot (port, TLS enable, TLS port, base64 cert/key, prefix) | restapi/http_listener.go:600-629, options :3-17 | cert part fixed by task 02 (holder re-reads per Load); the rest = Tier 2 |
| JWT options (`JWT_*` → `s.Options`) | security/jwt/main.go:28→233 `processEnvironmentVariables` | subscriber re-calls it |
| password options (`SECURITY_PASSWORD_*`) | security/password/main.go:49→170 | subscriber re-calls it |
| brute-force options (`BRUTE_FORCE_*`) | security/brute_force_guard/main.go:27→138 | subscriber re-calls it |
| orchestrator intervals `refreshInterval`/`fullRefreshInterval` | orchestrator/main.go:48-52 | Tier 2 (re-arm loops) |
| auto-refresh ticker | serviceprovider/parallelsdesktop/event_monitor.go:136-138 (start gated once at main.go:198) | Tier 2 |
| VM refetch ticker | orchestrator/vm_refetch_loop.go:36-38 | Tier 2 |
| placement reconciler ticker | placement/sweeper.go:78-79 (has Start/Stop) | Tier 2 |
| amplitude client + API key | telemetry/main.go:167-201 singleton | Tier 2 (nil + rebuild) |
| settings service `isOrchestrator/isHost` | settings/main.go:101-102 | Tier 2 |
| legacy JSON engine daemon intervals | data/main.go:90-99 | Tier 2 (deprecated engine) |
| reverse proxy host/port + sockets | reverse_proxy/main.go:82-91,879,1133; `Restart()` exists :494 | Tier 2 |
| log file handle | logs/logger.go:79-136 (`SetupFileLogger` once) | Tier 3 |
| `GetCurrentSystemUser` `sync.OnceValues` | helpers/os.go:38 | Tier 3 (process identity) |
| `nodeIDOnce` | helpers/node_id.go:48,62-70 (reset only in tests) | Tier 3 (identity) |
| CORS handler built once per server | restapi/http_listener.go:443,451,500,504 | Tier 2 |

`sync.Once` sites in handlers/managers/registries (orchestrator handlers ×8,
health/stats/logs services, eventEmitter…) are service singletons, not
config caches — no reload work.

### Per-key tier table (input to src/config/reload_registry.go)
Tier 1 (hot, 30 + 2 unused-1*): LOG_LEVEL(subscriber re-calls Config.LogLevel), TLS_DISABLE_VALIDATION,
DISABLE_CATALOG_CACHING, ORCHESTRATOR_PUBLIC_URL, CATALOG_CACHE_FOLDER,
CATALOG_CACHE_KEEP_FREE_DISK_SPACE, CATALOG_CACHE_MAX_SIZE,
CATALOG_CACHE_ALLOW_CACHE_ABOVE_FREE_DISK_SPACE,
CATALOG_ENABLE_PROVIDER_CREDENTIALS_OBFUSCATION, ENABLE_PACKER_PLUGIN,
ENABLE_VAGRANT_PLUGIN, SYSTEM_RESERVED_CPU/MEMORY/DISK, MAX_VMS_PER_HOST,
MAX_VMS_PER_HOST_MODE, DISABLE_CATALOG_PROVIDER_STREAMING, ENABLE_CANARY,
ENABLE_BETA, ENABLE_SSH_INSECURE_KEY, BASE_URL, DEVOPS_SOURCE,
DISABLE_URL_VALIDATION, URL_WHITELIST, GHOST_JOB_TIMEOUT_MINUTES,
PLACEMENT_RESERVATION_ENABLED, PLACEMENT_RESERVATION_TTL_MINUTES,
VM_CPU_ADMISSION_ENABLED, VM_CPU_OVERCOMMIT_RATIO, CATALOG_LOCAL_MAX_UPLOAD_MB,
CATALOG_COMPRESS_VM*, CATALOG_COMPRESS_VM_RATIO* (*no callers — registry "unused").

Tier 2 (soft restart, 46): API_PORT, API_PREFIX, TLS_ENABLED, TLS_PORT,
TLS_CERTIFICATE, TLS_PRIVATE_KEY (+ the new TLS_CERTIFICATE_SOURCE/_FILE keys,
TLS_CERT_RELOAD_INTERVAL is Tier 1 via the reloader), DISABLE_HTTP_WHEN_TLS,
ROOT_PASSWORD, MODE, USE_ORCHESTRATOR_RESOURCES,
ORCHESTRATOR_PULL_FREQUENCY_SECONDS, DATABASE_NUMBER_BACKUP_FILES,
DATABASE_BACKUP_INTERVAL_MINUTES, DATABASE_SAVE_INTERVAL_MINUTES,
DB_AUTO_MIGRATE, DB_MIGRATE_DRY_RUN, CORS_ALLOWED_HEADERS/METHODS/ORIGINS,
ENABLE_CORS, SYSTEM_AUTO_RECOVER_DATABASE, DISABLE_REVERSE_PROXY,
REVERSE_PROXY_PORT, REVERSE_PROXY_HOST, DISABLE_VM_CACHE_REFRESH,
VM_CACHE_REFRESH_INTERVAL_SECONDS, ORCHESTRATOR_VM_REFETCH_INTERVAL_SECONDS,
ENABLED_MODULES, JWT_SIGN_ALGORITHM, JWT_PRIVATE_KEY, JWT_HMACS_SECRET,
JWT_DURATION, SECURITY_PASSWORD_{MIN,MAX}_PASSWORD_LENGTH,
SECURITY_PASSWORD_REQUIRE_{LOWERCASE,UPPERCASE,NUMBER,SPECIAL_CHAR},
SECURITY_PASSWORD_SALT_PASSWORD (changing it invalidates existing hashes —
log a warning), BRUTE_FORCE_MAX_LOGIN_ATTEMPTS, BRUTE_FORCE_LOCKOUT_DURATION,
BRUTE_FORCE_INCREMENTAL_WAIT, PLACEMENT_RECONCILE_INTERVAL_SECONDS,
CATALOG_LOCAL_HTTP_ENABLED (route registration), CATALOG_LOCAL_PATH,
AMPLITUDE_API_KEY.

Tier 3 (process restart, 14): ENCRYPTION_PRIVATE_KEY (rotating orphans
encrypted rows), DATABASE_FOLDER, DB_TYPE, DB_PATH, DB_DSN, LOG_TO_FILE,
PRL_DEVOPS_LOG_TO_FILE, LOG_FILE_PATH, PRL_DEVOPS_LOG_FILE_PATH,
ORCHESTRATOR_NODE_ID, PD_CURRENT_USER, HMAC_SECRET (unused),
TOKEN_DURATION_MINUTES (unused), VIRTUAL_MACHINES_FOLDER (unused).

Total 92 keys = 32 + 46 + 14 ✔ (every constant in `constants/` classified,
answers OQ6).

Caveats: (a) anything read through the common-go `ConfigurationService`
bypasses the DB override layer — migrate to `config.Get()` in task 05/06;
(b) secrets (ENCRYPTION_PRIVATE_KEY, JWT_*, DB_DSN, ROOT_PASSWORD,
HMAC_SECRET) stay out of any settings-DB override path, matching
settings/catalog.go policy; (c) settings/catalog.go currently flags
LOG_LEVEL/ENABLE_CANARY/ENABLE_BETA RequiresRestart — flip once the Tier 1
subscriber exists; (d) reverse-proxy timeout keys
(`REVERSE_PROXY_*_TIMEOUT`, read as literals, reverse_proxy/main.go:60-77)
are per-call reads but land in `http.Server` fields at construction →
Tier 2 in effect.

## S3 — jobs across a restart — 2026-12-03 (code + sqlite test, Linux)

Test: `src/database/jobs_restart_spike_test.go` (kept). File-backed sqlite,
close+reopen = restart; clock skew through the `g.nowFn` seam, zero sleeps.
Run: `cd src && GOTMPDIR=$PWD/.g go test -count=1 -run RestartSpike ./database/...` → ok.

| question | answer (file:line) |
|---|---|
| where job state lives | GORM row `jobs` (data/models/job.go:5-31): State, OwnerNode, Progress, Steps (serializer:json), Message/Error/Result. No in-process registry — the row is the whole truth (jobs/main.go only talks to DatabaseService). |
| states | constants/jobs.go:6-11: init, pending, running, completed, failed, skipped. Recovery/watcher only consider running+pending. |
| process dies mid-job | Row survives intact (verified: close+reopen returns byte-identical state/progress/steps). Two DB-side mechanisms then act: (a) boot sweep `recoverOngoingJobs` (database/jobs.go:314-342, called from startup/main.go:176-207, node-scoped `RecoverOngoingJobsForNode` with `helpers.NodeIDAliases()`, fallback `RecoverOngoingJobs`) → failed + "Service crashed or was restarted", progress preserved, **silent** (no JOB_UPDATED, no placement hook); (b) stale watcher (database/jobs_watcher.go, 5 s tick) → `DetectStaleJobs` (jobs.go:352-407): running/pending silent for > `GHOST_JOB_TIMEOUT_MINUTES` (default 5 min, config/database.go:46-52) → failed with the timeout reason + JOB_UPDATED via the registered handler (jobs/main.go:63-67). |
| owner never returns | reaped by (b) ~5 min after last progress update. No "owner gone ⇒ fail its jobs" logic. Cluster-wide `RecoverOngoingJobs` (legacy path) fails **every node's** jobs — drain must use the node-scoped variant (test 2 pins this). |
| resumable? | No resume machinery. Recovery = recover-as-failed. Progress paths refuse to leave a terminal state (jobs/main.go:148-241) — one hole: `MarkJobCompleteWithRecord` (:313) lacks the guard, so a still-running HOST job finishing after an orchestrator restart can flip the orchestrator row back to completed via host_job_event_handler.go:106-112 (durable job links, orchestrator/registry/job_link_registry.go). |
| orchestrator view after restart | `GetHostHealthProbeCheck` (orchestrator/get_hosts_health_check.go:19-85), 3 s timeout, `GetHostHealthCheckState` :109-119 maps anything but `OK` to `"unhealthy"` — **one-shot, no threshold/hysteresis**; the persisted State is written by the pull loop (orchestrator/main.go processHost :302-379, period `ORCHESTRATOR_PULL_FREQUENCY_SECONDS` default 30 s; websocket-connected fresh-updated hosts skip probing up to 3× interval), and `fullRefreshHost` (:385-401, every 300 s) force-sets `healthy` after a successful hardware fetch. |

Conclusion: a restart affects jobs in progress, but the blast radius is
bounded and the machinery exists — **reuse, do not build**:
1. "mark interrupted on startup" already exists (a); drain should call
   `RecoverOngoingJobsForNode` explicitly at the end of drain (and/or
   `StopStaleJobWatcher`) rather than add a parallel state machine.
2. Gaps worth closing (small): boot sweep emits no JOB_UPDATED (UI learns on
   refetch); recovery/stale transitions bypass `notifyJobTerminal`, so
   placement capacity reclamation rides the 30 s reconciler (120 min lease)
   instead of the terminal hook; consider a distinct "interrupted by drain"
   reason so operators can tell planned from crash.
3. Health is not a drain signal: a draining host still answering
   `/health/probe` reads healthy (and fullRefreshHost re-marks healthy) —
   task 07 needs an explicit state (`DRAINING` + orchestrator-side
   exclusion), not health.
Not testable here (canary): child `prlctl` process behaviour after SIGTERM
while a real clone/pull runs.

## S4 — Upgrade survival + ACL refresh on the real System keychain — procedures (task 04a, human-run on macOS)

Task 04a items 1, 2 and 5 run **only** on a macOS host (Jamf/SCEP canary preferred). They are
written as exact procedures; the Linux side of task 04a (the `prldevops tls trust` command, the
-25308 failure UX, unit tests) shipped in this feature branch already.

### S4.1 — Upgrade experiment (item 1)

Prereqs (one-time, on the canary host):
```
# two Developer ID (team 4C6364ACXT) signed builds of the spike, different bytes:
codesign -dvv BIN_A 2>&1 | grep TeamIdentifier   # must print 4C6364ACXT for BOTH
```
Run (root, real System keychain, throwaway identity `prl-spike-s1d-delete-me`, auto-removed):
```
BIN_A=/path/signed-build-1 BIN_B=/path/signed-build-2 \
PRLDEVOPS=/path/prldevops \
sudo -E bash .ai-agents/features/tls-keychain-and-live-reload/reference/run-as-root-system.sh
```
Sequence recorded to the console + `$W/results.txt` (paste under this section when run):

| step | what it is                     | expectation before this experiment | result |
|------|--------------------------------|----------------------------------|--------|
| E1   | signed A at stable path        | ALLOWED (S1d)                    | ⬜     |
| E2a  | plain replace, same path/team, new bytes | ? (row 13: `-T <path>` broke after rebuild) | ⬜ |
| E2b  | after re-running trust (`prldevops tls trust`, fallback raw `set-key-partition-list`) | ALLOWED | ⬜ |
| E3   | same bytes, different path     | ? (-T path dependence)           | ⬜     |

Decision the result feeds: if E2a is ALLOWED, the team-ID partition list already covers upgrades
and the installer needs no extra step; if E2a is BLOCKED but E2b ALLOWED, the **installer /
self-upgrade must re-run `prldevops tls trust --team-id=4C6364ACXT`** after replacing the binary
(item 2 route a). E3 tells us whether anything still keys on the binary path.

### S4.2 — ACL refresh without the System keychain password (item 2)

`security set-key-partition-list` on `/Library/Keychains/System.keychain` is attempted with the
**empty password** (what the reference script already does; `prldevops tls trust` does the same —
it never takes or stores a password, D9). Candidates, in the order to try, record which works:

1. Empty-password partition list as root — result: ⬜ (script prints `partition list SET/NOT SET`)
2. Installer re-runs identity trust for the new binary: re-import with `-T <binary>` (needs the
   `.p12`; the service itself never has it) — result: ⬜
3. MDM-owned key ACL (Jamf configuration profile / SCEP payload, OQ2): if MDM can set the key
   partition list or `apple-tool:,apple:,codesign:` access at enrolment, items 1–2 disappear —
   result: ⬜ (ask the Jamf team; the earlier `security import ... -T` route alone breaks on
   rebuild, rows 13)

### S4.3 — QA runbook checks to carry into task 09 (item 5)

On the Jamf/SCEP-enrolled canary host, after switching to a keychain-served certificate:
- [ ] **Sleep/wake**: `pmset sleepnow`, wake, then `curl -k https://<host>:8884/v1/health/probe`
      and a `tls handshake` via `openssl s_client -tls1_3`: must still serve, no -25308 in logs
      (keychain lock state survives sleep; relogin as root not required for System keychain).
- [ ] **Reboot**: daemon comes back (launchd), TLS serves WITHOUT any unlock or login (S1d);
      `prldevops tls inspect --label=<CN>` shows the identity and test-sign OK.
- [ ] **Upgrade**: replace the signed binary in place (same team ID), restart the launchd job
      (`launchctl kickstart -k system/com.parallels.devops-service`); TLS must serve; if it fails
      with -25308, `GET /v1/config/tls` `last_reload_error` must say "binary no longer trusted
      for this key; run 'prldevops tls trust'" while the previous cert keeps serving; after
      `prldevops tls trust --team-id=4C6364ACXT` + reload, back to OK.
