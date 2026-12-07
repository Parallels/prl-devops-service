# Feature Brief — TLS from the macOS Keychain, certificate hot reload, live config reload, low-downtime upgrade

| Field | Value |
|---|---|
| Issue | not opened yet — open once this brief and [plan.md](plan.md) are agreed |
| Feature folder | `.ai-agents/features/tls-keychain-and-live-reload/` |
| Status | **Plan and cards ready for implementation. Spike S1 (Keychain on macOS) DONE and recorded in [experiments.md](experiments.md); no production code written. Implementing agent starts at [tasks/00-implementation-guide.md](tasks/00-implementation-guide.md).** |
| Audience | Back-end, `Parallels/prl-devops-service`, sources under `src/` |
| Source | Customer request (Yijing, via Carlos Lapao) |
| Last verified against code | 2026-12-02, branch `dev` @ `41f652db` |

---

## 1. The request (verbatim, trimmed)

> We enabled TLS for the orchestrator-to-host connection and tested it with base64-encoded values for
> `TLS_CERTIFICATE` and `TLS_PRIVATE_KEY`. It worked.
>
> As we deploy the DevOps Service to more Mac hosts, we plan to use host certificates issued through our
> Venafi PKI, with enrollment and renewal automated through Jamf using SCEP. These certificates are stored
> in the macOS Keychain with **non-exportable private keys**.
>
> 1. Does the DevOps Service support using a certificate identity from the macOS System Keychain with a
>    non-exportable private key, **without requiring user interaction**? If not, could you add it, and what
>    timeline?
> 2. Can the service reload a renewed certificate without restarting? If a restart is required, does it
>    affect running VMs or jobs in progress? This can be extended to any change to `prldevops_config.yaml`
>    and to DevOps Service upgrades on hosts.

## 2. Decisions taken in the brainstorm (2026-12-02)

| # | Decision |
|---|---|
| D1 | **One feature, phased.** Workstream A (cert hot reload) ships first and alone, then B (Keychain), then C (config reload, soft restart, drain/upgrade). |
| D2 | Keychain access is **native Security.framework** (a `crypto.Signer` over a `SecIdentity`). The `security` CLI cannot sign a TLS handshake with a non-exportable key, so it is not an option. |
| D3 | Config reload goal is **everything possible, including module toggles**. Realised as three tiers (plan §5): hot-apply, soft restart in-process, process restart. Anything in tier 3 is documented, not hidden. |
| D4 | **No test host with a Venafi/SCEP/Jamf certificate exists and none can be obtained.** We build against a locally created non-exportable key in the System keychain, then ask the requesting customer to validate on a canary host. Every Keychain claim in docs and replies must say "validated by the customer canary" until they confirm. |
| D5 | The upgrade-downtime question is answered with engineering work (drain mode, orchestrator tolerance), not only documentation. |

## 3. What the code does today (verified)

| Fact | Where |
|---|---|
| Cert and key come only from base64 config/env values, parsed once with `tls.X509KeyPair` at listener start, static `Certificates` list. No reload. | `src/restapi/http_listener.go:433-437`, `src/restapi/http_listener.go:603-606` |
| Cert expiry is validated only by `ValidateTlsConfiguration`, a point-in-time check | `src/config/network.go:87-130` |
| Service runs as a **system LaunchDaemon** (root, no UI session) | `src/cmd/register_with_orchestrator.go:254` |
| Applying any config change today means `launchctl kickstart -k` | `src/cmd/register_with_orchestrator.go:258-276` |
| No file watcher, no SIGHUP. Only SIGINT/SIGTERM are handled. | `src/main.go:67`, `src/restapi/http_listener.go:556` |
| `config.Refresh()` exists but 165 call sites use `config.Get()`; many read once at startup | `src/config/main.go:213` |
| An in-process "restart" loop exists: listener shut down and rebuilt without exiting. It closes the port in between (10 s drain, then rebind). | `src/cmd/api.go:85-95`, `src/restapi/http_listener.go:554-597` |
| `POST /v1/config/tools/restart` exists | `src/controllers/config.go:50` |
| Orchestrator outbound TLS only handles trust (`InsecureSkipVerify`). No custom CA bundle, no client cert. | `src/orchestrator/get_hosts_health_check.go:46`, `src/orchestrator/websocket_client.go:147` |
| **All release builds are `CGO_ENABLED=0`, darwin included** | `.github/workflows/release*.yml:164`, `Makefile:135-157` |

## 4. Draft answers for the customer (do not send until reviewed)

1. **Keychain, non-exportable key:** not supported today. We plan to add it. It will be non-interactive only if
   the key's access control allows the service binary to sign without a prompt. We will document the exact
   import and ACL steps for Jamf. Timeline: set by the spike result (plan phase 0). No date yet.
2. **Renewed certificate without restart:** will be supported (phase 1 for file/env, phase 2 for Keychain).
   Today a restart is required.
3. **Does a restart affect running VMs?** No. VMs run inside Parallels Desktop, not inside this service.
   A restart **does** drop in-flight HTTP requests and, until verified in spike S3, possibly running jobs.
   The orchestrator sees the host as unhealthy for the restart window.
4. **Other config changes and service upgrades:** phased, see plan §5 and §6. Be explicit with the customer
   that "everything" is tiered and that a few settings (listen port, database driver) cannot be changed
   without dropping the listener.

## 5. Out of scope

- A custom CA bundle for the orchestrator's outbound TLS (decided not needed, 2026-12-02).
- Windows and Linux Keychain equivalents. Those platforms get file/env providers only.
- Anything about Parallels Desktop itself.
