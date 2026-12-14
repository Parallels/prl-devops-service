---
layout: post
title:  "Release 1.2.0"
date:   Unreleased 00:00:00 +0000
categories: Changelog
---

# Whats New

- feat: **new `s3-compatible` catalog storage provider** for MinIO, Cloudflare R2, Ceph, Wasabi and other S3 API
  services, with streamed pulls like the AWS provider. Behaviour is chosen by a profile detected from the endpoint
  (or set with `profile=`) and every setting can be overridden in the connection string. The `r2` profile signs
  uploads with an unsigned payload over HTTPS, which fixes `XAmzContentSHA256Mismatch` when pushing to Cloudflare R2.
  The `minio` provider is unchanged. See the catalog concepts page for the options.

- fix: **a database failure at start no longer leaves the service running on the wrong data.** When the SQL database
  could not be opened or migrated, or the one-off import of a legacy `data.json` failed, the service was meant to
  stop. It only did so when started as `prl-devops-service api`. The Docker image, the Helm chart and the macOS
  daemon start it without the `api` word, so instead it carried on: on an empty database, or by falling back to the
  old JSON store, which looked like data had been wiped. Writes made in that state did not reach the SQL database.
  The service now stops with the error however it is started. A pod with a database problem therefore crash-loops
  and shows the cause in its log instead of serving.
- fix(helm): **the SQLite volume is kept on uninstall and pods are no longer rolled.** The PersistentVolumeClaim is
  now annotated `helm.sh/resource-policy: keep` in every mode, not only after a switch to PostgreSQL, so
  `helm uninstall` no longer deletes the claim and, with dynamic provisioning, the disk holding the database. When
  the chart mounts that claim the Deployment uses the `Recreate` strategy: a rolling update ran the old and new pod
  against the same SQLite file at once, and the new pod's schema migration could fail on the lock. Upgrades now
  have a short outage while the pod is replaced.

- feat: `enabled_modules` in the hardware info now also lists the SQL engine behind `sql_database`, as
  `sql_database_sqlite` or `sql_database_postgres`. Like `sql_database` it is reported, never configured, and is
  absent on the legacy JSON store.
- fix: **credentials imported from a legacy `data.json` stayed in clear text until the next restart.** The sweep that
  encrypts clear-text credentials ran when the database connected, before the one-off JSON import, so host
  credentials, reverse proxy TLS keys, catalog manager passwords and catalog provider secrets copied from the old
  store were only encrypted by the second start. The import now encrypts what it has just copied, in the same
  start, when a key is configured.
- docs: the SQL upgrade page now has a pre-upgrade checklist, a full section on credential encryption (setting the
  key, starting without one, adding it later, what the API shows), a "what can go wrong" table and three rollback
  paths. Read it before upgrading a production system.
- fix: **the reverse proxy TLS private key is never returned by the API, and the SQLite file is private.** The key came
  back in clear in every reverse proxy host response, in the host hardware info and in an orchestrator's host
  records. It now shows as `********` (the certificate stays readable). It is write-only: sending a response back
  as an update (`key: "********"`) keeps the stored key, and creating a host with that placeholder is refused. The
  SQLite database file, and its `-wal`/`-shm` files, are created owner-only (0600) instead of world-readable, and an
  existing file open to group or others is restricted at start; the log says so. If a backup job reads the
  database as another user, give it access by other means (it is the same data you encrypt credentials to protect).
- fix: **VM snapshots could not be cached by an orchestrator.** `vm_snapshots` was keyed on the snapshot id alone, but
  the same snapshot is cached once per owner (each registered host, and the node's own local store on a node
  that is both orchestrator and host), so the second writer failed with `UNIQUE constraint failed:
  vm_snapshots.id` and `GET /v1/orchestrator/hosts/{id}/machines/{vmId}/snapshots` answered 404 for a snapshot
  Parallels had just created. The key is now `(host_id, vm_id, id)`. The table is migrated at start on SQLite
  (rebuilt) and PostgreSQL (key replaced) in one transaction, with no row lost, and the JSON import writes with
  the same key. No action is needed.
