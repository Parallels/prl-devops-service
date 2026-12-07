# QA runbook — TLS Keychain & live reload

**Feature under test:** `.ai-agents/features/tls-keychain-and-live-reload/` — hot TLS
certificate reload (`env`/`file`/`keychain` sources), live configuration reload (tiers 1–3,
soft restart), drain mode, and the Keychain serving path (beta) with `prldevops tls inspect|trust`.

The Keychain sections are **beta, validated on a macOS canary** — this runbook *is* that
validation. Scenarios Q3–Q8 use **self-signed test identities**, not Venafi/SCEP-issued ones:
only Q12 exercises the real customer shape. Record every row (PASS/FAIL/SKIP + evidence) into
the report-back table at the bottom.

**Run it automatically:** `qa/tls-keychain-live-reload/run.sh` covers Q1, Q1b, Q2, Q3, Q6
(`RUN_SLOW=1`), Q9, Q10 and prints a results table. **Drive it by hand:** `source
qa/tls-keychain-live-reload/lib.sh && qa_setup`, then paste each scenario's blocks — the
helpers (`gen_cert`, `qa_service_start`, `api`, `served_serial`, `tls_handshake_ok`,
`import_identity`, `qa_teardown`) exist exactly so. The automated leg reports the human
scenarios as SKIP — **SKIP is not a pass**; every row needs a verdict from this machine.

**Guided leg:** `qa/tls-keychain-live-reload/manual.sh` walks Q4, Q5, Q7, Q8, Q10 (human half), Q11
(`Q11r` after the reboot) and Q12: it runs every step it safely can, pauses where you must look or act,
lists the possible outcomes, records your verdict and prints the table. sudo steps are announced and
confirmed first; `manual.sh --cleanup` removes the daemon and System-keychain test identities.

---

## Prerequisites

