# Changelog

All notable changes to this project will be documented in this file.
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.2.0] - Unreleased

- feat: **anonymous, aggregated telemetry for finding instability.** API calls are no longer sent one event per
  request with the raw URL. They are aggregated and sent every 5 minutes as `PD-DEVOPS::API_STATS`, grouped by route
  template (`/api/v1/orchestrator/machines/{id}/status`, so calls for different ids add up), status code, an error
  class (`client`, `auth`, `server`) and a probable-cause `error_kind`, with count and p50/p95/max latency. New
  events: `API_PANIC` for recovered handler panics, `JOB` for every finished job (duration, step counts, failed step,
  error kind), and `COMMAND_STATS` for the duration and failures of `prlctl`, `prlsrvctl`, `prl_disk_tool`, `packer`
  and `git`. The heartbeat now carries a coarse host profile: OS and Parallels Desktop versions, CPU, bucketed RAM
  and disk, VM counts by guest OS, and the service's own goroutine, memory and uptime figures. Only fixed
  vocabularies and numbers are sent; error text, ids, names, paths and hosts never are. See the new Telemetry page.
- feat(telemetry): **a stable anonymous id for deployments that move, and a replica count.** In Kubernetes the machine
  id is the node's, so pods reported as different users, or as one. In a pod the service now creates a random id once
  and keeps it in the database (new table `telemetry_identity`), so every replica and every redeploy that uses that
  database reports as the same user, with nothing to configure. Outside Kubernetes the machine id is used as before,
  so existing installs keep their id; Kubernetes installs get a new id once. `TELEMETRY_INSTALL_ID` (a random UUID) is
  an optional override. A deployment with no usable id used to be reported under one shared fixed user; it now gets a
  random id for the process and is marked `install_id_source=ephemeral`. Every event also has an `instance_id` (a hash
  of a random value created at startup), so the number of running replicas per user is the number of distinct
  `instance_id` values in a window.
- fix(telemetry): **telemetry events sent on behalf of clients are now filtered.** The event a client sends with a catalog
  pull (or a PDFile `CLIENT` line) was forwarded to Amplitude as is, including its event name, properties and ids.
  Now only the event `DEVOPS::PULL_MANIFEST` is accepted, event and user properties are dropped, and the client id
  is used only if it is a random UUID, in which case it is hashed. An `origin` label is kept if it is a short slug.
  The PDFile path used to send `DEVOPS:PULL_MANIFEST` (one colon) and now sends the same name as the API, and its
  `success` value now reflects the result of the pull. The payload that was printed to stdout is no longer printed.
- feat(telemetry): **`PD-DEVOPS::VM_OPERATION` shows which kinds of VMs are pulled, cloned and created.** One anonymous
  event per catalog pull, clone and packer-template create: guest OS, architecture, bucketed image size, catalog
  storage provider type, cache hit or miss, a class for the destination (default, user home, external volume) and
  duration and outcome. No names, ids, versions, hosts or paths.
- fix(telemetry): **telemetry no longer sends the raw machine id.** `hardware_id`, the Parallels Desktop license UUID
  (`pd_uuid`) and the client supplied `sourceId` are dropped, and the device id is now a SHA-256 hash. The `user_id`
  is unchanged. The `CALL_API_ENDPOINT` event is replaced by `API_STATS`, so dashboards using it need updating.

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
- test: **the Parallels Desktop command line now has an integration tier of its own.**
  `make test-prlctl` runs the real service — command construction, JSON decoders, event
  monitor, cache, IP and debounce workers and all — against a fake `prlctl` and
  `prlsrvctl` that keep a JSON model of a host and answer from it, so a flag spelled
  differently, a renamed JSON key or a rephrased sentence fails a test instead of a
  customer. It covers the VM list fields, the event pipeline end to end, the VM lifecycle
  and configuration, snapshots and their database mirror, IP resolution, host capacity and
  the licence. It runs anywhere; a second tier (`make test-prlctl-real`, plus
  `make capture-prlctl-fixtures`) checks the same assumptions against the real binaries on
  a Mac, is read-only unless `PRLCTL_INTEGRATION_WRITE=1` names a `devops-it-` VM, and
  skips itself everywhere else. See [Testing against
  prlctl](docs/docs/devops/getting-started/prlctl-testing.md). No production code changed.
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

