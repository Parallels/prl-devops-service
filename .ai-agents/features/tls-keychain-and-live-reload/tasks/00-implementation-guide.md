# Implementation guide — read this first (for the implementing agent)

You are implementing the whole feature on a **non-macOS dev machine** (Linux or Windows). No Mac, no Keychain, no Parallels Desktop, no Venafi/SCEP/Jamf. A human validates on macOS at the end. Everything you cannot verify here is listed in §7: build it as specified, do not guess around it.

Read, in order: [../brief.md](../brief.md), [../plan.md](../plan.md), [../experiments.md](../experiments.md), then the card you are working on. Read the `AGENTS.md` of every `src/` package you touch (root `AGENTS.md` rules apply: layering, `basecontext.ApiContext`, swagger on every endpoint, files under ~500 lines, no secrets, no weakening auth, docs + `CHANGELOG.md` for behaviour changes). Do what the cards ask, nothing more.

## 1. Decisions already taken (do not reopen)

| # | Decision |
|---|---|
| D1 | One feature, phased: A cert hot reload, B Keychain, C config reload / soft restart / drain. |
| D2 | Keychain = native Security.framework `crypto.Signer`. The `security` CLI cannot sign. |
| D3 | Config reload goal "everything possible": Tier 1 hot-apply, Tier 2 in-process soft restart, Tier 3 process restart (plan §5). |
| D4 | No Venafi/Jamf test host. The customer validates on a canary; ship Keychain as **beta**. |
| D5 | Upgrade impact is engineering work (drain, orchestrator tolerance, ACL refresh), not only docs. |
| **D6** | **Keychain uses cgo (option O2), not purego.** Reason: it is proven on macOS (see `../reference/`), and `release.yml` already has a macOS job (`releases-macos-matrix`, `macos-latest`). Build tags: real code `//go:build darwin && cgo`; stub `//go:build !(darwin && cgo)`. |
| **D7** | **No new dependencies.** Change detection is a **poll** (stat + SHA-256 of the file, every interval), not `fsnotify`. It is rename-over safe and identical on all OSes. |
| **D8** | New admin endpoints require `constants.SUPER_USER_ROLE` (`WithRequiredRole`), as the tool-management routes in `src/controllers/config.go:82,90`. Note: `POST /config/tools/restart` (`:50`) has **no** explicit role/claim. Do not change it; mention it in your final report as something to check. |
| **D9** | The service **never handles a keychain password**. No env var, config key, file or flag for it. |

## 2. What you can and cannot do on this machine

| Can (Linux/Windows) | Cannot |
|---|---|
| Everything except the real Keychain layer: provider interface, holder, reloader, validation, config registry and reload, soft restart, drain, orchestrator tolerance, endpoints, docs, swagger, tests | Compile or run `keychain_darwin_cgo.go` (needs a Mac SDK) |
| Unit-test the **selection rule**, the **sign timeout**, the **error mapping**, the **OS filtering**, the **stub** | Run the real `SecKey*` calls |
| Cross-compile all targets (see §3) | Test `launchd`, sleep/wake, reboot, Jamf |

Therefore **structure the Keychain code so ~90% is pure Go and testable here** (card 04): only a thin file touches C. The CI job added in card 08 compiles and tests the cgo file on a GitHub macOS runner, which is your verification for it.

## 3. Verification commands (run before you finish any card)

```bash
cd src
go vet ./...
go test -count=1 -race ./restapi/... ./config/... ./security/... ./orchestrator/... ./jobs/... ./cmd/... ./controllers/...
# all OS targets from the PR workflow (CGO off, as a cross-build from Linux behaves). darwin takes the stub path:
for t in linux/amd64 linux/arm64 windows/amd64 darwin/amd64 darwin/arm64; do
  GOOS=${t%/*} GOARCH=${t#*/} CGO_ENABLED=0 go build ./... || { echo "BUILD FAIL $t"; exit 1; }
done
cd .. && make test && make build && make lint        # as AGENTS.md requires
make generate-swagger                                  # after controller annotation changes (also generate-postman)
```
`make test-integration` needs Postgres; run it if available, otherwise say so in your report.

## 4. Order and parallelism

```
01 spikes (S2, S3 only; S1 is DONE) ─┬─► 05 ─► 06 ─► 07
                                      │
02 ─► 03 ─────────────────────────────┤        (02/03 start immediately, no dependency)
02 ─► 04 ─► 04a ────────────────────► 08 (docs/CI, after every phase) ─► 09 (qa-runbook.md, finished last)
```
Safe parallel streams: [02→03], [01(S2,S3)→05→06→07], [04→04a]. Merge order that keeps `main` shippable: 02, 03 (Workstream A ships alone) → 04, 04a → 05 → 06 → 07 → 08 finishing touches.

## 5. API contract (proposed; match neighbouring controllers' style and add swagger)

| Endpoint | Role | Request | Response |
|---|---|---|---|
| `POST /v1/config/tools/reload` | SUPER_USER | optional `{"scope":"all\|tls\|config","dry_run":false}` | 200 `{"applied":[{"key","tier"}],"soft_restarted":["orchestrator"],"needs_process_restart":[{"key","reason"}],"tls":{CertInfo},"errors":[]}`. Validation error: 4xx `ApiErrorResponse`, **nothing changed**. Secrets are redacted in the body and in logs. |
| `GET /v1/config/tls` | SUPER_USER | none | `{"source","subject","issuer","serial","not_before","not_after","days_left","last_reload_at","last_reload_error"}`; no key material ever |
| `POST /v1/config/tools/drain` | SUPER_USER | `{"timeout_seconds":300}` (optional) | 202 `{"state":"draining","running_jobs":N}` |
| `POST /v1/config/tools/undrain` | SUPER_USER | none | 200 `{"state":"active"}` |
| `GET /health/probe` (exists, `restapi/health_controller.go`) | existing | none | add `"status":"DRAINING"` (HTTP 200) while draining; `"OK"` otherwise |