- fix: **credentials are no longer stored in clear text, and catalog manager credentials are never returned.**
  Three places held secrets in the clear or could expose them. Catalog manager passwords and API keys were stored
  unencrypted whenever `ENCRYPTION_PRIVATE_KEY` was unset, a failed encryption silently dropped the value, and
  the response mapper still carried a path that returned them decrypted; responses now always show `********`
  and a credential is stored encrypted whenever `ENCRYPTION_PRIVATE_KEY` is set. The credentials an orchestrator keeps for a
  host (`orchestrator_hosts.authentication`) the reverse proxy TLS private key (`reverse_proxy_hosts.tls`) and the credentials of a catalog
  manifest's remote storage provider (`catalog_manifests.provider`: password, API key and secret `meta` entries such
  as an S3 secret key, sealed together in one envelope because every catalog request scans every manifest) were
  plain JSON; their secret members are now sealed (`enc:v1:`) inside the same column on SQLite and
  PostgreSQL, leaving the rest of the JSON readable. Reads fail loudly under the wrong key instead of returning
  an empty credential that a later update would write over the ciphertext, and routine host refreshes no longer
  rewrite credentials they did not change. Rows written by earlier versions are encrypted in place on the first
  start with a key; with no key the log warns how many records still hold clear text. **Upgrade note:** nothing
  breaks if `ENCRYPTION_PRIVATE_KEY` is unset: credentials are then stored in clear text exactly as before. Set
  it (and keep it) to get them encrypted. A host-only node (host module, no orchestrator, SQLite) generates a
  private local key (`credentials.key` in its data folder, owner-only) the first time it needs one, because its
  installer never sets a key; orchestrators, catalog nodes and PostgreSQL nodes never do, since replicas and
  ephemeral pods would lose it (`ENCRYPTION_AUTO_KEY=false` turns this off). Credentials are decrypted by the node that owns them
  and handed on in clear (over the API) to the node that needs them, so nodes with different keys keep working
  together, and a stored credential that cannot be decrypted is now an error instead of being passed on as if it
  were a password. See
  `docs/docs/devops/getting-started/database-upgrade.md`.
- fix: **the Helm chart no longer creates or mounts the local PVC when `database.type` is `postgres`**, since
  the data is in PostgreSQL. A PVC that already exists in the cluster is kept rather than deleted on upgrade
  (it keeps rendering with `helm.sh/resource-policy: keep`), so moving an existing release off SQLite never
  destroys the old data. Default (SQLite) renders are byte-identical to before.
- test: **`qa/sql-backends` runs the assembled service against SQLite and PostgreSQL and diffs the outcomes**:
  authentication and lockout, RBAC, API keys, encryption at rest with a plaintext scan of the databases and
  logs, settings, hosts, VM updates, concurrency, restarts and wrong-key behaviour. See its `qa-runbook.md`.
- feat: **TLS certificates now hot-reload**, so renewing a certificate no longer needs a service
  restart. `TLS_CERTIFICATE_SOURCE` selects where the served certificate comes from — `env`
  (the historical base64 `TLS_CERTIFICATE`/`TLS_PRIVATE_KEY`, the default, byte-for-byte unchanged
  behaviour), or `file` (`TLS_CERTIFICATE_FILE`/`TLS_PRIVATE_KEY_FILE` name full-chain PEMs, and
  certbot `live/` or Kubernetes `..data` symlinks work as-is) — and an atomic holder backs
  `tls.Config.GetCertificate`, so a swap never blocks or half-publishes a handshake. A stat+SHA-256
  poll of the pair every `TLS_CERT_RELOAD_INTERVAL` seconds (default 60), a `SIGHUP`, or a
  super-user `POST /v1/config/tools/reload` (with optional `dry_run`) all trigger it; a candidate
  must validate against what is being served (private key matches the leaf, chain parses, inside
  the validity window, not older than the current one), so the window where certbot writes cert
  and key apart — or any corrupt/expired candidate — keeps the working certificate serving and
  only reaches the error log when the same failure repeats. Expiry warns at 30, 14, 7 and 1 days
  remaining, once per threshold. `GET /v1/config/tls` (super-user) reports source, subject,
  issuer, serial, validity and the last reload error — never key material.
