# Canary hand-off pack — TLS Keychain & live reload

> **STATUS: DRAFT FOR HUMAN REVIEW — do not send to the customer as-is.**
> Reviewed by: ____  Date: ____

Everything the customer needs for the macOS Keychain beta canary, plus the draft replies
promised in brief §4 (verbatim base, updated for what shipped).

## 1. Draft reply to the customer (brief §4, updated for what shipped)

> **Keychain, non-exportable key.** Supported now in beta on macOS. `TLS_CERTIFICATE_SOURCE:
> keychain` serves the certificate with the private key held in the Keychain — signing happens
> inside the Keychain, the key material never enters the service's memory. The key is imported
> non-extractable (`security import ... -x`) and signing stays non-interactive as long as the
> service binary is named in the key's access control list (`-T /path/to/prldevops`, delivered
> via Jamf). After a binary upgrade, re-grant the ACL with `prldevops tls trust`.
> Note: the service never handles a Keychain password — for a LaunchDaemon the supported shape
> is the System keychain, unlocked at boot.
>
> **Renewed certificate without restart.** Supported. `TLS_CERTIFICATE_SOURCE: file` + the
> certbot paths, and the pair is re-validated and swapped live every
> `TLS_CERT_RELOAD_INTERVAL` seconds (default 60), on `SIGHUP`, or on demand via the reload
> endpoint. No `--deploy-hook` restart needed. A candidate that fails validation (key/cert
> mismatch, unparseable chain, outside the validity window, older than the current one) keeps
> the working certificate serving. Keychain renewals are picked up the same way.
>
> **Does a restart affect running VMs?** No — VMs run inside Parallels Desktop, not inside this
> service. What a restart *did* affect is now handled: jobs survive a planned restart because
> you drain first, and anything left mid-flight is recorded as "Interrupted by drain" rather
> than "crashed". The orchestrator no longer sees the host flip to unhealthy during an upgrade:
> a drained host reports `DRAINING`, keeps its last known VM state, and is simply parked.
>
> **Other config changes and service upgrades.** Most settings now apply live: tier 1 hot,
> tier 2 via a soft restart that never drops connections (the listening sockets are never
> closed), and the few genuinely boot-time settings (listen port family excepted — API_PORT is
> soft-restartable; database driver/paths, log file handles, node identity) are honestly
> reported as needing a process restart, including by the reload endpoint itself. Service
> upgrades use the documented drain flow (docs: Security → TLS Certificates → Upgrade
> procedure).

Beta caveat to state explicitly: the Keychain source is beta — verified in CI (macOS runner,
throwaway keychain, non-extractable identity) and by the QA runbook, but the fleet matrix
(SCEP-issued identities, Jamf-delivered ACLs, sleep/wake, reboot) is what this canary closes.

## 2. What to hand over

- Beta build with the feature (`buildChannel=beta`), same artifact pipeline as usual.
- Docs pages: `Security → TLS Certificates` (sources, Jamf import/ACL, renewal, `tls inspect`,
  upgrade procedure) and the configuration reference (new keys + reload tiers).
- The QA runbook: `qa/tls-keychain-live-reload/qa-runbook.md` — the canary checklist
  (S4.3 items: sleep/wake, reboot, upgrade on the Jamf/SCEP canary) maps to its scenarios.
- Team identity guidance: use the customer's real team (e.g. `4C6364ACXT`-style) for the
  production identity; anything created for testing must be named `*-delete-me`.

## 3. `prldevops tls inspect` — first thing to run on the canary

```console
$ prldevops tls inspect
SHA1        SUBJECT                      ISSUER                       NOT AFTER           KEYCHAIN
3a5b1c...   CN=host.corp.example         CN=DevOps CA                 2027-02-11 09:02Z   /Library/Keychains/System.keychain
```

Expected: the SCEP-issued identity appears, `NOT AFTER` in the future, correct keychain path.
Pick a selector from this output (`TLS_KEYCHAIN_IDENTITY_LABEL` is usually the CN; SHA-1 for
strict pinning). `--label/--sha1/--issuer-cn` filter the listing and run a test-sign against
the match (the ACL check); `--keychain=<path>` points at a specific keychain file. If the
identity is missing, the import landed in the login keychain rather than the System keychain —
the daemon cannot see login keychains.

Then serve it and confirm: `GET /v1/config/tls` shows source `keychain`, subject/issuer/serial
and the validity window (never key material), and the log carries expiry warnings at 30/14/7/1
days.

## 4. What to send back

1. `prldevops tls inspect` output and the `GET /v1/config/tls` JSON (safe to share — no secrets).
2. Service log lines around: certificate swap events, reload errors, expiry warnings, and the
   startup validation line (`tls provider selected ...`).
3. For the upgrade leg: the drain/undrain responses, the orchestrator host state transitions
   seen during the window (should read `draining`, never `unhealthy`), and the job history
   entries for anything that was running.
4. Anything that *prompted*: a GUI prompt while serving means the ACL does not name the
   running binary — `prldevops tls trust`, then re-check.
5. Never send: private keys, keychain passwords, bearer tokens.

## 5. Known-beta rough edges to watch

- Binary upgrade without `prldevops tls trust` → signing denied; serving keeps the previous
  certificate and `/v1/config/tls` says so. (By design, but new to them — expect it.)
- Reboot before the System keychain is confirmed unlocked at boot → provider fails loudly at
  startup, per D9 the service does not attempt to unlock.
- Sleep/wake around the reload poll: the re-check is stat+hash based; a wake that races the poll
  is benign, but log it if the swap took longer than one interval.
