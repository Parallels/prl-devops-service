# QA runbook — SQL persistence layer on SQLite and PostgreSQL

**Under test:** the GORM database layer (`src/database/`) behind every table the service owns,
exercised through the REST API of real nodes, then checked directly in the database.

**Goal:** before this goes to production customers, show that the same behaviour holds on
**both** engines — authentication, RBAC, API keys, encryption at rest, settings, hosts, VM
updates, jobs-adjacent tables, restarts and concurrency — and that nothing sensitive sits in
clear text in a table or a log.

This is a black-box complement to the Go suites (`go test ./database/...`, `parity/`,
`make test-integration`). Those prove the layer in isolation; this proves the assembled service.

**Run it:** `qa/sql-backends/run.sh` (see below). **Drive it by hand:** `bash`, then
`source qa/sql-backends/lib.sh && qa_setup sqlite` and paste the blocks.

---

## How it is different from the other runbooks

It does **not** use the `make dev-local-up` containers for the nodes. It builds the binary and
starts two throw-away nodes per engine on its own ports, with a fresh database and fresh random
keys and passwords every run, so it can never read or damage developer data:

| Node | Modules | Port | Registered |
|---|---|---|---|
| orchestrator | `api,cors,orchestrator,catalog_manager` | 5181 | — |
| host | `api,cors,host,cache` | 5190 | with the orchestrator, in G1 |
| catalog-manager stub | `stub_catalog.py` | 5189 | — |

The service calls a catalog manager's URL before it stores it, so the run starts a small stub that
answers 200 and records what it was sent. That is how E-cases prove the stored credentials still
**decrypt correctly** now that no API response ever shows them.

For `postgres` it creates `qa_orch` and `qa_host` on the dev compose Postgres (port 5436) and
drops them afterwards. For `sqlite` the files live in the run's temp folder.

## Preconditions

| Needed | Why |
|---|---|
| `go`, `curl`, `jq`, `openssl`, `sqlite3`, `python3` | build, drive the API, read the SQLite files; `python3` runs `stub_catalog.py` |
| `psql` and `pg_dump` (`brew install libpq`) | PostgreSQL runs only |
| `make dev-local-up` (Postgres container up) | PostgreSQL runs only; credentials are read from `developer/docker-compose.dev.yml`, or set `QA_PG_USER` / `QA_PG_PASSWORD` / `QA_PG_HOST` / `QA_PG_PORT` |
| Parallels Desktop installed and initialised, `prlctl` on the PATH | part H and host registration (G1). `QA_NO_VM=1` skips part H |
| macOS | `register-with-orchestrator` is macOS-only; on other systems G1's registration part and G2/H skip |
| Ports 5181, 5190 free | override with `QA_ORCH_PORT` / `QA_HOST_PORT` |

> Even with no Parallels-dependent case selected, the service itself currently exits at start-up
> when Parallels Desktop is not initialised, so run this on the Mac that has it.

## Running

```bash
cd /Users/carlos.lapao/code/GitHub/devops-workspace/devops-service
qa/sql-backends/run.sh                       # both engines, everything
qa/sql-backends/run.sh --engine sqlite       # one engine
qa/sql-backends/run.sh --engine postgres B3 E1 K2
qa/sql-backends/run.sh --list
SKIP="H1 H2 H3" qa/sql-backends/run.sh       # leave cases out
QA_NO_VM=1 qa/sql-backends/run.sh            # no Parallels cases
QA_BIN=out/binaries/prldevops qa/sql-backends/run.sh   # a prebuilt binary instead of building ./src
QA_KEEP=1 qa/sql-backends/run.sh             # keep the Postgres databases and all logs
```

Exit `0` = no FAIL, `1` = a FAIL or an engine-parity difference, `2` = setup failed.
The run prints a markdown table and writes it to `$QA_TMP/report.md`; node logs, DB dumps and
the per-engine check lists are in the same folder.

## Result meanings