- feat: **TLS certificates can now be served straight from the macOS Keychain** (beta, macOS
  builds). `TLS_CERTIFICATE_SOURCE=keychain` with `TLS_KEYCHAIN` (`system` or a path) and at least
  one identity filter — `TLS_KEYCHAIN_IDENTITY_LABEL` (CN), `TLS_KEYCHAIN_IDENTITY_SHA1` or
  `TLS_KEYCHAIN_ISSUER_CN` — resolves the served identity without the private key ever leaving the
  Keychain: handshakes sign through `SecKeyCreateSignature`, wrapped in a fail-fast timeout so a
  missing consent grant is a logged error, never a hung connection or a dialog (the service never
  handles a keychain password). Identities are re-listed on every reload, so a renewal imported
  under the same CN is picked up automatically. `prldevops tls inspect` lists identities and
  test-signs the filtered one — the non-interactive way to prove the silent-signing ACL (`-T` /
  team-ID partition list) before enabling the source. `prldevops tls trust` re-grants silent
  signing after an upgrade replaced the binary (safe to re-run, never handles a keychain
  password); when signing breaks the reload keeps the previous certificate serving and
  `GET /v1/config/tls` reports "binary no longer trusted for this key; run
  'prldevops tls trust'". Builds without `CGO_ENABLED=1` on darwin, and every non-macOS platform,
  fail loudly at startup validation instead of silently falling back.
- fix: **the macOS Keychain TLS source builds against the macOS 27 SDK and names the fix when the key prompt is dismissed.**
  The cgo layer no longer includes `LocalAuthentication.h` in plain C (the build failed on the new SDK), no longer
  compares Core Foundation references to `nil`, and sets the `LAContext` property `interactionNotAllowed` correctly (it
  called a selector that does not exist and aborted the process). A sign refused with `-128` — the consent dialog
  dismissed or denied — now reports "binary not trusted for this key; run 'prldevops tls trust'" like `-25308` does,
  instead of a bare `CSSM Exception`.
- fix: `POST /v1/config/tools/reload` accepts a request body of at most 4 KiB.
- test: **`qa/tls-keychain-live-reload` builds and signs the current checkout and runs the TLS/Keychain/live-reload
  scenarios.** `run.sh` covers Q1-Q3, Q6, Q9 and Q10; `manual.sh` guides the rest (the root LaunchDaemon against the System
  keychain, untrusted binary, renewal, upgrade, sleep/reboot, drain on an orchestrator, the customer canary), pausing
  where a person must look and recording a verdict. Handshake checks require a completed handshake, because the server
  sends its certificate before it signs.
- feat: **configuration changes can now be applied live**, without dropping the service. The
  configuration file is polled every `CONFIG_RELOAD_INTERVAL_SECONDS` (default 5, `0` disables
  the timer; the poll is rename-safe, so deploy-by-move works), a `SIGHUP` or a super-user
  `POST /v1/config/tools/reload` (`scope: tls|config|all`, optional `dry_run`) trigger the same
  path. Every known setting carries a tier: tier 1 applies immediately (hot readers or a
  subscriber — e.g. `LOG_LEVEL`, the JWT/password-policy/brute-force options, the certificate
  reload interval), tier 2 lands via a **soft restart** that rebuilds the router and module
  services and publishes them atomically (`API_PORT`, `API_PREFIX`, CORS, the module set, TLS
  enablement, ports — the response lists the restarted modules in `soft_restarted`), tier 3 is
  honestly reported as `needs_process_restart` with the reason (database
  paths, log file handles, node identity). The soft restart never closes the listening sockets:
  new ports are bound before old ones are drained and in-flight requests keep running, so a
  reload under continuous traffic drops no connection. A candidate is vetted before anything changes: invalid
  YAML, an unparsable value or a failed subscriber aborts the whole reload and the previous
  configuration keeps serving. The response and the logs list keys and tiers only — secret values
  from the diff are never echoed. Settings whose tier made the restart obsolete
  (`LOG_LEVEL`, `ENABLE_CANARY`, `ENABLE_BETA`, placement and catalog-local keys) lost their
  `RequiresRestart` flag in the settings console catalog.
