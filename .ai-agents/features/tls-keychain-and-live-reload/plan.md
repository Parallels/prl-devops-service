# Plan — TLS from the macOS Keychain, certificate hot reload, live config reload, low-downtime upgrade

Brief: [brief.md](brief.md). Status: **draft, nothing implemented, no spike run.**
Paths are relative to the repo root.

## 1. Goals and non-goals

| Goal | Measure |
|---|---|
| G1 A renewed certificate is served to new TLS connections with **zero dropped connections and no restart** | Handshake test during swap: no failed handshake, no listener close |
| G2 A host can use a Keychain identity whose key is **non-exportable**, with **no UI prompt** from a root LaunchDaemon | Failure is a clear error, never a hang or a dialog |
| G3 Config file changes apply **without process restart wherever possible**; the rest is named | Per-key table (§5) is generated from code and tested |
| G4 A service upgrade or forced restart has a **bounded, observable** impact on running jobs and on the orchestrator's view of the host | Drain state visible to the orchestrator; no VM state flaps |
| G5 Failure is safe | A bad new cert or bad new config never replaces a working one |

Non-goals: see brief §5.

## 2. Architecture

```
                 +---------------------------+
 file / env ---> |  CertificateProvider      |      tls.Config.GetCertificate
 keychain   ---> |  (interface, per source)  | ---> reads atomic.Pointer[tls.Certificate]
                 +-------------+-------------+      (no lock on the handshake path)
                               ^
                               | Reload() on: timer, SIGHUP, POST /v1/config/tools/reload,
                               |              mtime+hash poll of the cert/config files (no new dependency)
                 +-------------+-------------+
                 |  Reloader                 |  validate -> swap -> log; on error keep old
                 +---------------------------+
```

New package `src/security/tlsprovider/` (or `src/restapi/certprovider/`; decide in task 02, the rule is that
`restapi` imports it, never the reverse).

```go
type CertificateProvider interface {
    Name() string                       // "env", "file", "keychain"
    Load(ctx basecontext.ApiContext) (*tls.Certificate, CertInfo, error)
}
type CertInfo struct { Subject, Issuer, Serial string; NotBefore, NotAfter time.Time; Source string }
```

- The listener calls `GetCertificate` on a `*tls.Config` that reads an `atomic.Pointer[tls.Certificate]`.
  A handshake sees either the complete old or the complete new certificate. This is the "cache during
  reload" answer.
- `Reloader.Reload` validates **before** the swap: key matches the leaf, chain parses, `NotBefore <= now <
  NotAfter`, leaf not older than the current one unless forced. On any failure the old certificate keeps
  serving, an error is logged once per distinct failure, and `lastReloadError` is exposed.
- Expiry: log a warning at 30, 14, 7 and 1 days; expose `notAfter` on the existing config/health endpoint.
- The listener already clones its `tls.Config` for http2 (`http_listener.go:445-460`); keep that. Only the
  `Certificates` field becomes `GetCertificate`.

### 2.1 OS filtering

| Source | darwin | linux | windows |
|---|---|---|---|
| `env` (base64, today) | yes | yes | yes |
| `file` (PEM paths) | yes | yes | yes |
| `keychain` | yes (file `_darwin.go`) | rejected at config validation | rejected at config validation |

`keychain` code lives behind `//go:build darwin`; other platforms get a stub that returns
`ErrUnsupportedPlatform`. `TLS_CERTIFICATE_SOURCE=keychain` on a non-darwin host fails **at startup
validation** with an explicit message, not at first handshake. Default when unset: `env` if
`TLS_CERTIFICATE` is set, so existing deployments do not change behaviour.

## 3. Workstream B — Keychain identity (the hard part)

**Config (proposed names, keep the `TLS_` prefix of the existing keys, `src/constants/main.go`):**
`TLS_CERTIFICATE_SOURCE` (`env|file|keychain`), `TLS_KEYCHAIN` (`system` default, or a path),
`TLS_KEYCHAIN_IDENTITY_LABEL` or `TLS_KEYCHAIN_IDENTITY_SHA1`, `TLS_KEYCHAIN_ISSUER_CN` (optional filter),
`TLS_CERT_RELOAD_INTERVAL` (default 60 s).