| Needed | How to confirm |
|---|---|
| macOS (the org's supported version), admin, `sudo` | `sw_vers` |
| Parallels Desktop — **only for the Q10 long-job variant with a real clone**; the scripted Q10 uses the built-in debug job | `command -v prlctl` |
| `/usr/bin/openssl` (LibreSSL) — **do not use Homebrew OpenSSL 3/4 for the p12 steps**: `security import` rejects their p12s | `command -v /usr/bin/openssl` |
| Free ports (defaults 15080/15443; override with `QA_API_PORT`/`QA_PORT`) | `lsof -nP -iTCP:15443 -sTCP:LISTEN` empty |
| `curl`, `jq`, `perl` on the PATH | `command -v curl jq perl` |
| **The binary under test, signed with the company Developer ID (team `4C6364ACXT`)** — CI's macOS artifact, or build locally (next section). Ad-hoc/unsigned builds do **not** predict the ACL behaviour (Q4–Q8 would be meaningless) | `codesign -dv "$BIN" 2>&1 | grep TeamIdentifier=4C6364ACXT` |

**Passwords:** never type a password into a command line, a config file, or the report. The
scripts mint throwaway keychain/p12 passwords into `$QA_TMP` (0600, removed by teardown). If a
scenario needs the System keychain password and you know it: `read -rs SYSKC_PW` then
`export -p`-free usage and `unset SYSKC_PW` at the end.

Test identities are always named `*-delete-me`; each scenario ends with its removal command,
and `qa_teardown` sweeps everything.

## Build and sign

```bash
cd "$(git rev-parse --show-toplevel)"
CGO_ENABLED=1 go build -C src -o ../prldevops .      # cgo required: Keychain support
codesign --force --sign "Developer ID Application: ... (4C6364ACXT)" \
  --options runtime --timestamp ./prldevops
```

Record the signature facts (they go into the report):

```console
$ codesign -dv --verbose=4 ./prldevops 2>&1 | grep -E 'TeamIdentifier|Identifier=|CDHash'
Identifier=prldevops  CDHash=...  TeamIdentifier=4C6364ACXT
$ codesign -d -r- ./prldevops 2>&1 | head -2        # designated requirement
$ codesign --verify --strict ./prldevops && echo VERIFIED
```

**PASS rule:** TeamIdentifier is `4C6364ACXT` (never a personal team), verification passes.
**Cleanup:** none (the file under test stays for the run, delete afterwards).

---

## Scenarios

### Q1 — Cert hot reload, `file` source (timer + SIGHUP + endpoint)

*Proves:* a replaced cert/key pair is picked up live by all three triggers with zero failed
handshakes and no restart. *Does not prove:* Keychain behaviour (Q3+).

```bash
source qa/tls-keychain-live-reload/lib.sh && qa_setup
cp "$QA_TMP/a.crt" "$QA_TMP/live.crt"; cp "$QA_TMP/a.key" "$QA_TMP/live.key"
qa_service_start TLS_CERTIFICATE_SOURCE=file \
  TLS_CERTIFICATE_FILE="$QA_TMP/live.crt" TLS_PRIVATE_KEY_FILE="$QA_TMP/live.key"
served_serial                                          # expected: cert A serial
while :; do tls_handshake_ok "$QA_PORT" || echo BAD >> "$QA_TMP/q1.bad"; sleep .4; done &
# (run loop for ~20 s while doing the three triggers below)
cp "$QA_TMP/b.crt" "$QA_TMP/mv.crt"; cp "$QA_TMP/b.key" "$QA_TMP/mv.key"
mv -f "$QA_TMP/mv.crt" "$QA_TMP/live.crt"; mv -f "$QA_TMP/mv.key" "$QA_TMP/live.key"
sleep 8; served_serial                                 # expected: cert B serial (timer ≤ TLS_CERT_RELOAD_INTERVAL+poll)
cp "$QA_TMP/a.crt" "$QA_TMP/live.crt"; cp "$QA_TMP/a.key" "$QA_TMP/live.key"; qa_sighup
sleep 2; served_serial                                 # expected: A again (SIGHUP)
cp "$QA_TMP/b.crt" "$QA_TMP/live.crt"; cp "$QA_TMP/b.key" "$QA_TMP/live.key"
api POST /v1/config/tools/reload '{"scope":"tls"}'     # expected code: 200, body "errors":[]
served_serial                                          # expected: B again
kill %1; cat "$QA_TMP/q1.bad" 2>/dev/null | wc -l      # expected: 0
echo "PID check: same $QA_SVC_PID all along? yes/no"
```

**PASS:** every `served_serial` hits its expected value, 0 `BAD` lines, PID unchanged.
**Cleanup:** `qa_service_stop`.

### Q1b — certbot-style `live/` → `archive/` symlinks (cert-first, key-first)

*Proves:* the mismatch window certbot creates serves the old pair; swap lands only when the
pair is consistent; rename/symlink-safe polling.

```bash
mkdir -p "$QA_TMP/live" "$QA_TMP/archive"
cp "$QA_TMP/a.crt" "$QA_TMP/archive/a-crt.pem"; cp "$QA_TMP/a.key" "$QA_TMP/archive/a-key.pem"
cp "$QA_TMP/b.crt" "$QA_TMP/archive/b-crt.pem"; cp "$QA_TMP/b.key" "$QA_TMP/archive/b-key.pem"
ln -sf archive-relative paths into "$QA_TMP/live"   # run.sh does it with absolute links
qa_service_start TLS_CERTIFICATE_SOURCE=file \
  TLS_CERTIFICATE_FILE="$QA_TMP/live/fullchain.pem" TLS_PRIVATE_KEY_FILE="$QA_TMP/live/privkey.pem"
# with a handshake loop running:
ln -sf "$QA_TMP/archive/b-crt.pem" "$QA_TMP/live/fullchain.pem"; sleep 6
served_serial   # expected: STILL A (cert/key mismatch must not serve a torn pair)
ln -sf "$QA_TMP/archive/b-key.pem" "$QA_TMP/live/privkey.pem"
# poll ≤ interval: expected: B once the pair is consistent
# then key-first: repoint the key alone, sleep 6 (still B), then the cert -> A again
```

**PASS:** no handshake failure at any point; the torn-pair window keeps serving the old cert;
one clean transition per renewal; a single transient poll error is not logged as an error.
**Cleanup:** `qa_service_stop`.

### Q2 — Bad candidate certificates are refused, loudly once

```bash
# with a file-source service serving cert A (see Q1 start):
printf -- '-----BEGIN CERTIFICATE-----\nZm9vYmFy\n-----END CERTIFICATE-----\n' > "$QA_TMP/live.crt"
api POST /v1/config/tools/reload '{"scope":"tls"}'
served_serial                                  # expected: unchanged (still A)
cp "$QA_TMP/mismatch.crt" "$QA_TMP/live.crt"; cp "$QA_TMP/mismatch.key" "$QA_TMP/live.key"
api POST /v1/config/tools/reload '{"scope":"tls"}'; served_serial   # expected: A
cp "$QA_TMP/exp.crt" "$QA_TMP/live.crt"; cp "$QA_TMP/exp.key" "$QA_TMP/live.key"
api POST /v1/config/tools/reload '{"scope":"tls"}'; served_serial   # expected: A
api GET /v1/config/tls; sed -n 's/.*"last_reload_error":"\([^"]*\)".*/\1/p' "$QA_TMP/last.json"
```

**PASS:** served serial never leaves A; `last_reload_error` names the reason; the log shows
**one** error line per distinct failure (no per-poll spam).
**Cleanup:** `qa_service_stop`.

### Q3 — Keychain identity, non-extractable key (throwaway keychain)

*Proves:* keychain serving, `tls inspect`, TLS 1.2/1.3, ECDSA; export refusal.
*Does not prove:* the System-keychain daemon path (Q4) or real CA chains.

```bash
qa_keychain_init
import_identity "$QA_TMP/ec.crt" "$QA_TMP/ec.key" "$QA_KC" "q3.$CN_BASE"   # imports with -x
"$BIN" tls inspect   # with TLS_KEYCHAIN/TLS_KEYCHAIN_IDENTITY_* exported, or the config file,
                     # expected: the q3 identity listed with SHA1, subject, issuer, NOT AFTER
qa_service_start TLS_CERTIFICATE_SOURCE=keychain \
  TLS_KEYCHAIN="$QA_KC" TLS_KEYCHAIN_IDENTITY_LABEL="q3.$CN_BASE"
served_serial                              # expected: the EC cert's serial
tls_handshake_ok "$QA_PORT" tls1_2 && echo OK12; tls_handshake_ok "$QA_PORT" tls1_3 && echo OK13
/usr/bin/security export -k "$QA_KC" -t keys -o /tmp/stolen.key -p "$(cat "$QA_TMP/qa-kc.pw")"
```

**PASS:** handshake OK on both protocol versions; the export attempt fails — expect `The
contents of this item cannot be retrieved.` (`-25308`); `tls inspect` shows the identity.
**Cleanup:** `security delete-identity -c "q3.$CN_BASE" "$QA_KC"; qa_service_stop;
security delete-keychain "$QA_KC"`.

### Q4 — Root LaunchDaemon against the real System keychain (HUMAN, sudo)

*Proves:* the production shape — daemon, System keychain, no unlock — ACL allow/deny timing.
Adapt `../reference/run-as-root-system.sh` from the feature's `reference/` (it is the spike
that proved this flow; substitute `$BIN` for the spike binary and the plist label
`com.parallels.qatls`):