Orchestrator reads `/health/probe` (`orchestrator/get_hosts_health_check.go`): today anything other than `OK` becomes `"unhealthy"` (`GetHostHealthCheckState`). Card 07 adds a `draining` state and audits every consumer of `HealthyState` / `"unhealthy"` (`orchestrator/common.go`, `check_host_requirements.go`, the `delete_/clone_` operations that require `"healthy"`).

## 6. Facts you need (verified 2026-12-02)

| Topic | Fact |
|---|---|
| TLS today | `restapi/http_listener.go:433-460` builds `tls.Config{Certificates: ...}` once; http2 needs a `Clone()` (keep it). Options `EnableTLS/TLSPort/TLSCertificate/TLSPrivateKey` in `http_listener_options.go`; values read from config at `:603-606` via `GetBase64`. Validation helper `config/network.go:87-130`. Existing test pattern: `restapi/http_listener_tls_test.go` (builds a cert from `httptest.NewTLSServer`). |
| Config | `config/main.go`: `Get()` singleton, `Load()`, `Refresh()` (sets `isLoaded=false` and reloads, **not goroutine-safe**). Only **14** direct uses of the `c.config` struct, all in `config/main.go`; the 165 `config.Get()` call sites go through getters. So the atomic swap is a local change (guard with `sync.RWMutex` or `atomic.Pointer[ConfigFile]`). The real risk is callers that **cache a value at startup** (S2 finds them). |
| In-process restart | `cmd/api.go:85-95` loops `InitApi()`/`Start()` on `restapi.GetRestartChannel()`. `HttpListener.Restart()` (`http_listener.go:580-597`) signals itself SIGTERM, waits for `shutdown`, then `needsRestart<-true`. `WaitAndShutdown` gives a 10 s drain and closes listeners. |
| Router | `mux.NewRouter().StrictSlash(true)` in `NewHttpListener` (`:189`); handlers wrapped by `buildCORSHandler(config, l.Router)`; controllers registered through `controllers.RegisterV1Handlers/RegisterV2Handlers(ctx)` called from `startup/api.go:41-42`. |
| Jobs | Persisted in the DB (`data/models` Job with `State`, `OwnerNode`). A **stale-job watcher** already exists: `database/jobs_watcher.go` (`StartStaleJobWatcher`), `DetectStaleJobs`, `Recover`, `RecoverByNode` in `database/jobs.go`. S3 is therefore a **code-reading + sqlite test**, see card 01. Stop of the job manager: `jobs/main.go:75`. |
| Signals | `main.go:67` and `http_listener.go:556` handle SIGINT/SIGTERM only. `syscall.SIGHUP` compiles on Windows (never delivered there); still isolate SIGHUP in a small file and cross-compile (§3). |
| macOS service | LaunchDaemon, label constant in `cmd/register_with_orchestrator.go:254-276`; `launchctl kickstart -k system/<label>` applies config today. |
| CI | `release.yml` darwin build is job `releases-macos-matrix` on `macos-latest` with `CGO_ENABLED=0` (line ~164). Same pattern in `release_beta.yml` and `release_canary.yml`. `pull_request.yml` cross-builds linux/windows/darwin × arch from `ubuntu-latest` and runs `go test ./...` there. Run `rg -n "CGO_ENABLED" .github Makefile` and handle every darwin build. |
| Signing | Release is signed in CI with the company Developer ID (secrets), team ID almost certainly `4C6364ACXT` (confirm in `.github/workflows`; do **not** hardcode a personal identity). |

## 7. Left for the human to validate on macOS (do NOT try to emulate)

1. `keychain_darwin_cgo.go` against a real Keychain (the CI macOS job covers compile + non-keychain tests; real signing is the human's).
2. launchd daemon: no prompt, fail-fast `-25308`, System keychain, sleep/wake, reboot.
3. Upgrade behaviour of the ACL (card 04a) on the real System keychain.
4. Jamf/SCEP identity enrolment and what the payload sets on the key (OQ2).
5. Any behaviour involving `prlctl` / running VMs.

Deliver, for each, the **exact command or checklist** the human runs and the expected output: that is the QA runbook, card [09-qa-runbook.md](09-qa-runbook.md), written to `../qa-runbook.md`. Without it the feature is not done. Mark every Keychain doc line "beta, validated on a macOS canary".

## 8. Definition of done (every card)

- Code + table tests, `-race` clean, files under ~500 lines, no secret in any log/response/test fixture (generate test certs at runtime).
- All §3 commands pass, or the report states precisely which could not run and why.
- Swagger regenerated, docs page and `CHANGELOG.md` updated when behaviour changes.
- Final report to the user: what changed, what was verified here, what is left for macOS (§7), any plan deviation with the reason.

## 9. Keychain error mapping (card 04)

| OSStatus | Name | Meaning for the admin | Service behaviour |
|---|---|---|---|
| -25308 | errSecInteractionNotAllowed | keychain locked in this session or the binary is not trusted for this key; no UI possible | keep previous cert; error says "check -T trusted app and the team-ID partition list; locked keychain" |
| -25293 | errSecAuthFailed | authentication failed | same |
| -25300 | errSecItemNotFound | no identity matches the filter / no private key paired with the certificate | startup validation error; reload keeps previous cert |
| -25294 | errSecNoSuchKeychain | keychain path invalid | startup validation error |
| -25291 | errSecNotAvailable | Security services unavailable | keep previous cert, log |
| other | n/a | include the number and `SecCopyErrorMessageString` text | keep previous cert |