| Result | Meaning |
|---|---|
| PASS | every check held |
| FAIL | a hard check failed — a bug, or a wrong assumption in this runbook; both need a decision before release |
| WARN | an **observation** that needs a human decision, not an automatic stop (for example "the API echoes a private key in a response"). A WARN is never silently fine |
| SKIP | the case could not run here, with the reason |

**Engine parity:** with `--engine both` the run diffs the list of `case|check|result` lines of the
two engines. Any line that differs is reported and counts as a failure — this is the check that
catches "works on SQLite, breaks on PostgreSQL" (or the reverse) even when both are individually
green.

## Cases

| Id | What it proves | Tables touched |
|---|---|---|
| **A1** | both nodes boot clean on the engine, no panic | all (migration) |
| **A2** | every expected table exists; root seeded; schema version recorded | all |
| **B1** | login right/wrong/empty, garbage token, token validation | users |
| **B2** | root password is a bcrypt hash, not the configured value | users |
| **B3** | user create/login; hash in DB; password and hash never returned by the API | users |
| **B4** | duplicate username/email is a 4xx and leaves one row | users |
| **B5** | password change: new works, old refused, still bcrypt | users |
| **B6** | delete user: gone, can't log in, no orphan `user_roles`/`user_claims` | users, user_claims, user_roles |
| **B7** | brute-force guard: lockout after repeated failures, persisted, recovers | users |
| **C1** | role grants access; removing the claim or the role removes it; no orphans | roles, role_claims, user_roles |
| **C2** | direct user claim grant/revoke changes access | claims, user_claims |
| **C3** | built-in roles can't be deleted | roles |
| **D1** | API key authenticates; secret stored as bcrypt; never returned | api_keys |
| **D2** | wrong secret, unknown key, revoke, delete | api_keys |
| **D3** | key expiry enforced | api_keys |
| **E1** | catalog-manager `password` / `api_key`: ciphertext at rest, `********` in every response (create, get, list, update), and the service still sends the *decrypted* value to the manager | catalog_managers |
| **E2** | replacing a credential re-encrypts it; the manager receives the new one, never the old; neither plaintext lingers | catalog_managers |
| **E4** | **plaintext scan** of a full dump of both databases for every canary secret | all |
| **E3** | wrong `ENCRYPTION_PRIVATE_KEY`: no crash, no 5xx, no plaintext sent or returned, ciphertext untouched, the right key restores everything | catalog_managers |
| **E5** | **no** `ENCRYPTION_PRIVATE_KEY`: creating a manager with a password is still accepted (stored as before, an upgrade must not break), never returned by the API; the test row is removed so no clear text stays behind | catalog_managers |
| **E6** | **upgrade**: rows seeded in clear text the way an older version wrote them (catalog manager, host authentication, TLS key, catalog provider S3 secret) are encrypted at boot, still work, and a second boot changes nothing | catalog_managers, orchestrator_hosts, reverse_proxy_hosts, catalog_manifests |
| **E7** | **host-only** node with no key: on SQLite it generates a private (0600) local key beside its data and seals the TLS key with it, and reads it back after a restart; on PostgreSQL it stores the key as before and invents no key file (a pod or replica must not) | reverse_proxy_hosts |
| **F1** | settings: definitions seeded, set, read back, clear, survive restart | setting_definitions, setting_values |
| **F2** | settings sync endpoint answers and the node stays healthy | setting_sync_states |
| **I1** | user configs CRUD, scoped to the user | user_configs |
| **I2** | packer templates CRUD; map and array columns round-trip intact and ordered | packer_templates |
| **I3** | reverse-proxy host CRUD with nested routes; the TLS private key is sealed at rest, the certificate stays readable, the proxy still reads it back | reverse_proxy_hosts |
| **K1** | 30 concurrent creates: all succeed, unique ids, none lost | users |
| **K2** | 15 concurrent creates of one name: exactly one wins, no 5xx, one row | users |
| **G1** | enrollment token, host registration, host row; host credentials sealed at rest and still decrypt on read | orchestrator_enrollment_tokens, orchestrator_hosts |
| **G2** | host disable / enable | orchestrator_hosts |
| **G3** | bad / missing enrollment tokens refused | orchestrator_enrollment_tokens |
| **H1** | a VM made on the host is mirrored into the orchestrator and its table | virtual_machines |
| **H2** | VM updates (cpu, rename) through the orchestrator reach Parallels and the row; survive restart | virtual_machines |
| **H3** | snapshot create/list/delete; VM delete cleans up rows | vm_snapshots, virtual_machines |
| **J1** | restart both nodes: identical row counts; login, API key, role all intact and catalog-manager credentials still decrypt | all |
| **M1** | PostgreSQL only: a wrong DSN fails fast and the password never reaches the log | — |
| **S1** | SQLite only: file permissions, `integrity_check`, `foreign_key_check` | all |
| **Z1** | no canary secret and no panic in either node's log | — |
| **U1** | **upgrade from a JSON `data.json`**: a clean node is booted on a legacy file (default `.local/old_data/debug_orchestrator/data.json`, or `QA_LEGACY_JSON`): the import's own validation matches, users/password hashes/API keys/hosts/VMs/jobs/catalog managers are all there, **no credential from the file is in clear text after the first start** (catalog manager, host, TLS key, provider secret), the API answers on the imported data, and a second start imports nothing again. Secrets are read from the file by the script, never printed. Skipped when the file is missing or is an encrypted store | all |