- feat: **a node can now be drained before it is replaced**, so a service upgrade is a planned
  event instead of a health-check incident. Super-user `POST /v1/config/tools/drain` (optional
  `{"timeout_seconds":300}`) parks the node: the health probe answers `DRAINING` (still HTTP 200,
  so the node is never flushed as unhealthy — the orchestrator keeps its last known VM state and
  simply stops selecting the host), new jobs and long operations are refused with 503 and a
  `Retry-After`, the stale-job watcher pauses, and running jobs keep working. `POST
  /v1/config/tools/undrain` returns the node to `active` at any time. On `SIGTERM` the node enters
  drain itself and, when the drain was started through the endpoint — the documented upgrade flow:
  drain, wait, replace the binary, restart — gives running jobs up to `DRAIN_TIMEOUT` seconds
  (default 300, `0` disables the wait) to finish before the servers close. Jobs left mid-flight at
  a drained stop are recovered at startup with an "Interrupted by drain" note in the job history,
  distinct from a crash.
- feat: **a catalog node and an orchestrator node now come up together on a laptop**, so the features that
  only exist between nodes — placement deciding which host gets a VM, a host pulling a machine pack from a
  peer — can be exercised without a deployment and without somebody's object storage.
  `developer/docker-compose.dev.yml` brings up `devops-catalog` on `127.0.0.1:5080`, `devops-orchestrator` on
  `127.0.0.1:5081` and one Postgres on `5436` holding two databases, so the two nodes' `AutoMigrate` runs can
  never meet in the same schema; the macOS host is not containerised, because Parallels Desktop is the product
  under test there, and joins through the orchestrator like any other host. Each node reads exactly one file
  from `developer/config`, and the compose file deliberately carries no `environment:` block for them: an
  environment variable outranks the config file, so a key set in both would silently stop being editable where
  a developer looks for it. Everything mutable lives in `developer/data`, ignored outright, its mount
  directories created by `make dev-local-dirs` rather than committed — a placeholder file inside the Postgres
  mount is `PGDATA` content, and Postgres refuses to initialise a non-empty one — with the host's own state
  kept outside the repository under `$HOME/.prl-devops-dev` so a reset can
  never delete a developer's VMs. `make dev-local-up` builds and starts it, `make dev-local-verify` proves it,
  `make dev-host-build/run/register` bring the mac into it. Documented in
  `docs/docs/devops/getting-started/local-testing-stack.md`.
- feat: **a node can now serve catalog machines over HTTP from its own directory**, so a
  host pulls from a peer the way it pulls from any object store — and so that path can be
  tested without somebody's cloud account. `GET`, `HEAD` and `PUT` on
  `/v1/catalog/local/{catalogId}/{version}/{architecture}/pack` and `/metadata`, backed by
  the one directory `CATALOG_LOCAL_PATH` names and nothing else: the path a manifest row
  carries is never consulted, a machine the catalog has no row for is not served, a
  request from a key bound to no account is refused, and a machine that is tainted or
  revoked stays out of service on the read path as well as the write one. Downloads
  publish the checksum the catalog holds and a pull that does not match it is discarded;
  uploads are bounded by `CATALOG_LOCAL_MAX_UPLOAD_MB` and land atomically. The matching
  client is a second `local-storage` provider: `host=<key>:<secret>@<node>:<port>` talks
  to these endpoints, `catalog_path=<folder>` reads the disk, and neither ever does the
  other's job. Everything is behind `CATALOG_LOCAL_HTTP_ENABLED`, which defaults to off —
  and off means the routes are not registered at all, not that they answer "no". Documented
  in `docs/docs/devops/catalog/local-catalog.md`, with
   `developer/pdfile/push-to-local.pdfile` as the working example of pushing a machine in from
   `~/Parallels`.