```bash
sudo CN="q4.$CN_BASE" BIN="$PWD/prldevops" LABEL=com.parallels.qatls \
  bash .ai-agents/features/tls-keychain-and-live-reload/reference/run-as-root-system.sh
```

**PASS:** the **signed** binary signs with **no dialog** (probe ALLOWED ≈0 s); the **ad-hoc
copy** is BLOCKED within ~0 s with `errSecDADenied`/`-25308` — never a hang, never a GUI
prompt under LaunchDaemon.
**Cleanup (mandatory):** the script removes its identity; verify:
`sudo security delete-identity -c "q4.$CN_BASE" /Library/Keychains/System.keychain`;
`sudo launchctl bootout system /Library/LaunchDaemons/com.parallels.qatls.plist`.

### Q5 — Binary not trusted for the key

*Proves:* the documented error text and the no-hang guarantee.

```bash
# Q4 setup, but import WITHOUT -T "$BIN" (omit the -T flags except /usr/bin/security):
/usr/bin/security import "$QA_TMP/id.p12" -k /Library/Keychains/System.keychain \
  -P "$(cat "$QA_TMP/p12.pw")" -x -T /usr/bin/security
# serve (TLS_CERTIFICATE_SOURCE=keychain) and hit it:
time tls_handshake_ok "$QA_PORT"      # expected: fails, and replies — never > sign timeout
api GET /v1/config/tls                # expected: previous cert still serving; error text names
                                      # the -T trusted app, the team-ID partition list, and/or
                                      # a locked keychain; and tells you to run `prldevops tls trust`
```