**Selection rule (SCEP renewal creates a new identity, often with the same subject):** among identities
matching the label/hash/issuer filter, discard expired and not-yet-valid, pick the **latest `NotBefore`**.
Re-resolving on every reload is what picks up a renewal. A pinned `SHA1` disables this (documented).

**Signing:** a `crypto.Signer` wrapping `SecKeyRef`. `Public()` returns the leaf's public key.
`Sign()` calls `SecKeyCreateSignature` with the algorithm chosen from the key type and the
`crypto.SignerOpts` (RSA-PSS, RSA-PKCS1v15, ECDSA-X962). The key never leaves the Keychain.

**No-prompt rule:** every Keychain query sets `kSecUseAuthenticationUI = kSecUseAuthenticationUIFail`
(or the current non-deprecated equivalent) so a missing ACL returns `errSecInteractionNotAllowed` instead of
raising a dialog nobody can answer on a headless host. The error text must tell the admin the remediation.

**ACL reality (the main risk). Spike S1 results are in [experiments.md](experiments.md): route 1 (`-T <path>`) breaks on rebuild; route 3 (`-A`) works; **S1b: `-T <app>` + team-ID partition list is a proven gate that survives rebuilds; `-A` bypasses it.** Production team ID is probably `4C6364ACXT` (to confirm).** a non-exportable key imported by an MDM/SCEP payload carries an access list.
Whether a root LaunchDaemon binary can use it silently depends on that list and on the binary's code
signature. Ways to make it work, to be proven in spike S1 and documented as Jamf steps:
1. Key access group / ACL that trusts `prldevops` by signature (the release binary is signed with a Mac
   certificate; S1 records the identifier and team ID and checks they survive upgrades).