- fix: **a pull from a catalog node's HTTP endpoints no longer fails at its first file.** The pull
  provider refuses to keep any download the node did not vouch for with an `X-Package-Checksum`, but the node
  only published one for the pack — the metadata sidecar was served without it, and a sidecar cannot carry its
  own checksum, so every pull died on `served <name>.meta without a checksum` before a byte of the image moved.
  The node now hashes the sidecar it is about to send (it is capped at 1 MB) and advertises that, which
  protects the transfer and leaves the pack checksum as the thing that vouches for the content.
- fix: **two catalog creates running at once no longer fail each other on the cache-folder access test.**
  The probe that runs before every create touched and then removed one shared file, so when two overlapped the
  second `rm` found nothing to remove and the create failed with `Error removing test file in cache folder: ...
  No such file or directory` — on a test that had passed. Each probe now uses a file name of its own.
- fix: **a per-replica setting written with `?node=<machine-id>` now keeps its value.** The settings write
  handlers read the body through a helper that parses the request as a form first, and a URL with a query string
  counts as a form: the JSON body was never read, so the value arrived empty — `value "" ... is not an integer`
  for a numeric key, and an empty identity stored for `ORCHESTRATOR_NODE_ID`, which then never renamed the
  replica. The settings handlers now decode the JSON body directly.
- feat: **the catalog's storage contracts are now testable without infrastructure**. A
  conformance contract (`catalog/tester`) drives any provider through the promises a host
  depends on — existence, size, published checksum, a pull that arrives byte-for-byte with
  no partial file left behind, and a hostile path in the manifest row that must not decide
  what gets served — and a catalog harness (`catalog/catalogtest`) stands up a node with a
  catalog directory, an API key and an HTTP server inside a test. `prl-devops-service
  test-providers catalog-providers` now exercises the local transports first and always:
  the ones that need no credentials configured and therefore go unnoticed when they break.
  The remote legs are unchanged and still run only when a `*_TEST_CONNECTION` is set.
- feat: **placement is now visible and configurable where the rest of the node is
  configured**. `GET /v1/config/hardware` on an orchestrator reports
  `orchestrator_node_id` — the name this replica stamps on its reservations and on
  the jobs it owns — and `machine_id`, the hardware id that addresses it. The
  module list it returns now includes **`placement`** when capacity admission is
  actually guarding dispatch, meaning the switch is on *and* the SQL data layer is
  live: a replica on the legacy JSON data layer leaves it out with the switch on,
  so the list describes behaviour rather than intention. It is reported and never
  configured — it stays out of `ENABLED_MODULES`.
- feat: **the placement and host-admission knobs are manageable through the
  settings service**, alongside the rest of the configuration:
  `PLACEMENT_RESERVATION_ENABLED`, `PLACEMENT_RESERVATION_TTL_MINUTES`,
  `PLACEMENT_RECONCILE_INTERVAL_SECONDS`, `ORCHESTRATOR_NODE_ID` (orchestrator) and
  `VM_CPU_ADMISSION_ENABLED`, `VM_CPU_OVERCOMMIT_RATIO` (host). A stored value
  takes precedence over the environment, as it does everywhere else in that
  service; the environment remains the fallback for anything never written. The
  TTL and the sweep interval are read once when placement starts and are therefore
  marked `requires_restart`, which the console uses to ask for one; the two gates
  and the ratio apply without a restart. Catalogued defaults are taken from the
  same constants the getters read, so the two cannot drift apart.