- feat: new `s3-compatible` catalog storage provider for MinIO, Cloudflare R2 and other S3 API services, with streamed pulls
- fix: pushing to Cloudflare R2 no longer fails with XAmzContentSHA256Mismatch when using the `s3-compatible` provider
- docs: document the `s3-compatible` connection string and options in the catalog concepts page
- feat: TLS certificates hot-reload on Linux, macOS and Windows from files (TLS_CERTIFICATE_SOURCE=file), so a certbot / Let's Encrypt or cert-manager renewal is served without a restart or a deploy hook
- feat: a renewed certificate is only swapped in when the new pair validates (key matches, chain parses, valid now, not older than the one served), so a half-written, corrupt or expired renewal keeps the working certificate
- feat: certificates reload on a timer (TLS_CERT_RELOAD_INTERVAL), on SIGHUP or through POST /v1/config/tools/reload, with expiry warnings at 30, 14, 7 and 1 days
- feat: GET /v1/config/tls reports the served certificate and the last reload error, never key material
- feat: TLS certificates can be served from the macOS Keychain with non-exportable keys (beta), with prldevops tls inspect and prldevops tls trust
- feat: configuration changes apply live through tiers: immediate, soft restart without dropping listeners, or reported as needing a process restart
- feat: POST /v1/config/tools/drain and undrain park a node for upgrades; the health probe answers DRAINING and running jobs finish, with SIGTERM drain governed by DRAIN_TIMEOUT
- fix: the macOS Keychain TLS source builds against the macOS 27 SDK and names the fix when the key prompt is dismissed
- fix: POST /v1/config/tools/reload accepts a request body of at most 4 KiB
- chore: macOS release builds compile with CGO_ENABLED=1 and CI vets and tests the Keychain code
- test: qa/tls-keychain-live-reload builds and signs the current checkout, runs the automated scenarios (including certbot-style symlink swaps) and adds a guided script for the manual ones
- docs: TLS certificates (file, certbot / Let's Encrypt, Kubernetes / cert-manager, Keychain), live reload and drain documented under docs/docs/devops
- Encrypted stored credentials with ENCRYPTION_PRIVATE_KEY on SQLite and PostgreSQL: catalog manager passwords and API keys, orchestrator host authentication, reverse proxy TLS private keys, and catalog provider secrets (one sealed envelope per provider)
- Without a key nothing is refused: credentials are stored in clear text as before and a warning counts them; adding a key later encrypts existing clear-text values on the next start
- Host-only nodes (host module, SQLite) generate a private local credentials.key (ENCRYPTION_AUTO_KEY=false disables it); orchestrators, catalog nodes and PostgreSQL nodes never do
- Reads fail loudly under the wrong key instead of returning empty credentials, and routine host refreshes no longer rewrite unchanged credentials
- Credentials are decrypted by the node that owns them and handed on to the node that needs them, so nodes with different keys keep working together
- Catalog manager credentials are never returned by the API (masked as ********) and a failed encryption no longer silently drops a value
- The reverse proxy TLS private key is no longer returned by any API response (masked; the certificate stays readable); sending the mask back in an update keeps the stored key and creating a host with it is refused
- Fixed credentials imported from a legacy data.json staying in clear text until the next restart: the import now encrypts what it copied in the same start
- JSON import now keys vm_snapshots on (host_id, vm_id, id), same as the table
- Fixed VM snapshots that could not be cached by an orchestrator (UNIQUE vm_snapshots.id when the same snapshot is stored for a host and for the local store): primary key is now (host_id, vm_id, id), migrated at start on SQLite (rebuild) and PostgreSQL (key replaced) with no row lost
- SQLite database file and its -wal/-shm files are created owner-only (0600) and an existing world-readable file is restricted at start
- Helm: no PVC is created or mounted when database.type is postgres, and an existing PVC is kept, never deleted
- Added qa/sql-backends, a black-box runbook that runs the assembled service on SQLite and PostgreSQL and diffs the outcomes (auth, API keys, encryption at rest, upgrade from a JSON data.json, restarts, concurrency, VM mirroring)
- Docs: database-upgrade.md now has a pre-upgrade checklist, a credential encryption section, a "what can go wrong" table and three rollback paths; configuration.md, helm-chart.md and postgresql.md updated
- Tests added for the secret codec, backfill, host-only key, catalog manager mapper and controller, TLS masking, vm_snapshots migration and composite-key import, SQLite permissions and the import hook
- feat: virtual machine devices get a typed, validating API under `/v2` (`/v2/machines/{id}/devices…`), with the same operations mirrored on the orchestrator through both route families
- feat: device mutations report the resulting device, `boot_order`, `vm_state`, `requires_restart` and `warnings`, and fail with a machine-readable slug
- feat: guards refuse unsafe device changes: disk images already attached to any VM, shrinking a disk, resizing on a running VM, and detaching or destroying a disk referenced by a snapshot
- feat: add API version 2 registration and a `Patch` verb on the internal API client
- feat: typed serial ports and disk `state` in the VM hardware model
- fix: `device/remove` on `PUT /v1/machines/{id}/set` no longer fails with `invalid operation remove`; `device/connect` is accepted by validation as well
- fix: unknown device names return 404 instead of 400; attaching an image already on the same VM returns 409 instead of 500
- docs: new "Managing VM Devices" guide section, regenerated swagger, Postman collection and API reference pages, CHANGELOG entry
- test: manual QA runbook runner for the v2 device API (`qa/vm-devices-api-v2/`)
- fix: two concurrent VM creates targeting the same host are no longer both accepted; placement now claims capacity per host before dispatch and refuses with the shortage named
- feat: orchestrator capacity reservation ledger with a lease, a reconciler and a fail-closed 503, configurable through `PLACEMENT_*` settings
- feat: cluster-wide VM name uniqueness per owner, including creates still in flight
- feat: optional host-side CPU admission gate (`VM_CPU_ADMISSION_ENABLED`, `VM_CPU_OVERCOMMIT_RATIO`)
- feat: per-replica settings (`node:<machine-id>` scope) and replica identity, so several orchestrators can share one database
- feat: `GET /v1/config/hardware` reports `orchestrator_node_id`, `machine_id` and `placement`; host resources report `pending_cpu` and `pending_memory`
- feat: a node can serve catalog machines over HTTP from its own directory
- feat: local testing stack (`make dev-local-*`, `make dev-host-*`) with an automated placement QA in `qa/vm-placement-reservations`
- fix: pulls from a catalog node's HTTP endpoints no longer fail at the metadata file
- fix: concurrent catalog creates no longer fail each other on the cache-folder access test
- fix: per-replica settings written with `?node=` now keep their value
- fix: catalog manager credentials work with PKCS#8 RSA keys and are stored as text, which fixes the UTF-8 insert error on Postgres
- fix: URL whitelist/validation, node id, reverse-proxy timeout and migrate dry-run settings now honour the config file
- Reworked the settings endpoint
- Added the settings documentation
- Updated the documentations and api reference
- fix: Issue where the hardware was not being reported due to incorrect json mapping
- feat: add synchronization logic for HOST_MODE with Parallels Desktop
- test: implement tests for host module synchronization behavior
- feat: add GORM-based settings persistence layer
- feat: implement synchronization engine for settings
- feat: create effective value views for settings
- test: add unit tests for effective value views and synchronization
- feat: add SqlDatabaseType to OrchestratorHost and related models
- feat: implement GetSQLDatabaseType function for runtime SQL engine reporting
- feat: update EnabledModulesForReport to include sql_database module
- test: add tests for SQL database type reporting functionality
- feat: GORM-backed SQL data layer — records live in SQLite (`prl-devops.db`) by default
- feat: PostgreSQL backend via `DB_TYPE=postgres` + `DB_DSN` (enablement in progress; SQLite is the supported default)
- feat: automatic import of legacy `data.json` into the SQL store on first start, with completion marker
- feat: `DB_*` environment variables and flat `db_*` config keys with validation and secret-safe logging
- feat: Helm chart `database.*` values for SQL storage
- deprecated: legacy JSON data layer; removal scheduled for v1.3.0; `DB_TYPE=legacy` stays as a documented escape hatch until then
- fix: a malformed database connection string no longer leaks DSN secrets into boot logs
- fix: flaky test suite — race-detector cluster and temp-dir daemon cleanup stabilized
- docs: Configuration, Upgrading to the SQL Database and PostgreSQL Setup guides; architecture/README updates
- test: SQL data-layer parity harness and per-domain test suites
- chore: gorm/sqlite/pgx dependencies; CI guard against new legacy-engine callers
- Use HTTPS for public-IP discovery with five-second attempt timeouts and a three-second curl connection timeout.
- Preserve the wget fallback and existing IP cache.
- Add regression coverage using fake executables without network calls.
- Enable file logging in staging and production, writing to tmp rather than the database volume.
- chore: install missing stylesheet dependencies in the documentation workflow
- deps: bump golangci/golangci-lint-action from 7 to 9
- deps: bump actions/checkout from 4 to 7
- deps: bump github.com/glebarez/go-sqlite from 1.21.2 to 1.23.0 in /src
- deps: bump golang.org/x/crypto from 0.59.0 to 0.60.0 in /src
- deps: bump github.com/jackc/pgx/v5 from 5.10.0 to 5.13.0 in /src
- deps: bump golang.org/x/sys from 0.50.0 to 0.51.0 in /src
- deps: bump json from 3.1.0 to 3.2.0 in /docs
- deps: bump github.com/go-sql-driver/mysql from 1.10.2 to 1.11.0 in /src
- deps: bump azure/setup-kubectl from 4 to 5
- deps: bump docker/setup-buildx-action from 3 to 4
- deps: bump actions/checkout from 4 to 7
- deps: bump actions/upload-pages-artifact from 3 to 5
- deps: bump actions/deploy-pages from 4 to 5
- deps: bump golang.org/x/crypto from 0.58.0 to 0.59.0 in /src
- deps: bump github.com/go-sql-driver/mysql from 1.7.1 to 1.10.2 in /src
- deps: bump github.com/swaggo/swag from 1.16.3 to 1.16.6 in /src
- deps: bump golang.org/x/sys from 0.49.0 to 0.50.0 in /src
- deps: bump bulma-clean-theme from 0.13.3 to 1.3.1 in /docs
- deps: bump jekyll-feed from 0.17.0 to 0.18.0 in /docs
- deps: bump jekyll-redirect-from from 0.16.0 to 0.17.0 in /docs
- deps: bump actions/setup-node from 3 to 7
- deps: bump actions/setup-go from 4 to 7
- deps: bump azure/login from 2 to 3
- deps: bump docker/build-push-action from 6 to 7
- deps: bump github.com/go-jose/go-jose/v4 from 4.1.6 to 4.1.9 in /src
- deps: bump github.com/swaggo/files/v2 from 2.0.0 to 2.0.2 in /src
- deps: bump github.com/stretchr/testify from 1.11.1 to 1.12.1 in /src
- deps: bump golang.org/x/text from 0.39.0 to 0.44.0 in /src
- deps: bump github.com/amplitude/analytics-go from 1.0.1 to 1.3.1 in /src
## [1.1.9] - 2026-11-12

- fix: ensure archive entry names are relative and handle leading separators
- test: add tests for ArchiveEntryName and its behavior with paths
- feat: add per-host VM count limit functionality
- feat: implement counting logic for VMs based on state
- test: add tests for VM count limit functionality

## [1.1.8] - 2026-11-06

- test: add tests for IP probing eligibility and resolution
- feat: improve IP resolution handling for macOS VMs
- refactor: streamline IP worker lifecycle management

## [1.1.7] - 2026-11-04



## [1.1.6] - 2026-11-04

- docs: add architecture section and CHANGELOG feature entry in README
- docs: create feature brief for database layer migration to GORM
- docs: establish a detailed plan for GORM migration architecture
- fix: issue with how we processed the host schema for websockets communication

## [1.1.5] - 2026-10-30

- fix: ensure disk size and free disk size are accurately reported
- test: add tests for disk info refresh and caching behavior

## [1.1.4] - 2026-10-29

- updated packages: upgraded curl, coreutils, bash, musl-utils, and ca-certificates in Dockerfile

## [1.1.3] - 2026-10-12

- This update modifies the `Start` method in `http_listener.go` to register routes before starting the listener, specifically for HTTPS-only mode. This ensures that all controllers are properly served when the server is initialized in a secure context. Additionally, a new test file `http_listener_tls_test.go` has been added to verify that controllers are registered correctly in HTTPS-only mode.

## [1.1.2] - 2026-09-30

- This update introduces additional fields to the ApiServiceConfig struct, allowing for the configuration of system resources such as memory, CPU, and disk space. The writeServiceConfigFile function has been modified to handle these new fields, ensuring they are correctly written to the configuration file. Additionally, tests have been added to verify the correct behavior of these changes.

## [1.1.1] - 2026-09-28

- Please include a summary of the change and which issue is fixed. Please also include relevant motivation and context. List any dependencies that are required for this change.
- Fixes # (issue)

## [1.1.0] - 2026-09-22

- added tutorial for Jenkins dynamic build agents 
- bugfix: removed URL processing from env var ORCHESTRATOR_PUBLIC_URL
- bug-fix: added v1 prefix for /machines POST request
- Prevent duplicate VM start during catalogue machine creation
- Documentation, helm charts updated for new flag DISABLE_HTTP_WHEN_TLS
- Documentation for HTTPS-Only Mode Setup
- Added `DISABLE_HTTP_WHEN_TLS` environment variable
- Comprehensive TLS validation (cert/key pair, expiration)
- HTTP server conditionally disabled when TLS enabled
- HTTPS-first architecture (starts before HTTP)
- Safety fallback to HTTP if TLS fails
- 10 new unit tests covering all scenarios
- Orchestrator-as-Catalog VM creation support
- Fixes [532](https://github.com/Parallels/prl-devops-service/issues/524)
- [x] New feature (non-breaking change which adds functionality)

## [1.0.5] - 2026-07-22

- fixed HTTP method types in /machines
- fix: fixed cloning a VM with a name is failing in the orchestrator mode
- #524 # Type of change
- [x] Bug fix (non-breaking change which fixes an issue)
- Added Jenkins minimum required version in user guide
- Merged parallel jobs into a single sequential job — Previously deploy-orchestrator and deploy-catalog ran as independent parallel jobs. Combined into one `deploy-services` job with conditional steps to prevent namespace CPU quota conflicts (2 CPU limit). Retained conditional deployment flexibility — Can still deploy orchestrator only, catalog only, or both via deploy_orchestrator/deploy_catalog input flags.
- Use python3 to extract kubelogin and fix unzip error (runner does not have `unzip` pre-installed)
- Fixed `--wait/--atomic` redundancy — `--atomic` already implies `--wait`; refactored to elif to avoid specifying both flags simultaneously
- Added --hide-notes to Helm deploy commands to reduce log verbosity.
- Runtime masking added for OIDC subject and audience.
- Cluster name and resource group added as repository secrets - values not exposed in logs.
- Lowered CPU limits per pod in both std & prd values files so rolling upgrades can run old and new pods concurrently.
- Update workflow permissions. Add actions: write to allow createWorkflowDispatch calls. 
- GitHub-hosted runners cannot resolve the private AKS API endpoint. Switch to self-hosted runner with network access to the private cluster.
- Convert kubeconfig to use azurecli login mode to bypass interactive browser prompts. Fixes errors in CI.
- Add a 30-minute timeout safeguard to prevent the step from hanging indefinitely.
- Install kubelogin with GITHUB_TOKEN for AKS authentication
- Fix deployment workflow, namely Helm deploy steps by installing kubelogin.
- Summary of change:
- Updated the workflow job gate to use the boolean dispatch input directly:
- if: ${{ inputs.deploy_orchestrator }}
- Fixes # (issue)
- The SecretProviderClass and workload identity (used to access Key Vault) are created by the infra repo, so that app must be synced before deploying this chart. The runtime Kubernetes Secret is then synced by the CSI driver when the application pod starts.
- Repository secrets and variables for Azure login and AKS context must be configured.
- OIDC trust uses the main branch subject because GitHub Environments are not available on the current plan.
- Chart changes take effect only after merge to main and redeployment.
- Type of change
- [x]  Bug fix (non-breaking change which fixes an issue)
- [x]  New feature (non-breaking change which adds functionality)
- [x]  This change requires a documentation update
- **What changed**
- 1. Deployment workflow
- Added separate deploy jobs for orchestrator and catalog.
- Added workflow inputs to deploy either component independently.
- Documented workaround for GitHub Environments limitation: OIDC trusted subject is main branch ref.
- 2. Environment-specific Helm values
- Added dedicated staging and production values overlays.
- Tuned replica count and resource requests/limits per environment.
- Added node affinity and tolerations for the intended node pool.
- Added envFrom runtime secret consumption pattern.
- 3. SecretProviderClass integration in app deployment
- Added optional CSI volume and mount in deployment template.
- CSI mount is opt-in and remains disabled by default in base values.
- Enables runtime sync flow: Key Vault to CSI to Kubernetes Secret to pod environment.
- 4. Template fixes
- Fixed incorrect security key gating condition to use the correct encryption private key field in templates.
- Prevents render issues when inline secret fallback paths are used.
- **Required repository configuration**
- **Secrets:**
- STG_AZURE_CLIENT_ID
- STG_AZURE_TENANT_ID
- STG_AZURE_SUBSCRIPTION_ID
- PRD_AZURE_CLIENT_ID
- PRD_AZURE_TENANT_ID
- PRD_AZURE_SUBSCRIPTION_ID
- Variables:
- STG_AKS_RESOURCE_GROUP
- STG_AKS_CLUSTER_NAME
- PRD_AKS_RESOURCE_GROUP
- PRD_AKS_CLUSTER_NAME
- **Secret prerequisites and expected keys**
- Runtime Kubernetes Secret must exist before app rollout, populated by infra-managed SecretProviderClass sync.
- Expected keys:
- JWT_HMACS_SECRET
- ENCRYPTION_PRIVATE_KEY
- ROOT_PASSWORD
- Why this pattern:
- Security: no secrets committed to values files.
- Operations: secret rotation in Key Vault without chart changes.
- Portability: chart consumes envFrom and remains provider-agnostic.
- **Deployment order**
- Sync infra secrets app and verify runtime secret exists in namespace.
- Deploy orchestrator and catalog via workflow (independently or together).
- Validate pod readiness and application startup logs.
- Checklist
- [x]  I have performed a self-review of my own code
- [ ]  I have made corresponding changes to the documentation
- [ ]  My changes generate no new warnings
- [ ]  I have run tests that prove my fix is effective or that my feature works
- [ ]  I have updated the CHANGELOG.md file accordingly

## [1.0.4] - 2026-07-06

- Fixed a nill ptr panic when the compression level is not mentioned in the PD file.
- Invoking a validate call when push is invoked via CLI, the validate call is being invoked in a REST call
- Jenkins plugin use case with prldevops 
- Fixes #470 
- Please include a summary of the change and which issue is fixed. Please also include relevant motivation and context. List any dependencies that are required for this change.
- Fixes # (issue)

## [1.0.3] - 2026-06-22

- change the way we install the service, reducing the amount of environment variables and adding more in the config file

## [1.0.2] - 2026-06-11

- Implemented file locking mechanism to fix concurrent saves issues in linux
- Updated correct URLs in documentation.
- Fixed some of the broken urls on buttons
- Added special clarity telemetry

## [1.0.1] - 2026-06-05

- Added caching for Parallels Desktop license information with TTL.
- Introduced methods for license status checks (active, trial, volume).
- Updated telemetry item to include hashed user ID and license properties.
- Implemented the new refreshed documentation page using the new use cases
- Fixed an issue where the host would not issue job updates back to the orchestrator
- Fixed a bug where the orchestrator would not choose a host based on the number of mac VMs rather the number of running mac VMs
- Added debug logs around the event emitter
- Fixed other small issues
- Improved error management for packer_templates controller
- Part of #245 
- Improved API return codes and error messages for performance controller.
- Part of #245 
- Added a new way of authenticating in the API: api_key
- API Keys are now associated with a user this is the first step to make them granular and they will become PAT later on, you will still be able to create a system wide keys later on

## [1.0.0] - 2026-04-13

- Improved API return codes and error messages for authorization controller
- Part of #415 
- Improved API error return codes and error messages for cache controller. 
- part of #415 
- [x] New feature (non-breaking change which adds functionality)
- Improved API return codes and error messages for ssh controller
- Added the snapshots to the orchestrator machines
- Fixed some issues with the roles and claims
- Fixed a bug in the snapshot management when running it as a service
- Fixed an issue where a new Host in the orchestrator never populated the VMs at start
- Fixed an issue in the macOS service install and the modules
- Fixes # (issue)
- Improved API return codes and error messages for users controller. 
- Improved API return codes and error messages for user-configs controller
- Added internal flags for roles and claims
- Added small fixes to the caching system
- Updated the discord icon in the documentations
- Updated the meeting scheduler link to parallels
- Improved API return codes and error messages for events controller
- Fixes different issues
- Fixes # (issue)
- Improved API return codes and error messages for api_key controller.
- Implemented the new role/claim system
- Created all the new endpoints to support the new system
- Added new event emitter messages for users/roles/claims
- Other small fixes
- Fixed a issue where the messages for some of the jobs did not make sense
- Added the ability to persist the record ids in the jobs
- Added a tiny delay between the JOB_UPDATE and JOB_COMPLETE messages for the UI
- Fixed an issue where the orchestrator would not update hardware in real time
- Improved API return codes and error messages for claims controller.
- Implemented the new `catalog_manager` module
- Fixed an issue where the host was not being enabled by default
- Added machine ids to the end jobs
- Fixed several issues with our ssh deployment
- Other small fixes
- Improved API return codes and error messages for roles controller.
- Added new user configuration endpoint to assist the UI in persisting user releated configurations
- Fixes several issues with desync on orchestrator and the Hosts
- Added linux and containers memory management
- Improved the stats report for linux smoothing the UI spring effect
- Fixed some of the automation issues found for the new ssh deploy
- Fixed some other minor issues
- Added the missing windows disk space for unblocking release
- Updated PR flow to include macOS/Linux/Windows builds to detect these issues
- Now the host will have fully sync diskspace tracking (this can be an external disk) #403 
- We will use this disk space info to determine if we can create a VM in the host or not
- Now we are also tracking the number of mac VM's running
- New endpoint `/config/diskspace` users can query about disk space available for the cache dir and parallels home directory
- Now we will brodcast diskspace and MacVMs running currently through the events channels 
- Moved the docker container to GitHub Packages
- Added new flow to register with orchestrator from host
- Added a new endpoint to deploy a host from the orchestrator
- Fixed an issue with the auto set of the modules that are enabled
- Added a new module, cors, this will allow auto enabling of the cors that is needed for the UI
- Changed the default api port from 80 to 3080
- Created a new type of enrollment tokens for single use
- Fixed an issue in the orchestrator that made the real time communication fail in some new hosts 
- Other small fixes
- Improve the concurrency when uploading
- added a dynamic part size chunking
- Fixed some issues during the job tracker
- Implementing the new linux install flow from the cmd #405
- Added the new version management and distribution channels
- Added CORS by default, this will help the UI
- Added a small fix for a diff issue when both arrays did not match in lenght
- Fixed an issue where the modals where using dependencies that they should not have
- Fixed and issue where the catalog manager was duplicatinf headers
- Added the ability to force delete a vm, from the host and orchestrator
- Bugfix fixed the deletion of virtual machines in the orchestrator, caused by variable shadowing 
- Added the new async endpoint for the push #399 
- Added some new fixes for the job tracker and reset of positions
- Added a fix where job tracker would not keep message positions
- Added a fix some work like compress and upload were not tracking correctly
- other small fixes in the storage providers
- Implemented new set of functions that will expose the list snapshots, create snapshots, delete snapshots, delete all snapshots for particular VM and revert the snapshot for host and orchestrator.
- Created all the database entries for the snapshots and link them to the VMs. And also added them in to the event emitter.
- Implemented code for emit events to our consumers on these changes using a new message type.
- Created documentation for all the snapshot end points, refer the documentation for more info and examples.
- Updating host resources in real-time, based on events from PDfM

## [0.9.21] - 2026-02-20

- Improved cache auto refresh to detect state changes too.
- Corrected vm state change logic to call findVmSync.
- We'll now check the cache several times with a delay to find a VM. If we still can’t find it, we'll then use a method that doesn't rely on the cache to retrieve it.

## [0.9.20] - 2026-02-18

- Added the ability to have the auth token as a query parameter for UI compatibility
- Added the new Artifactory user/password authentication
- Added a workaround to get a ip address from macOS vms if we fail to get it from the config

## [0.9.19] - 2026-02-17

- Fixed a racing condition where the cache checks would remove any vm that would be downloading

## [0.9.18] - 2026-02-17

- Now we will be performing a folder access test while initialising and performing a PULL operation 
- Improved finding VM logic,  now we will search for VM in the cache and the system 
- Added the cache refresh rate as a variable
- Added a small fix for Cors endpoints
- Introduced new config flag `VM_FORCE_CACHE_REFRESH` to refresh cached VM's for every 5 minutes.By default flag value set to true
- Log Improvements when VM is not found
- Please delete options that are not relevant.
- [X] Documentation Change
- [X] New feature (non-breaking change which adds functionality)
-Fixed bug in pull functionality to check existing VM's 
- Fixed URL for windows binary downloads in installation page
- Fixed /v1/machines/{id}/pause endtpoint that resting VM, insted of pausing VM.
- [X] Bug fix (non-breaking change which fixes an issue)
- Added a script to generate a Postman collection from Swagger/OpenAPI specification

## [0.9.17] - 2026-02-02

- Added deprecation notices for Packer template endpoints and updated documentation
- Fixed log level flag name as LOG_LEVEL
- By defualt log level set to INFO
- Refactored command execution in parallels service to fix non-sudo users failing to run commands
- Setting the mode of application before starting init, to properly init all modules
- Added more error messages for the PULL endpoint
- Bugfix for deleted VM is not removed from cache
- Now user can send force as param to end point /v1/machines/{id}/stop to force stop the virtual machine

## [0.9.16] - 2026-01-23



## [0.9.15] - 2026-01-23

- Enhance GetSizeByteFromString to support additional units and improve error handling
- Fixes #343 
- Added the missing property for the path where we want to clone
- Fixed an issue where operations would fail if there was spaces in the vm name
- Resolve VM registration and retrieval issues
- Fix machine name being incorrectly set to empty during registration
- Fix race condition where cached VMs are not updated immediately after registration 
- Added a retry mech to fetch cache vm if it fails 
- switch to manual VM fetching to ensure data consistency after registration
- Work around prlctl limitation where VM info is incomplete when ID is not specified in command arguments
- Fixes # (issue)
- Feature: Added HasWebsocketEvents field to the Orchestrator Host API,providing clients with a reliable source of truth for real-time event capabilities.
- Improvement: Optimized database performance by implementing lightweight status updates for WebSocket events, avoiding full record rewrites.
- Fix: Enhanced connection reliability by tying the "Connected" status strictly to verified pong responses rather than just TCP connection establishment.
- Fix: Resolved delay in reconnection events by triggering an immediate ping upon connection, ensuring instant status updates.
- Improvement: Refactored connection monitoring to automatically detect and handle stale WebSocket connections without redundant network traffic.
- bugfix: Associate user with added VM in processVmAdded function
- docs: add Events Hub user guides and reference documentation
- Introduces a new documentation section for the Events Hub WebSocket service in `docs/docs/devops/events-hub/`.
- Add `overview.md`: Covers WebSocket protocol details, authentication (Bearer/API Key), connection limits, and available channels (`global`, `pdfm`, `orchestrator`, `health`).
- Add "How-to" guides:
- `how-to-monitor-VM-events.md`: Subscribing to VM lifecycle events with JSON payload examples.
- `how-to-monitor-orchestrator-events.md`: Monitoring cluster-level events like host health and VM state changes.
- `how-to-send-heartbeat.md`: Implementing ping/pong logic to keep connections alive.
- `how-to-send-unsubscribe-requests.md` & `how-to-know-my-client-id.md`: Managing subscriptions and client identity.
- Visualizations: Integrate Mermaid.js todocs: add Events Hub user guides and reference documentation
- Closes #332 
- Add `event-load` test command to spawn a dedicated load test server
- Implement mock auth and realistic PDFM VM event broadcasting (100 events/sec)
- Register HealthService to support bidirectional ping/pong health checks
- Add k6 script ([loadtest/hub_load.js](loadtest/hub_load.js) for capacity testing:
- Subscribes to both `pdfm` and `health` events
- Tracks latency, message loss, and throughput
- Verifies bidirectional communication via periodic pings
- Closes #333 
- New Event Type: orchestrator - Subscribe via /v1/ws/subscribe?event_types=orchestrator
- Real-time Host Health Updates: Receive notifications when orchestrator checks host health
- Real-time VM State Updates: Get instant notifications for VM lifecycle events across all managed hosts
- closes #321 
- **Real-time Updates:** Eliminates polling delay for hosts with WebSocket support
- **Reduced Load:** Significantly decreases API calls for event monitoring
- **Backward Compatible:** Gracefully falls back to polling for legacy hosts
- **Scalable:** Efficient connection pooling and resource management
- **Resilient:** Automatic reconnection and error recovery mechanisms
- Part of #321 
- Loading the cfg file properly
- Corrected log messages
- HealthService: Implemented a singleton HealthService to handle health events (e.g., ping -> pong) using a decoupled Broadcaster interface.
- SystemHandler: Implemented a singleton SystemHandler to handle system events (e.g., client-id) using a decoupled Broadcaster interface.
- Optimized Routing: Refactored handleClientMessage to avoid double-marshalling. It now performs partial parsing of the header and passes the raw []byte payload directly to handlers via RouteMessageCmd.
- Type Safety: Enforced usage of constants.EventType throughout the system
- Testing: Added comprehensive unit tests for HealthService, SystemHandler, and Client (Reader/Writer/Handler), significantly improving code coverage.
- closes #319 
- Now all parallels engine events are posted to event's emitter
- User's can now subscribe to PDfM type events and start listening to real time events through a websocket connection.
- Now Parallels service will broadcast  VM_REMOVED,VM_ADDED and VM_STATE_CHANGED to events emitter
- closes #320 
- After the new event emitter we had a racing condition during the catalog pull process where after registering we would check immediately the presence of a VM but this would not be there due to the event not being fired on time
- Added a new function to get VMs that gets it sync
- Updated dependencies on the cache function to this method
- Created WebSocket connection handler with support for multiple event type - subscriptions.
- Introduce a type‑safe EventType to replace string literals and prevent processing errors.
- Added client read/write functions (clientReader/Clietnwriter) for bidirectional WebSocket - communication.
- Implemented connection limiting per IP address with debug/release build variants.
- Added events controller with WebSocket subscription and unsubscription endpoints.
- Added EventEmitter configuration for ping interval and pong timeout settings.
- Integrated EventEmitter service initialization during application startup.
- Achieved 57% overall code coverage for the eventEmitter package.
- related to #319 
- Implemented EventEmitter for managing WebSocket event broadcasting.
- Created a Hub for handling client connections and message broadcasting.
- Added Client struct to represent connected WebSocket clients.
- Introduced methods for sending messages to specific clients, all clients, or by event type.
- Implemented graceful shutdown for the EventEmitter service.
- Added tests for environment isolation, EventEmitter functionality, and Hub operations.
- Included helper functions for setting up test environments and clients.
- Ensured proper cleanup of environment variables and client connections during tests.
- related to #319 
- Implemented a new Event Monitor function in the current DevOps Parallels Desktop service.
- This will read the output of the Event Monitor from prlctl and update the cached list of VMs depending on the state.
- Now the whole `ParallelsService` uses event emitter to get real-time status of Vm's 
- Now in API/Orchestrator will have the real-time VM status
- PARALLELS_DESKTOP_REFRESH_INTERVAL config is deprecated, vm status is always real-time 
- Fixes [315](https://github.com/Parallels/prl-devops-service/issues/315)
- Fixes [317](https://github.com/Parallels/prl-devops-service/issues/317)
- Removed alludo branding from the documentation
- Added the new Clarity cookie consent form to the page
- docs(catalog): add MinIO storage provider details and update push/pull examples with links
- Updated GitHub links and enhanced folder structure descriptions in `source_code` page
- Added missing configs descriptions for pd files
- Updated configuration documentation with new settings for catalog and reverse proxy
-  Added the ability to disable catalog api credentials obfuscation using env variables (backward compatibility with older clients)
- Introduced new endpoints for retrieving system logs and streaming logs via WebSocket.
- Added endpoint to fetch orchestrator host system logs.
- Implemented endpoint for retrieving orchestrator host reverse proxy configuration.
- Updated error response structure across various endpoints to use "error" instead of "message".
- Enhanced API documentation to reflect the new endpoints and changes in response formats.
- Added support for compressing manifest files during the generation process.
- Introduced new fields in the PushCatalogManifestRequest model to handle compression options.
- Updated the manifest generation logic to calculate original and packed sizes, and log compression details.
- Added command processors for handling new PDFile commands: COMPRESS_PACK, FORCE, IS_COMPRESSED, VM_REMOTE_PATH, VM_SIZE, and VM_TYPE.
- Implemented the runImportVM function to handle the import of VMs with the new parameters.
- Enhanced validation logic to ensure proper handling of new command arguments.
- Refactored the logic for extracting API documentation from Go files to improve clarity and maintainability.
- Added module information retrieval to enhance the handling of import paths in the documentation process.
- Update documentation links to reflect new directory structure for security and catalog sections
- the /v1/auth/users API response will include a detailed ApiErrorDiagnosticsResponse object. This diagnostics object provides a full call stack plus categorized errors and warnings to help developers identify the cause and the failing component for any request failures.
- Fixes # (issue)
- #245 

## [0.9.14] - 2025-09-30

- Fix an issue where decompressing could cause a concurrency issue
- Please include a summary of the change and which issue is fixed. Please also include relevant motivation and context. List any dependencies that are required for this change.
- Fixes # (issue)
- Fixed the dead clicks in the documentation
- License update
- Added a new catalog storage provider for the MinIO an example of a connection string would be (provider=minio;endpoint=http://1localhost:9000;bucket=example;access_key=minioadmin;secret_key=something_secret;use_ssl=false;ignore_cert=true)

## [0.9.13] - 2025-04-29

- Promoted some unstable code to stable
- Added a chunk manager for faster downloads
- Added the new prlcopy script if PD 20.2.0 or above, system will use 'prlcopy' binary else, system will try to compress and upload the file using exec command, Fixes #227 
- Added a better way to manage the blocks
- Incremented the bufferSize for decompression to 40mb
- Fixed a documentation issue
- Added new canary release
- Fixed some extra bugs
- Added a new method for the streaming for testing
- Added an unstable stream for was to test speed on aws
- Please include a summary of the change and which issue is fixed. Please also include relevant motivation and context. List any dependencies that are required for this change.
- Fixes # (issue)
- Fixed some bugs with log streaming
- Fixed an issue where we would not be able to  get the version after deploy
- Fixed an issue where we would get the logs wrong in the container
- Added a new function to create log files
- Updated the helm chart with the logs variables
- implemented the new log channel streamer for the WebSocket to avoid opening the file
- Added a clean option to the beta deployment
- Allow the ability to disable the tls certificate if the environment variable is set
- Added the host logs endpoint to the orchestrator
- Added the host stream logs endpoint to the orchestrator
- Added a way to use a debug version when  running debugger
- Fixed the detection for the default log location
- Fixed an issue where we would not be able to detect the file location for the logs and therefor not stream it
- added an error message if file logger is disabled
- enabled file logger by default
- Added an endpoint to return the log file
- Added an endpoint to stream the logs using websockets
- Fixed an issue where if we would set the log to file from the config.yaml it would not read it at startup
- Added a new script to add the correct changelog to the beta versions
- Added an option to keep old beta versions if needed
- Added a default version to the beta pipeline
- Added a caching integrity check for all cache catalog
- Added the new sign method for the pipeline
- Added the ability to sign the files locally
- Fixed an issue where containers images were not providing telemetry
- Updated some of the steps to build 
- Fixed the issue with the windows build
- Added a strategy to test all build targets during PR
- Fixed an issue where the decompressor would failed to deal with symlink that did not exist
- Fixed an issue where the stream process would not catch all of the errors from the decompressor
- Moved unused code to another file until we release the version
- Added an environment variable to set the path for the log file `PRL_DEVOPS_LOG_FILE_PATH`
- Added an environment variable to disable the streaming process for the remote storage provider `DISABLE_CATALOG_PROVIDER_STREAMING`

## [0.9.12] - 2024-11-13

- Fix timeout for the apis and set the default to 5 hours
- Added more information to the orchestrator hosts endpoint
- Added a fix for the push copy file
- Added a fix in the uninstall of the root service to also clear the database file

## [0.9.11] - 2024-11-12

- Improved orchestrator timeouts
- Added system-reserved data to the orchestrator

## [0.9.10] - 2024-11-11

- Fixed an issue with the CPU threshold that was added twice to the orchestrator
- Fixed an issue with the CPU count as it was not taking into consideration we already had reserved cpus
- Added a higher timeout to orchestrator hosts health checks
- added missing timeout in some of the orchestrator api calls
- Adds the support for an orchestrator to query the hardware endpoint of a host returning the raw data to use with terraform
- Fixed a bug on the execute endpoint where it would give an error if the command was present but the script was not
- Fixed an issue where the orchestrator would not take into account the 2 vms limitation when gathering the necessary space
- fixes #229
- Added the new reverse proxy to allow advanced port forwarding to the target vm
- Added the same endpoints to be controlled by the orchestrator
- Added better hardware info where we added more information about the system
- Fixed an issue with the logs being showed where they should not be
- resolves [PBI] Enable reverse proxy for port forwarding #226
- Added the External IP Address to every virtual machine if known
- Added the Internal IP Address to every virtual machine if running
- Changed the docker image from scratch to alpine to allow for cpu and external ip address
- Added the external IP Address to the config hardware endpoint
- Added the OS name to the config hardware endpoint
- Added the OS version if available to the config hardware endpoint
- Added the new hardware fields to the orchestrator hosts endpointFixes # (issue)
- resolves #224

## [0.9.9] - 2024-10-29

- Fixed an issue where in some endpoints, if the body was wrong, we would receive two json body instead of the correct one
- Added environment variables to the execute endpoint
- Fixed some issue with the pipeline
- Bumps the bundler group with 1 update in the /docs directory: [rexml](https://github.com/ruby/rexml).
- Fixed an issue where the name of the catalog would be wrong when importing vms

## [0.9.8] - 2024-10-17

- Fixed an issue where we would not be able to compile for windows
- Fixed an issue where the clone copy would not always be used
- Fixed an issue where the telemetry could generate a nil pointer issue
- Fixed an issue where the pull file would still need the provider even if not needed
- Fixed an issue where the db was being saved more often that needed

## [0.9.7] - 2024-10-16

- Fixed an issue where the copy would fail if the source and destination were in a removable disk
- Fixed an issue where the metadata would contain the provider credentials in the file
- Fixed an issue where if the vm was very big it could timeout during cp process
- Fixed an issue where running prldevops command in the same machine as running the api would corrupt the database
- Added a new endpoint to update a catalog manifest provider connection string
- Added the ability to use environment variables in the pdfile
- Added the ability to import vms from a remote storage that are not in pdpack format
- Added the ability to auto recover the database from a backup if it is corrupted
- Added a controller to delete the catalog cache
- Added a controller to delete the catalog cache for a specific manifest
- Added a controller to get all the existing catalog cache
- Added a retry to the load of the database to account for slow mount devices
- Please include a summary of the change and which issue is fixed. Please also include relevant motivation and context. List any dependencies that are required for this change.
- Fixes # (issue)
- Fixed a missing image in the catalog documentation

## [0.9.6] - 2024-09-19

### Fixed

- Added the ability to disable the tls validation
  
## [0.9.5] - 2024-09-16

### Fixed

- Fixed the service install plist

## [0.9.4] - 2024-09-09

### Fixed

- Fixed an issue where some pushes would not update the manifest in the catalog

## [0.9.3] - 2024-09-09

### Fixed

- Removed an extra debug line that existed in the code
- Added minimum requirements to the pdfile and catalog db
- Fixed an issue with the pull command that would break if you had more than one machine starting with the same name
- Add `envFrom` key to Helm values

## [0.9.2] - 2024-09-06

### Fixed

- Added a progress message to show how much did we download/upload when using the command line

## [0.9.1] - 2024-09-05

### Fixed

- Updated telemetry event names to use same convention

## [0.9.0] - 2024-09-05

### Fixed

- Fixed an issue with the telemetry in pdfile

## [0.8.8] - 2024-08-23

### Fixed

- Updated the helm chart to allow users to add nginx ingress
- Updated the helm chart to allow multiple storage

## [0.8.7] - 2024-08-20

### Added

- Added client to the pull request from the catalog

## [0.8.6] - 2024-07-11

### Fixed

- Issue when trying to update an orchestrator host that is offline

## [0.8.5] - 2024-07-09

### Fixed

- Issue where the hardware info would crash if only one VM was present

## [0.8.4] - 2024-06-19

### Fixed

- Issue with the workflow that would not change the internal version

## [0.8.3] - 2024-06-19

### Fixed

- Issue that caused a crash when the user was querying the hardware endpoint

## [0.8.2] - 2024-06-18

### Fixed

- Issue that prevented the push of a manifest if the metadata already existed in
  the catalog
- Issue where the delete of a catalog would fail if the ID was used
- Issue with documentation links in the index.md for discord

### Changed

- Added version to all telemetry events
- Added more information to the hardware endpoint

## [0.8.1] - 2024-06-17

### Fixed

- Generation of the Helm Charts
- Issue where some missing details in telemetry would crash

### Changed

- Added better readme documentation
- Updated some documentation

## [0.8.0] - 2024-06-03

### Added

- Added caching mechanism for  local vms, this allows a better management of the
  local vms and reduces the amount of queries to the database, it does have the side
  effect of not showing the vms in real time, but it will show them by default
  every 30s you can change this by setting the environment variable `PARALLELS_DESKTOP_REFRESH_INTERVAL`
- Added a new endpoint to update a host in a orchestrator `[PUT] /api/v1/orchestrator/hosts/{id}`
- Added a backup system for the database, this will backup the database every 2h
  and will keep the last 10 backups by default, this can be changed by setting the
  environment variable `DATABASE_NUMBER_BACKUP_FILES` to the number of
  backups you want to keep and `DATABASE_BACKUP_INTERVAL_MINUTES` to the interval
  you want to backup the database
- Moved the memory database to be saved to a file every 5 minutes, this will allow
  for a better management of the memory database and will allow for a better
  recovery in case of a crash, it will also save on exit or on crash, you can change
  the interval by setting the environment variable `DATABASE_SAVE_INTERVAL_MINUTES`
- Added K6 scripts to perform load tests on the API
- Added a favicon to the documentation

### Fixed

- Fixed an issue where we were trying to get the virtual machines for other users
  when not being a super admin
- Fixed some memory leaks in the orchestrator
- Fixed some other small issues
- Fixed some issues that would report a missing vm immediately after
  creating it

### Changed

- Moved database saving process to a 5 minutes setting to avoid overloading the
  database with too many requests
- Changed the way the orchestrator was checking for VMs status changes to avoid
  overloading the database
- Moved all the old commands to the new exec with context to enable timeouts
- Added a 30 seconds timeout when checking the status of the local vms

## [0.7.1] - 2024-05-29

### Added

- Adding telemetry fix and encryption of PII

## [0.7.0] - 2024-05-18

### Fixed

- Fixed an issue where the user was not being set as super admin even if the
  flag was set to true
- Fixed an issue where the user was not being able to be updated
- Fixed an issue with the service plist

## [0.6.9] - 2024-05-17

### Fixed

- Fixed wrong images being displayed in the documentations

## [0.6.8] - 2024-05-16

### Fixed

- Fixed a issue with the copy system where it would not copy the files correctly

## [0.6.7] - 2024-05-16

### Fixed

- Fixed a issue with the orchestrator where it didn't start the auto refresh

## [0.6.6] - 2024-05-16

### Fixed

- Fixed a issue with the orchestrator where it would delete a vm but reported failed
- Fixed an issue with the orchestrator where sometimes it could report back
  a 500 server error
- Fixed an issue with the copy command that would take a long time to copy

## [0.6.5] - 2024-05-15

### Fixed

- Fixed an issue with telemetry where the user_id was not being sent correctly

## [0.6.4] - 2024-05-15

### Added

- Added a new unified install script to be used  in mac/linux
- Added ability to add/remove tags from catalog manifests
- Added ability to add/remove roles from catalog manifests
- Added ability to add/remove claims from catalog manifests

### Fixed

- Fixed an issue were the executable would not read the configuration file
  correctly if it was on path
- Fixed an issue were we could not add two hosts with the same url and different
  ports
- Improved our helm chart

## [0.6.3] - 2024-05-14

### Changed

- Changed the examples documentation to add more details
- Changed the documentation to have vscode on it

### Fixed

- Fixed an issue were the orchestrator did not allow execute commands from container
- Fixed an issue with the Docker file where it was building for the wrong platform
- Fixed some typos in the documentation

## [0.6.2] - 2024-05-13

### Added

- Added a script to install the service in macOS

### Fixed

- Fixed several issues with the orchestrator
- Fixed an issue where the push command would not read the PROVIDER connection
  string correctly
- Fixed an issue with concurrency configuration saving that could lead to old
  results being saved

## [0.6.1] - 2024-05-02

### Added

- Added some extra commands to the command line interface
- Improved documentation on GitHub Actions and Orchestrator use cases
- Added Start/Stop endpoints to the orchestrator
- Added Amplitude Key to the docker images

### Fixed

- Fixed several issues with the orchestrator
- Fixed and issue with the pull catalog where it could hang

### Changed

- Improved caching methodology to reduce waiting time

## [0.6.0] - 2024-03-26

### Added

- Added the machine id to the output of a pull request in the catalog
- Added the ability do do a catalog pull request without the need to specify the
  local machine path, this will be taken from the user configuration in PD
- Added a spinner to the long running commands for pull and push to notify the
  user that the command is still running
- Added a new endpoint to easily clone a virtual machine `/api/v1/machines/{id}/clone`
- Added the ability to **enable** and **disable** a host from the orchestrator
- Added the ability to configure the API **CORS policies** by passing environment variables

### Fixed

- Fixed an typo in the docker-compose file that would not allow the root password
  to be updated
- Fixed an issue in the pull from the catalog where if there was an error the
  system would crash
- Fixed an issue where the provider would not take into account the host with a
  schema present
- Fixed a bug where the system would crash with a waiting group being negative
- Fixed a bug where queries could get stuck while saving to the database
- Fixed an issue where some credentials would be left behind in temporary files
- Further security fixes to the codebase

### Changed

- Packer Templates and Vagrant box endpoints are now disabled by default due to security
  concerns on remote execution of code, you can enable them by setting the environment
  variable `ENABLE_PACKER_PLUGIN` and `ENABLE_VAGRANT_PLUGIN` to `true`

## [0.5.6] - 2024-03-14

### Added

- Improved logging
- Addressed the gosec security findings
- Simple Reverse proxy
- Adding templates for the issues and bugs
- Add new license agreement to readme
- project rename for prldevops
- Implement amplitude telemetry
- fixing installation filename
- Improved user_id to fix issue with sending telemetry
- Improving the orchestrator host management
- Adding the ability to execute and import in pdfile
- initial github pages revamp
- Fix pull cmd by
- further fixes to the documentations

### Changed

- improved user_id to fix issue with sending telemetry

## [0.4.6] - 2024-01-20

### Fixed

- Fixed an issue where the api base context was not setting the log correctly
  resulting in missing log lines

## [0.4.5] - 2024-01-16

### Added

- added the ability to have a config file for the apiclient, this will help
  users to configure the api with more ease and also will allow them to share
  that same configuration. It will either look for a config file in the current
  directory with the following rules, `config.json`, `config.yaml`, `config.yml`
  you can also add the `.local` before the extension to make it a local config
  you can also specify the path to the config file using the `--config` flag

### Fixed

- fixed a bug where if the JWT token was invalid or empty the client would reset
  the connection without a proper error handling
- fixed a bug if the user would setup the current instance to also be part of the
  orchestrator and the API key would change, then the orchestrator would not be
  able to authenticate

### Changed

- The system will now use the config class to read all of the configuration, this
  will allow us to have a more consistent way of reading the configuration and where
  to search for those values, this allows for example for a parameter to be set in
  either a environment variable, a config file or a command line flag, the order
  of precedence is the following, command line flag, environment variable, config
  file
- updated documentation to reflect the changes in the configuration

## [0.4.4] - 2024-01-12

### Added

- brute force attack protection, this will lock accounts after x attempts, by
  default 5 attempts and will use by default incremental wait periods for each
  failed attempts, all of these parameters can be changed
- added the ability to sign a token with different algorithms, by default it will
  use HS256, but you can change it to RS256, HS384, RS384, HS512, RS512, this will
  cater for the request we had for asymmetric keys
- added a random secret generator for the default HS256 is none is provided, this
  is a change from previous versions where we used the machine id as the secret
  this will increment the security of the default installation
- added a password complexity pipeline for checking if the users passwords adhere
  to the complexity requirements, this can be disabled if required, by default the
  password complexity is enabled and the complexity is set to 12 characters, at least
  one uppercase, one lowercase, one number and one special character
- added a diagnostics class to better cater for errors and exceptions, this will
  allow us to better handle errors and exceptions and return a more meaningful
  error message to the user a the moment is not used in all of the code, but we
  will be adding it to all of the code in the future

### Changed

- added back the ability to hash passwords using the SHA256 algorithm, this was
  removed in a previous version, but we have added it back as some users already
  had passwords hashed using this algorithm and this was breaking them. the default
  installation will use the bcrypt algorithm

### Fixed

- fixed an issue where the token validation endpoint was not working and only accepted
  GET requests, it now accepts only POST requests as expected and documented

## [0.4.3] - 2024-01-09

### Added

- added parallels calls when checking the host's health
- added the ability for the apiclient to have a timeout

### Fixed

- fixed a bug where a host would not show it status correctly

## [Unreleased]

### Added

- Initial project setup