2. `security set-key-partition-list -S apple-tool:,apple:,teamid:<ID> -s -k <pw> <keychain>` on the key.
3. Jamf SCEP payload setting "allow all apps to access" for the key (weakest, customer's call).

**cgo problem (found in this brainstorm):** Security.framework is a C API. Release builds are
`CGO_ENABLED=0` (`.github/workflows/release.yml:164`), cross-built, and `src/` already ships darwin builds
from that path. Options:

| Option | Pro | Con |
|---|---|---|
| O1 `purego` (dlopen Security.framework and CoreFoundation, no cgo) | keeps `CGO_ENABLED=0` and the current pipeline | hand-written bindings for ~10 functions and CF types; more code to get right; third-party dep |
| O2 cgo, build darwin on a macOS runner with `CGO_ENABLED=1` | plain, documented API usage | release workflow change, darwin no longer cross-built from linux, two build modes to maintain |
| O3 small signed helper binary spoken to over a unix socket | isolates cgo and the ACL/signing identity | second artefact, IPC on the handshake path, install and upgrade complexity |

**Decision D6 (after S1): O2, cgo.** The cgo signer is proven on macOS (`reference/`), and `release.yml` already
has a macOS runner job that can build with `CGO_ENABLED=1`. Real code is `//go:build darwin && cgo`; every other
build gets a stub that fails **loudly at startup** if `TLS_CERTIFICATE_SOURCE=keychain` (never a silent fallback),
so a `CGO_ENABLED=0` darwin release cannot quietly lose the feature. CI gets a macOS job that compiles and tests
the cgo file. purego stays a fallback only if cgo proves unworkable.

**Testing without the customer's PKI (D4):** on a dev Mac, create an RSA and an ECDSA key with
`kSecAttrIsExtractable=false`, wrap a self-signed (and a CA-signed) cert, import both into the System keychain
via `security`, and run the daemon under `launchd` as root. That proves non-exportable use, the no-prompt
path and renewal re-resolution. It does **not** prove the Venafi/SCEP ACL. That is the canary (§8).

## 4. Workstream A — certificate hot reload (ships first, no Keychain)

`env` and `file` providers, the `Reloader`, timer + SIGHUP + `POST /v1/config/tools/reload` +
a poll (stat + SHA-256) of the PEM files, validation, expiry warnings, `notAfter`/`lastReloadError` on the config endpoint,
docs. For `env` source the value only changes when the config file changes, so it depends on the Tier 1
config reload in §5 for the file-watch trigger; until then the endpoint/SIGHUP/timer re-read the config.

## 5. Workstream C — config reload ("everything possible")

Three tiers. Every config key is classified in **one registry** (`src/config/reload_registry.go`), a table
of `key -> {Tier, Subscriber}`. A test fails if a key in `constants` has no entry, so nothing is silently
unclassified.

| Tier | Meaning | Examples (to be confirmed in spike S2) | Downtime |
|---|---|---|---|
| 1 Hot-apply | value read through an accessor each time, or a subscriber is called with old/new | TLS cert, log level, orchestrator intervals, feature flags, timeouts | none |
| 2 Soft restart (in-process) | a component is stopped and started again inside the process; **the listening socket stays open** | enabled modules, API prefix, CORS, TLS on/off, reverse-proxy config | no refused connections; in-flight requests finish |
| 3 Process restart | cannot change without a new process | listen port, database driver/DSN, `go.work`-level things, binary upgrade | listener gap, see §6 |

**Trigger:** a poll of `prldevops_config.yaml` (stat + SHA-256 every `CONFIG_RELOAD_INTERVAL`, default 5 s, rename-safe; decision D7: no fsnotify dependency), SIGHUP, and
`POST /v1/config/tools/reload`. The reload is: parse into a **new** `ConfigFile`, validate fully, diff against
the live one, build a change set, apply tiers in order, return and log `{applied, softRestarted,
needsProcessRestart}`. A parse or validation error aborts the whole reload and keeps the old config (G5).
There is no half-applied state: Tier 1 and 2 subscribers must be able to veto in a "prepare" step before any
"commit".

**The 165 `config.Get()` call sites:** do not rewrite them. `Get()` already returns a singleton; swap the
singleton's inner `ConfigFile` pointer atomically so every later read sees the new values. The work is
finding code that **caches** a value at startup (struct fields, `sync.Once`, closures) and moving it to a
subscriber or an accessor. Spike S2 produces that list. It is the biggest unknown in the estimate.

**Module toggles (Tier 2):** route registration happens once at startup today. Make the HTTP handler an
`atomic.Pointer[http.Handler]`; a module change builds a **new router** with the new module set and swaps it.
Each module service needs `Start/Stop` that is idempotent: `orchestrator.Stop` (`src/orchestrator/main.go:242`)
and `jobs.Stop` (`src/jobs/main.go:75`) exist; `catalog`, `reverse_proxy` need checking. Order: build new
router and start new module services, swap, drain and stop removed modules. Disabling a module with running
work (orchestrator with in-flight jobs) follows §6 drain rules.

**Listener keeps its socket:** a `net.Listener` wrapper whose `Close()` is a no-op until final exit, handed to
the next `http.Server` (`Serve(l)`) so a Tier 2 restart never closes the port. This is what removes the gap
that `Restart()` has today (`http_listener.go:580-597`).

## 6. Upgrade and restart behaviour (G4)

Honest limits first: replacing the binary needs a new process. Zero **refused** connections on a single
LaunchDaemon label is only possible with a listener-fd handoff or `SO_REUSEPORT`, both fragile under launchd
(`KeepAlive` tracks one PID). So the plan targets **bounded, visible, safe** rather than literally zero:

1. **Drain mode** (new): `POST /v1/config/tools/drain` or on SIGTERM. The service stops accepting **new**
   jobs and long operations (503 + `Retry-After`), reports `draining` through the host health/event path,
   waits for running jobs up to `DRAIN_TIMEOUT` (default 5 min), then exits.
2. **Orchestrator tolerance:** a host in `draining` or failing N consecutive health checks keeps its last
   known VM state (cache) and is not selected for new VMs; it is **not** marked unhealthy-and-flushed. This
   is the other meaning of "caching during reload" and it removes VM state flapping for the whole fleet.
3. **Jobs across restart:** spike S3 answers whether jobs in `jobs/` survive a process exit (is state in the
   DB, are they resumed, or marked failed). The customer question "does it affect jobs in progress" is
   answered from that result. If jobs are lost, add "mark interrupted on startup" so state is not stale.
4. **Upgrade procedure:** documented sequence (drain, wait, replace binary, `launchctl kickstart`, orchestrator
   re-admits). Zero-gap handoff via listener-fd passing stays a **stretch task**, only if the launchd
   behaviour proves workable in a spike.

## 7. Phases

| Phase | Content | Ships alone | Size |
|---|---|---|---|
| 0 | Spike S1 (Keychain signer + ACL + cgo decision) **DONE**, see experiments.md. S2 (config cache inventory) and S3 (jobs across restart, by code + Linux test) remain, card 01 | no | S |
| 1 | Cert provider + hot reload, env/file (tasks 02, 03) | **yes**, answers customer Q2 for cert | M |
| 2 | Keychain provider (task 04) | yes, after canary | L |
| 3 | Config registry + Tier 1 reload + trigger endpoints (task 05) | yes | M-L |
| 4 | Tier 2 soft restart, handler swap, listener keep-alive, module toggles (task 06) | yes | L |
| 5 | Drain, orchestrator tolerance, upgrade runbook (task 07) | yes | M |
| 6 | Docs, swagger, CHANGELOG, QA runbook, canary hand-off (task 08) | with each phase | S each |

Tasks: [tasks/](tasks/).

## 8. Validation without a Venafi host (D4)

| Layer | How | Proves |
|---|---|---|
| Unit | table tests for validation, selection rule, registry completeness, debounce | logic |
| Local Mac | non-exportable key in System keychain, daemon under `launchd` as root, renew by importing a newer identity | G1, G2 non-interactive path, re-resolve on renewal |
| Failure injection | corrupt PEM, expired cert, mismatched key, locked keychain, missing ACL | G5, error text |
| **Customer canary** | customer runs a build on one enrolled host with their SCEP identity and reports the result | the real ACL on a Jamf/SCEP/Venafi identity |

Ship Keychain behind `TLS_CERTIFICATE_SOURCE=keychain` as **beta** until the canary confirms. Provide the
customer a checklist and a diagnostic command (`prldevops tls inspect`) that prints which identity was
selected, the ACL result of a test sign, and `notAfter`, so a failed canary is debuggable remotely.

## 9. Risks

| # | Risk | Mitigation |
|---|---|---|
| R1 | Silent signing needs an ACL we cannot reproduce. **S1c: works for a root launchd daemon with `-T` + `teamid` partition list once the keychain is unlocked in the daemon session; denial fails in 0 s with `-25308`. S1d: also works on the REAL System keychain as a launchd daemon with no unlock. Idle relock tested OK (330 s). Remaining: sleep/wake and reboot (canary), upgrade survival (partition list cannot be set without the System keychain password), Jamf/SCEP ACL.** | beta flag, `tls inspect` diagnostics, documented 3 ACL routes, canary |
| R2 | cgo vs release pipeline | S1 decision O1/O2 before any other Keychain work |
| R3 | Cached startup config makes "everything reloads" false | S2 inventory; registry test; Tier 3 is explicit. Narrowed: only 14 direct struct reads in `config/main.go`; risk is callers that cache values |
| R4 | Router swap races with in-flight requests | atomic handler pointer, old router drained by `http.Server` semantics; race tests (`make test-race`) |
| R5 | Module disable with active work | drain rules in §6, veto in prepare step |
| R6 | Reload endpoint is a new privileged action | claims/role check like `/config/tools/restart`; audit log line; rate limit |
| R7 | Signing identity must stay stable across releases or ACL route 1 breaks on upgrade | binary is signed (OQ1); S1 records the identifier/team ID; add a release check that it does not change |

## 10. Open questions

| # | Question | Needed by |
|---|---|---|
| OQ1 | ~~Is the release `prldevops` binary code-signed?~~ **Answered 2026-12-02: yes, signed with a Mac certificate.** Still to confirm in S1: the exact identifier and team ID, and that a `kickstart`ed LaunchDaemon run keeps that signature (ACL route 1 matches on it). | S1 |
| OQ2 | Does the customer's Jamf SCEP payload let us pick the key's ACL? **Working assumption (user, 2026-12-02): yes.** Carlos will confirm with the customer. If wrong, route 1/2 may be unavailable; re-plan before the canary. | before phase 2 canary |
| OQ3 | Reload default for `TLS_CERT_RELOAD_INTERVAL`: is 60 s acceptable for them? | phase 1 |
| OQ4 | ~~CA bundle option for the orchestrator~~ **Decided 2026-12-02: not needed.** Removed from scope. | closed |
| OQ5 | Is mTLS (client certs from the Keychain on the orchestrator side) wanted later? Not in this plan. | later |
| OQ6 | Which settings besides port and DB may the product accept as Tier 3? | S2 |