- feat: **per-replica settings (`node:<machine-id>` scope)**, the prerequisite for
  several orchestrator replicas sharing one database. Stored configuration lives in
  that shared database, so a value that must differ per replica has to be keyed by
  machine the way a host override is keyed by host; the layer wins over the shared
  `orchestrator` scope for its own machine only, and host bundles are built from an
  allow-list of host scopes so these rows can never be pushed to a host. Address it
  with `?node=<machine-id>` on the orchestrator value endpoints. `ORCHESTRATOR_NODE_ID`
  is accepted nowhere else — one shared identity row would be read by every replica
  attached to the database and merge their ledgers and job ownership into one — and
  two machines cannot claim the same identity: the write is refused and names the
  machine that already holds it, because two replicas answering to one name would
  sweep each other's running jobs at boot. Renaming a replica takes its rows with it
  (`jobs.owner_node` and its capacity reservations), so nothing is left belonging to
  a name that no longer exists, and deleting the override returns it to the name it
  derives for itself. Guides: Settings → Per-replica values, Host Selection →
  Configuring placement.

- fix: **a fresh PostgreSQL install can now start**. Two defects, both invisible on
  SQLite, both fatal on an empty PostgreSQL database. Legacy migration aborted with
  `ON CONFLICT DO UPDATE command cannot affect row a second time` when the same
  record was embedded under two parents (a VM stored inside two hosts): the batch
  handed one statement two rows with the same primary key, which SQLite absorbed by
  letting the later copy win — including its host assignment — and PostgreSQL
  rejected outright. Duplicate keys within a batch are now collapsed, first copy
  kept, with a warning naming what was dropped. And every load-order query asked
  SQLite for `rowid`, which PostgreSQL does not have, so seeding the default
  configuration failed (`column "rowid" does not exist`) and the process exited.
  Load order now resolves per engine (`rowid` on SQLite, the primary key on
  PostgreSQL) through one helper. Note what that trades: ids here are random, not
  time-ordered, so PostgreSQL gets a stable order rather than insertion order —
  lists may appear in a different order than on SQLite, and renaming a role or
  claim moves it in the list instead of holding its place.

- fix: **two concurrent VM creation requests targeting the same host are no
  longer both accepted**. Placement previously decided from the host's cached
  capacity snapshot and claimed nothing between that decision and the create
  reaching the host, so simultaneous requests could each be told the same free
  CPU count and both be admitted — over-committing the host and reporting a
  negative `total_available` afterwards. The decision now consults what is
  already promised (the orchestrator's reservation ledger and the host's own
  reported pending, combined per dimension rather than summed), and the chosen
  host is committed by an atomic per-host claim taken at dispatch time; a create
  that no longer fits moves to the next candidate or is refused with the
  shortage named (`CPU: required 6 logical CPUs, available 3`). Reservations are
  released when the job running the create completes or fails, and reclaimed by a
  reconciler otherwise. Requires the SQL data layer. Enforcement is on for
  orchestrators, with `PLACEMENT_RESERVATION_ENABLED=false` as the documented
  rollback; `PLACEMENT_RESERVATION_TTL_MINUTES` (default 120) bounds the lease and
  `PLACEMENT_RECONCILE_INTERVAL_SECONDS` (default 30) the sweeper. Each replica
  identifies itself with `ORCHESTRATOR_NODE_ID`, or with the machine's unique id —
  the one telemetry reports as `hardware_id` — when that is unset, so containers
  sharing a hostname still get distinct identities. A VM name that the owner
  already uses — created or in flight — is now refused at placement instead of
  failing on the host after the pack download. Hosts may enforce the same
  arithmetic themselves with the opt-in `VM_CPU_ADMISSION_ENABLED` /
  `VM_CPU_OVERCOMMIT_RATIO` (off by default) and then publish `pending_cpu` /
  `pending_memory`, which the host resources endpoint reports alongside the
  orchestrator's ledger. See Host Selection → What "available" means.
