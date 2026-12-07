---
layout: page
title: Security
subtitle: TLS Certificates
menubar: docs_devops_menu
show_sidebar: false
toc: true
---

# TLS Certificates

The service can serve TLS from three sources and applies certificate **and** configuration
changes without restarting. Which source is active is selected by `TLS_CERTIFICATE_SOURCE`; the
keys are documented in the [Rest API section of the configuration reference](/devops/getting-started/configuration/#rest-api),
and the reload tiers live in the
[live reload section](/devops/getting-started/configuration/#live-reload-and-drain).

## Sources and OS support

| Source | What it serves | macOS | Linux | Windows |
| ---------- | ------------------------------------------------------------------------ | ----- | ----- | ------- |
| `env` (default) | Base64 `TLS_CERTIFICATE` / `TLS_PRIVATE_KEY` — historical behaviour | ✅ | ✅ | ✅ |
| `file` | PEM paths (`TLS_CERTIFICATE_FILE` / `TLS_PRIVATE_KEY_FILE`) | ✅ | ✅ | ✅ |
| `keychain` | Identity from the macOS Keychain (**beta**) | ✅ | — | — |

`keychain` on a non-macOS platform, or on a build without the Keychain support
(`CGO_ENABLED=1` on darwin), fails loudly at startup validation — it never silently falls back.
The service never reads, stores or requests a Keychain password: the keychain must be reachable
non-interactively by the account running the service (for a LaunchDaemon, the System keychain
unlocked at boot is the supported shape).

## File source: certbot / Let's Encrypt

```yaml
environment:
  TLS_ENABLED: "true"
  TLS_CERTIFICATE_SOURCE: "file"
  TLS_CERTIFICATE_FILE: /etc/letsencrypt/live/api.example.com/fullchain.pem
  TLS_PRIVATE_KEY_FILE: /etc/letsencrypt/live/api.example.com/privkey.pem
```

The service user must be able to **read** the private key. certbot creates it `0600` root-owned;
issue the certificate for a group the service runs in, e.g.:

```bash
certbot certonly --webroot -w /var/www/certbot -d api.example.com \
  --key-mode 0640 --group www-data
```

Nothing else is needed: the pair is re-checked every `TLS_CERT_RELOAD_INTERVAL` seconds
(default 60) and a renewed, valid pair is swapped in live. **No `--deploy-hook` restart is
required** — certbot can renew at 3 a.m. and the service picks the new certificate up on its own.
The window where certbot has written the certificate but not yet the key (or vice versa) is safe:
a candidate must validate as a pair (key matches the leaf, chain parses, inside the validity
window, not older than what is being served) before anything is swapped, and a rejected candidate
keeps the current certificate serving.

**Going back to an older certificate is refused on purpose.** A candidate whose *not before* date
is older than the certificate being served is rejected (rollback protection), and the reason shows
up in `last_reload_error` of `GET /v1/config/tls`. If a bad renewal went live and you need the
previous certificate back, issue a new certificate (a re-issue has a newer *not before*) or, as a last
resort, restart the service with the old files in place.

## File source: Kubernetes / cert-manager

Mount the certificate secret as a directory; the `..data` symlink swap cert-manager performs is
picked up atomically by design:

```yaml
env:
  - name: TLS_ENABLED
    value: "true"
  - name: TLS_CERTIFICATE_SOURCE
    value: "file"
  - name: TLS_CERTIFICATE_FILE
    value: /etc/tls/tls.crt
  - name: TLS_PRIVATE_KEY_FILE
    value: /etc/tls/tls.key
volumeMounts:
  - name: tls
    mountPath: /etc/tls
    readOnly: true
volumes:
  - name: tls
    secret:
      secretName: api-example-com   # cert-manager.io/cluster-issuer annotation on the Certificate
```

## Keychain source (macOS, beta)

The certificate and its private key live in the Keychain and **signing happens inside the
Keychain** — the key material never enters the service's memory, which is the point of serving
from the Keychain rather than from a file.

Selectors (at least one of the three is required, and must match exactly one valid identity):

```yaml
environment:
  TLS_ENABLED: "true"
  TLS_CERTIFICATE_SOURCE: "keychain"
  TLS_KEYCHAIN: /Library/Keychains/System.keychain   # empty = the system default search list
  TLS_KEYCHAIN_IDENTITY_LABEL: api.example.com       # certificate Common Name ...
  # TLS_KEYCHAIN_IDENTITY_SHA1: 3a5b...              # ... or SHA-1 ...
  # TLS_KEYCHAIN_ISSUER_CN: Parallels DevOps CA      # ... or issuing certificate CN
```

### Import with a non-extractable key and a service ACL

A key imported `-x` (non-extractable) can only be used to sign by applications named in its
access control list. Name the service binary explicitly — this is also what makes signing
**non-interactive** (no unlock prompt), the property that makes the Keychain source usable by a
headless daemon:

```bash
security import identity.p12 \
  -k /Library/Keychains/System.keychain \
  -P "$P12_PASSWORD" \
  -x \
  -T /usr/local/bin/prldevops \
  -T /usr/bin/security
```

For MDM-managed fleets, deliver the same step as a Jamf script payload (or run it at deploy time);
`-A` ("allow any application") works but is discouraged — it defeats the point of a
non-extractable key. After a binary **upgrade the path-based ACL must be re-granted** for the new
binary; `prldevops tls trust` does exactly that for the running binary, and the serving status
surfaces the problem if it was skipped: while signing is not permitted the reload keeps the
previous certificate serving and `GET /v1/config/tls` reports *"binary no longer trusted for this
key; run 'prldevops tls trust'"*.

### Inspecting what the Keychain offers

```console
$ prldevops tls inspect
SHA1        SUBJECT                      ISSUER                       NOT AFTER           KEYCHAIN
3a5b1c...   CN=api.example.com           CN=DevOps CA                 2027-02-11 09:02Z   /Library/Keychains/System.keychain
```

`prldevops tls inspect` lists candidate identities (subject, issuer, validity, keychain path) so
selectors can be picked without guessing; `prldevops tls trust` grants the current binary signing
permission for the configured identity.

### When signing is refused

If the service binary is not trusted for the key, the certificate is still listed but the key
refuses to sign, so TLS handshakes fail while the HTTP API keeps answering. What you see depends on
who runs the service:

| Situation | What happens | Log / status text |
| --- | --- | --- |
| Headless daemon (LaunchDaemon), binary not in the key's ACL | Signing is refused at once, never a dialog | "binary no longer trusted for this key; run 'prldevops tls trust'" (OSStatus -25308) |
| Logged-in session, binary not in the ACL | macOS may show a key-access dialog. Dismissing or denying it fails the handshake at once | "access to the key was denied or its consent dialog was dismissed … run 'prldevops tls trust'" (OSStatus -128) |
| The dialog is left unanswered | The service gives up after 10 s so connections never hang, and later handshakes fail fast | "keychain signing did not respond within 10s … run 'prldevops tls trust'" |

After fixing access, **restart the service** if a signing attempt had already timed out: a timed-out
signer keeps failing fast until the process restarts.

`prldevops tls trust` re-grants access with `set-key-partition-list` and an **empty** keychain
password, which the System keychain accepts. It never asks for or stores a password. A keychain that
has a password (for example a login keychain) refuses it with *"The user name or passphrase you
entered is not correct"*; use one of the other routes the command prints: re-import the identity
with `-T /path/to/prldevops` (needs the `.p12`), or have MDM own the key's ACL (Jamf/SCEP). Note that
the partition list is applied to every signing key in that keychain, not only the TLS identity, so
on a shared keychain prefer the re-import route.

## Observing what is served

`GET /v1/config/tls` (super-user) returns the non-secret description of the live serving
certificate — source, subject, issuer, serial, validity window — plus the last reload error and
when it occurred. Key material and secret values are never exposed. Expiry is logged as warnings
at 30, 14, 7 and 1 days remaining, once per threshold.

`POST /v1/config/tools/reload` (super-user) forces the same re-check immediately:
`{"scope":"tls"}` (default), `{"scope":"config"}` or `{"scope":"all"}`, optionally with
`"dry_run":true` to validate a candidate without swapping anything. A failed reload answers with
the reason in `errors` and keeps serving what it was serving. The request body is limited to
4 KiB.

## Upgrade procedure

{:.no_toc}
<a id="upgrade-procedure"></a>

A planned restart is a **drain**, not an outage. While drained, the health probe answers
`DRAINING` with HTTP 200: the orchestrator parks the host (kept at its last known VM state,
skipped by host selection, never flushed as unhealthy), new jobs and long operations are refused
with `503` + `Retry-After`, and running jobs keep working. Jobs left mid-flight when a drained
node is replaced come back in the job history as *interrupted by drain*, not as crashed.

On a macOS host running under launchd:

```bash
# 1. Park the node and watch the running-job count settle
curl -s -X POST -H "Authorization: Bearer $TOKEN" \
  http://HOST:8080/api/v1/config/tools/drain -d '{"timeout_seconds":300}'
#    -> {"state":"draining","running_jobs":2}

# 2. Wait for running_jobs to reach 0 (or accept the DRAIN_TIMEOUT bound)
curl -s http://HOST:8080/api/health/probe        # {"status":"DRAINING"}

# 3. Replace the binary (Jamf / scp / package as appropriate)
#    ...then restart the service; SIGTERM on a drained node waits for jobs
#    up to DRAIN_TIMEOUT before the servers close:
sudo launchctl kickstart -k system/com.parallels.devops

# 4. The probe returns to OK; the orchestrator re-admits the host automatically
#    on its next health refresh — no re-registration needed.
```

If the drain turns out to be unnecessary, `POST /v1/config/tools/undrain` returns the node to
`active` service at any point before the restart. `SIGTERM` on a **non**-drained node (ordinary
stop, package upgrade script, `systemctl stop`) behaves exactly as before — no added grace period.

The full QA runbook for this feature (canary checklist included) lives in the repository at
[`qa/tls-keychain-live-reload/qa-runbook.md`](https://github.com/Parallels/prl-devops-service/tree/main/qa/tls-keychain-live-reload/qa-runbook.md).
`run.sh` there builds and signs the current checkout and runs the automated scenarios; `manual.sh`
walks the ones that need a person (System keychain daemon, untrusted binary, upgrade, sleep/reboot,
the customer canary).

## Status

The `env` and `file` sources and live reload are production-ready. The `keychain` source is
**beta**: it is verified on macOS runners in CI and by the QA runbook, and is offered for the
Jamf/SCEP canary before being declared general availability.