Canaries are random strings generated per run (user passwords, API-key secret, catalog-manager
password and key, TLS key). E4 and Z1 search the databases and logs for them; none may appear.

## Things a human must still decide or do

1. **Credential policy.** With `ENCRYPTION_PRIVATE_KEY` set, the service stores these only encrypted:
   catalog-manager passwords and API keys, the credentials an orchestrator keeps for a host
   (`orchestrator_hosts.authentication`), the reverse-proxy TLS private key, and the remote-storage credentials
   of a catalog manifest (`catalog_manifests.provider`). **Without the key it stores them as earlier versions did
   (clear text) rather than refuse**, so an upgrade never breaks; E5 holds that line and the log warns how many
   records are in clear. E1, E2, E6, G1 and I3 hold the encrypted path. Customers should set the key and keep
   it: a different key cannot read what the old one wrote (E3), and existing clear text is encrypted at the first
   boot that has the key (E6). The one remaining observation is I3's WARN on
   whether the *API* echoes the TLS private key in its response; decide whether that response should mask it.
2. **Upgrade from a JSON `data.json` install** is the highest-risk path for existing customers. U1 runs
   it against a real legacy file (never commit one; `.local/` is git-ignored). It cannot log in as the
   file's users (their passwords are unknown) and does not cover an *encrypted* legacy store, so also do it
   by hand on a copy of each customer's file: put the customer's `data.json` in `DATABASE_FOLDER`, start a node with `DB_TYPE=sqlite`
   then again with `DB_TYPE=postgres`, and compare users, API keys, catalog managers and VMs
   before/after. The importer's own tests are in `src/database/legacy_migrator/`. E6 covers the other
   upgrade (SQL database written by an earlier build, credentials in clear text) automatically.
3. **Scale.** Nothing here loads thousands of rows. For the largest customers also run
   `go test -count=5 ./database/...`, `-shuffle=on`, and `make test-integration`.
4. **Orchestrator-to-host VM operations that need a real guest** (start, stop, exec) are outside
   this runbook; `qa/vm-placement-reservations` and `qa/vm-devices-api-v2` cover them.

## Cleanup

The run stops its nodes and drops `qa_orch` / `qa_host` on exit (unless `QA_KEEP=1`). Part H
creates one VM named `qa-sql-*` and removes it in H3; if a run is interrupted, delete it with
`prlctl delete <name>`. Temp folder: `$QA_TMP` (printed at the end).