**PASS:** old cert keeps serving; the reported error names the fix (`prldevops tls trust`
/ `-T`); the request answers within the sign timeout — no hang.
**Cleanup:** delete the identity (as Q4).

### Q6 — Idle relock

`RUN_SLOW=1 qa/tls-keychain-live-reload/run.sh Q6` — or by hand: probe, `sleep 330`, probe
again. **PASS:** still signs, no password prompt. **Cleanup:** none.

### Q7 — Renewal with a newer identity, same CN (HUMAN)

*Proves:* keychain renewal without restart; stale/expired candidates ignored.

```bash
# Q3 shape: import a NEWER self-signed identity with the SAME label:
gen_cert b2 rsa 2 30 && import_identity "$QA_TMP/b2.crt" "$QA_TMP/b2.key" "$QA_KC" "q7.$CN_BASE"
# poll served_serial for ≤ TLS_CERT_RELOAD_INTERVAL+2: expected — the new serial, no failed
# handshake, no restart.
# Then import an expired newer-dated identity: expected — IGNORED, current cert keeps serving.
```

**PASS:** serial changes within the interval; expired/NotYetValid newer identity never served;
handshakes clean throughout. **Cleanup:** delete both identities from `$QA_KC`.

### Q8 — Binary upgrade / ACL survival (HUMAN) — card 04a's documented outcome

Replace the binary **at the same path** with a new Developer-ID build (same team, different
bytes — rebuild is fine), restart the service, then check:

```bash
tls_handshake_ok "$QA_PORT" && echo SIGNS || echo DENIED
$BIN tls trust            # if DENIED: expected — it grants, the next probe SIGNS
```

**PASS (either documented outcome, record which):** (a) signs straight away, or (b) clear
error naming `prldevops tls trust`, and that command then makes it sign. FAIL is: hang, GUI
prompt, or the fix command not working. **Cleanup:** none beyond the scenario's identity.

### Q9 — Config reload tiers + invalid YAML

```bash
conf="$QA_TMP/prldevops_config.yaml"
sed -i '' 's/LOG_LEVEL: "info"/LOG_LEVEL: "debug"/' "$conf"    # Tier 1
sleep 11; api POST /v1/config/tools/reload '{"scope":"config"}'
grep debug "$QA_TMP/service.log" | head -1                      # expected: debug lines appear
sed -i '' '/API_PORT/s/15080/15099/' "$conf" 2>/dev/null || true  # Tier 2 (port rebind) — with a
                                                                  # curl loop over BOTH ports
api POST /v1/config/tools/reload '{"scope":"config"}'
cat "$QA_TMP/last.json"    # expected: applied[] has API_PORT tier "2"; soft_restarted lists modules
sed -i '' "s|DATABASE_FOLDER: \"$QA_TMP/db\"|DATABASE_FOLDER: \"$QA_TMP/db2\"|" "$conf"   # Tier 3
api POST /v1/config/tools/reload '{"scope":"config"}'
cat "$QA_TMP/last.json"    # expected: needs_process_restart[] names DATABASE_FOLDER + reason;
                           # $QA_TMP/db2 must NOT exist
printf 'environment:\n  LOG_LEVEL: "debug"\n BAD: [unclosed\n' > "$conf"   # invalid YAML
api POST /v1/config/tools/reload '{"scope":"config"}'
cat "$QA_TMP/last.json"    # expected: "errors" non-empty; NOTHING changed (restore good YAML!)
```

**PASS:** Tier 1 live with no restart; Tier 2 applies with **zero refused connections** in the
loop (the soft restart must not close listeners); Tier 3 reported and NOT applied; invalid
YAML aborts everything (previous config still serving). **Cleanup:** restore config,
`qa_service_stop`.

### Q10 — Drain and upgrade

*Proves:* drain contract end-to-end. The scripted leg covers probe/503/job-survival/undrain;
the **launchd + orchestrator half is human**: run this on a host registered to an orchestrator.