- feat: **GORM-backed SQL data layer** — records now live in SQLite by
  default (`prl-devops.db`) or in a PostgreSQL server
  (`DB_TYPE`/`DB_PATH`/`DB_DSN`/`DB_AUTO_MIGRATE`, flat `db_*` config
  keys); legacy `data.json` is migrated automatically on first start,
  with a completion marker written in the new database (#417, #424).
  PostgreSQL enablement is in progress — SQLite is the supported
  backend today. Guides: Configuration, Upgrading to the SQL Database,
  PostgreSQL Setup (docs site). See also the Deprecated entry below
  (#426).

- deprecated: **legacy JSON data layer (`src/data` engine + `JsonDatabase`)** is deprecated and scheduled for removal in v1.3.0 (#426, feature #417). Default storage is now GORM-backed: SQLite (`DB_TYPE=sqlite`, file `prl-devops.db`) or PostgreSQL (`DB_TYPE=postgres` + `DB_DSN`). Existing `data.json` files are migrated automatically on first start (#424) and become frozen source-of-past. `DB_TYPE=legacy` remains available until v1.3.0 as a documented escape hatch; using it logs a deprecation warning at startup. See the configuration & upgrade guides (#427 docs) for details.

- feat: **v2 device DTOs, enums and the `Hardware` → device mapper** land ahead of the v2 endpoints.
  `models/vm_device.go` carries the request/response shapes with boundary validation (type discriminator,
  one-of fields, enums, MAC/path syntax), `models/vm_device_mapper.go` is the single place reconciling
  request spellings with prlctl's read-backs (`host`→`host_only`, `expanded`→`expand`, `card`→`adapter_type`),
  and `Hardware` now models `serial0..n` as a typed `Serials` map instead of leaving it in the untyped
  `Extras` bucket. The `GET /v1/machines` output is unchanged byte-for-byte for a VM with a serial port:
  the typed device re-encodes to exactly the keys prlctl printed (verified per device key against the
  measured Hardware fixture in `.ai-agents/features/vm-devices-api-v2/experiments.md`), and unknown device
  keys still pass through `Extras` verbatim.

- fix: **`device/remove` on `PUT /v1/machines/{id}/set` no longer fails with `invalid operation remove`.** Request validation always accepted it and `SetVmDeviceOperation` never had the case, so the operation was unreachable (the reported blocker for detaching a disk). `op.Value` names the device (`hdd1`, `net1`, `cdrom1`, `usb`, …) and the request `flags` select the image mode — `detach-only` (default, image kept), `destroy-image`, `destroy-image-force`; any other flag, a second image flag or any `options` is a 400, and the argv is built from that allow-list only, never from the free-form passthrough, so no unrelated prlctl flag can ride along. `device/connect` is also accepted by validation now — it was already handled and rejected by validation alone. Only requests that answered an error before behave differently.

- feat: **virtual machine devices get a typed, validating API under `/v2`**, the first routes of the new version
  (v1 stays and is unchanged). `GET/POST /v2/machines/{id}/devices`, `GET/PATCH/DELETE …/devices/{name}` and
  `POST …/devices/{name}/connect|disconnect` manage disks, CD/DVD drives, network adapters, serial ports, sound
  and the USB controller through typed request bodies validated before anything reaches Parallels Desktop — and
  every mutation answers with what actually happened: the device as Parallels assigned it (names are Parallels'
  to give, and they are recycled), the boot order after the operation, and a restart notice only when Parallels
  itself gives one. The dangerous things Parallels accepts silently are refused by the API instead: shrinking a
  disk, and attaching one disk image to two VMs. Disks referenced by a snapshot cannot be detached or destroyed
  except with an explicit `image=destroy_force&confirm=<name>`, which says so in the response contract. Errors
  carry a machine-readable slug in `stack[0].error` (`snapshot_in_use`, `image_in_use`, `vm_running`,
  `restart_required`, …) with the data — snapshot names, image paths — beside it. Both orchestrator families
  (`/v2/orchestrator/machines/{id}/…`, `/v2/orchestrator/hosts/{id}/machines/{vmId}/…`) forward to the host's
  route and return its answer unchanged, so a 409 from the host reads the same from either side. The guide
  section [Managing VM Devices](/prl-devops-service/docs/devops/vm-devices/) documents what works and what does
  not, with the evidence level per operation, verified against Parallels Desktop `prlctl` 27.1.0 (58756);
  [Behaviour and Limits](/prl-devops-service/docs/devops/vm-devices/behavior-and-limits/) is its reference.