```bash
# scripted: run.sh Q10 (debug job ≈20 s, drain, 503+Retry-After, job finishes, undrain).
# human leg — on an orchestrator-registered host, with a real long job
# (prlctl clone of a throwaway VM, or a catalog pull):
api POST /v1/jobs/debug '{"profile":"pull_remote"}'     # or start a real clone/pull
api POST /v1/config/tools/drain '{"timeout_seconds":300}'   # expected 202 {"state":"draining","running_jobs":N}
curl -s "$QA_API/health/probe"                           # expected {"status":"DRAINING"}
api POST /v1/jobs/debug '{"profile":"simple"}'           # expected 503 + Retry-After header
# on the ORCHESTRATOR (host must keep its last known VM state, be skipped by selection,
# NOT flip to unhealthy):
curl -s -H "Authorization: Bearer $ORCH_TOK" "$ORCH_API/v1/orchestrator/hosts" | jq '.[]|{name,state}'
prlctl list -a > "$QA_TMP/vms.before"                    # running VMs unaffected
sudo launchctl kickstart -k system/com.parallels.qatls   # replace binary first, of course
prlctl list -a > "$QA_TMP/vms.after"; diff "$QA_TMP/vms.before" "$QA_TMP/vms.after"
# after boot: probe back to OK, orchestrator re-admits the host, the interrupted job says
# "Interrupted by drain" (NOT "crashed") in the job list.
```

**PASS:** every expectation in the comments; `prlctl` diff empty; job history shows
*Interrupted by drain*; orchestrator state went `healthy → draining → healthy`, never
`unhealthy`. **Cleanup:** `api POST /v1/config/tools/undrain`; remove the test job/clone.

### Q11 — Sleep/wake and reboot with the daemon installed (HUMAN)

With Q4's LaunchDaemon installed and serving: put the Mac to sleep 10 min, wake it, probe;
then `sudo reboot`, wait for boot, probe (no login!).

**PASS:** signs after wake and after reboot **with no interaction**; if it does not, record
exactly what breaks (that is a finding, not a script bug). **Cleanup:** as Q4.

### Q12 — Customer canary pack (HUMAN, one Jamf/SCEP-enrolled host)

The short procedure the customer runs, per `.ai-agents/features/tls-keychain-and-live-reload/canary-handoff-pack.md`:

```bash
prldevops tls inspect                 # identities visible to the daemon account
                                      # (filter with --label/--sha1/--issuer-cn, --keychain=<path>)
prldevops tls trust --label=<CN>      # grants + test-signs: expected — signs without prompting
codesign -dv "$(command -v prldevops)" 2>&1 | grep TeamIdentifier
```

Record: the `tls inspect` listing (or its `--label`-filtered subset), the ACL result of a test
sign (or the exact error), the identity's `notAfter`, the codesign output of the **installed**
binary, and the Jamf payload's ACL settings. **Send back:** exactly the four items above plus
the service log lines around certificate swaps — never key material or tokens.

---

## Cleanup (whole run)

```bash
qa_teardown    # kills the service, deletes every *-delete-me identity from the throwaway and
               # System keychains, deletes the throwaway keychain, boots out com.parallels.qatls,
               # removes $QA_TMP
# verify nothing of yours is left:
security default-keychain -d system >/dev/null 2>&1 || true
sudo security find-identity -v /Library/Keychains/System.keychain | grep delete-me   # expected: none
ls $TMPDIR | grep qa-tls                                                          # expected: none
```

Restore any changed plists/config to their pre-run state; delete `./prldevops` when done.

## Report-back template

| ID | PASS/FAIL/SKIP | Evidence (command output or log lines) |
|----|----------------|----------------------------------------|
| Build and sign | | `codesign -dv` TeamIdentifier line |
| Q1 | | serials + bad-handshake count + PID note |
| Q1b | | torn-pair evidence |
| Q2 | | `last_reload_error` text |
| Q3 | | export refusal line, `tls inspect` row |
| Q4 | | ALLOWED/BLOCKED timings, `-25308` line |
| Q5 | | error text + elapsed |
| Q6 | | pre/post idle probe results |
| Q7 | | old/new serials |
| Q8 | | which documented outcome |
| Q9 | | applied/needs_process_restart/errors excerpts |
| Q10 | | drain/probe/503/undrain outputs + `prlctl` diff + job note |
| Q11 | | wake/reboot probe results |
| Q12 | | the four canary items |

Machine: macOS `___________` · binary version `___________` (prldevops version) ·
signing team `___________` · runner `___________` · date `___________`.
