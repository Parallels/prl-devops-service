# Declarative bootstrap file — users, api keys, hosts, catalog managers

Date: 2026-11-27
Status: approved design, pre-implementation

## 1. Problem

Everything needed to make a node usable has to be created through the API, by
hand, after the node is up: an account, an api key bound to it, a catalog
registered with the catalog manager, a host registered with the orchestrator.
That is fine for one operator who knows the order. It is not fine for
automation, for reproducible environments, or for the local testing stack, where
the acceptance steps past "the containers are healthy" are currently hand-minted
`curl` calls.

The ask is a `cloud-init.ini` shape: a YAML file passed at boot that declares
what the node should contain, applied idempotently, for the orchestrator first
and the host and catalog node after.

The four things it covers, and nothing else: users, api keys, hosts, catalog
managers — plus, on the host only, enrolment with an orchestrator.

## 2. What it is, and what it is not

| It is | It is not |
|---|---|
| A boot-time applier with a matching CLI command | An operator API — no new endpoints |
| Additive: it creates and converges, never deletes | A replacement for `src/startup/seeds/`, which supplies the built-in defaults it depends on |
| Hash-gated: applied once per version of the file | A configuration source — config file, flags, env and settings keep their precedence (`src/config/main.go:297-325`) |
| Reachable by automation | An agent installer — `DeployAndRegisterAgent` (`src/orchestrator/deployer.go:117`) already exists |

## 3. Decisions taken

| Question | Decision |
|---|---|
| How the file arrives | Companion file beside the node's config, same base name; overridable by flag and env |
| Second, tenth, hundredth boot | Once per file version: unchanged hash is skipped, changed hash re-applies |
| Update semantics | Per-resource field policy — mutable fields converge, credentials are create-only |
| Credentials in the file | `${VAR}` expansion, literals allowed |
| Malformed file | Bad file stops boot; bad entry logs and is retried, hash stays unclaimed |
| Run state | Dedicated append-only audit table, not the settings table |
| Stored file copy | As read, before expansion, credential fields `[redacted]` |
| `HOST_ADDED` event | Not emitted; replaced by a reachability pre-flight with a retry waterfall |
| Architecture | Applier package called from boot and from `prldevops bootstrap` |

## 4. The file

Name: `bootstrap`, not `init` (collides with Go's `init()` in every reader's
head) and not `seed` (`src/startup/seeds/` already means the built-in
defaults).

Resolution order, highest wins:

1. `--bootstrap-file=/path/to/x.yaml`
2. `BOOTSTRAP_FILE=/path/to/x.yaml`
3. Companion of the config file that was actually loaded
   (`src/config/main.go:63-85`): `prldevops_config.yaml` →
   `prldevops_config.bootstrap.yaml`, then `.bootstrap.yml`, then
   `.bootstrap.json`. The loader's own `extensions` list
   (`src/config/main.go:43-51`) is **not** reused verbatim — it opens with
   `.local.yaml`, which is an override mechanism, and composing it would look
   for `prldevops_config.local.yaml.bootstrap.yaml`
4. Nothing found → feature inert, one INFO line, no behaviour change

Item 4 is what makes this safe to ship: an existing installation that never
puts a file down sees no change at all.

**Module gating.** A section applies only where its module is enabled
(`src/config/modules.go`). A section whose module is off is skipped with a line
naming the module it wanted — never silent, never fatal:

| Section | Requires |
|---|---|
| `users`, `api_keys` | `api` |
| `hosts` | `orchestrator` |
| `catalog_managers` | `catalog_manager` |
| `enrollment` | `host` |

## 5. Schema

```yaml
version: 1

users:                                  # identity: username
  - username: ci-bot
    name: CI Bot
    email: ci@lab.local
    password: ${CI_BOT_PASSWORD}        # create only
    roles: [super_user]
    claims: [PUSH_CATALOG_MANIFEST]     # additive

api_keys:                               # identity: key
  - name: catalog-push
    key: catalog-push
    secret: ${CATALOG_PUSH_SECRET}
    user: ci-bot                        # optional; see §7 for what binding means

hosts:                                  # orchestrator only — identity: §6
  - host: http://192.168.1.30:5090      # or bare host + port/schema/path_prefix
    description: mac-lab-1
    enabled: true
    tags: [lab, arm64]
    authentication:
      api_key: ${HOST_AGENT_KEY}        # name:secret, or base64 of it

catalog_managers:                       # catalog_manager only — identity: name
  - name: local-catalog
    url: http://catalog:5080
    active: true
    authentication_method: api_key
    api_key: ${CM_API_KEY}

enrollment:                             # host only
  orchestrator_url: http://127.0.0.1:5081
  token: ${ENROLLMENT_TOKEN}
  host_name: mac-lab-1
  tags: [lab]
  port: "5090"
```

`hosts.host` accepts a URL or a bare hostname because `OrchestratorHost.GetHost()`
handles both (`src/data/models/orchestrator_host.go:53-79`) — and the CLI already
sends a URL (`src/cmd/register_with_orchestrator.go:203-207`).

**Ordering inside a run:** users → api_keys → catalog_managers → hosts →
enrollment. Keys bind to users, hosts carry key credentials, so the dependency
runs one way.

**Strictness:** unknown keys are fatal at both levels — top level and inside an
entry — via `yaml.KnownFields(true)`. `passwrd:` must not be readable as "no
password wanted"; that is a silent security downgrade, not a typo.

## 6. Field policy

Converge means compare and write only if different, so a stable file produces
zero writes and zero `UpdatedAt` churn.

| Resource | Created when | Converges | Never touches |
|---|---|---|---|
| `users` | username absent | name, email, roles, claims (additive), `blocked → false` | `password` once set, `id`, `username` |
| `api_keys` | key absent | — (create-only) | `secret`, `revoked`, the bound user |
| `hosts` | composed URL absent | enabled, tags, description, port, schema, path_prefix | `authentication`, `is_local`, and everything the sync loop owns: `resources`, `state`, `devops_version`, PD fields |
| `catalog_managers` | name absent | url, active, internal, global, required_claims | `password`, `api_key`, `username` |

Three of those are load-bearing rather than polite:

- **User password is create-only.** Root's password is deliberately re-applied
  from config at every boot (`src/startup/seeds/users.go:38-49`). A bootstrapped
  user has no config entry to be the authority, so a UI rotation must survive a
  restart.
- **Hosts never write `resources`, `state`, `devops_version`.** The orchestrator's
  own loop owns those (startup full load at `src/orchestrator/main.go:143-166`,
  then a 30-second monitor). A file writing them fights that loop and loses.
- **Credentials are create-only everywhere.** A re-run cannot rotate a secret and
  will not pretend otherwise. For catalog managers this is not a preference:
  their credentials are encrypted at rest
  (`src/mappers/catalog_managers.go:33-42`), and rewriting one with a wrong value
  makes existing rows undecryptable.

**Host identity is the composed URL, not host+port.** `CreateOrchestratorHost`
de-duplicates on `host.GetHost()` (`src/database/orchestrator.go:195-197`),
which is `schema://host:port/path_prefix`
(`src/data/models/orchestrator_host.go:53-79`) — so `http://x:5090/api` and
`http://x:5090` are two different hosts to this code. The applier resolves the
identity the same way before deciding create-or-converge.

**Converge is read-modify-write on the stored row, never a fresh struct.**
Nothing in the persistence layer enforces the "never touches" column above —
both update methods write everything they are handed. `UpdateOrchestratorHost`
sets `authentication`, `resources`, `state`, `dev_ops_version`, `os_version`,
the PD fields, `enabled_modules` and the cache columns
(`src/database/orchestrator.go:279-299`); `UpdateOrchestratorHostDetails` writes
the same dangerous set minus the PD fields and additionally **delete-then-inserts
the mirrored VM rows** (`src/database/orchestrator_resources.go:53-74`). Handing
either a struct built from the file would wipe a host's credentials with an empty
`Authentication` and delete its VM list.

So the applier reads the row with `GetOrchestratorHost` (the interface's lookup
matches by id **or** `GetHost()`, `src/database/orchestrator.go:83-95`), copies
the file-owned fields onto the row that came back, and passes that whole row to
`UpdateOrchestratorHost` — never to `UpdateOrchestratorHostDetails`, which is
built for the sync loop, not for this. The stored credentials, mirrored state and
VM rows then write back unchanged, and if the file owns nothing new the method's
own `Diff` short-circuits before any write (`src/database/orchestrator.go:275-277`).

`UpdateOrchestratorHost` excludes `VirtualMachines`, `HasWebsocketEvents`,
`CreatedAt`, `ID` and `IsLocal` from its column set by design
(`src/database/orchestrator.go:304-306`) but **replaces the reverse-proxy
relations, clearing them on nil input** (lines 313-335). The read is safe on this
point: `GetOrchestratorHost` delegates to `orchHostUnsafe`
(`src/database/orchestrator.go:177-182`), which attaches the relations before
returning (line 90). A test still has to prove it, because the failure mode —
a bootstrap converge quietly deleting a host's reverse proxy configuration — is
silent and the guarantee is one line of someone else's code away from changing.

**Two warts in the create path, both handled rather than ignored.**
`CreateOrchestratorHost` generates its own id (`src/database/orchestrator.go:191`),
so the file carries no ids, and it forces `Enabled = true` (line 194, same at
`src/orchestrator/register_host.go:25`), so `enabled: false` in the file needs a
follow-up update to survive. Its duplicate-host error interpolates a freshly
generated id rather than the existing one (line 196), which is useless for
diagnosis — hence the explicit lookup before create, never inference from a
failed create.

## 7. Credentials and `${VAR}`

Values are expanded from the process environment at read time; literals are
allowed. The compose stack already carries a gitignored `env_file`, so secrets
stay there and the YAML stays committable — which is the documented form.

**Binding is a security decision, not a nicety.** An api key with a `user:`
carries that account's claims. An api key **without** one is treated as a
service key: `ApiKeyAuthorizationMiddlewareAdapter` skips the claims check
entirely for `UserID == ""` and marks it a microservice
(`src/restapi/apikey_authorization_middleware.go:65-118`). A key with no binding
is therefore valid against every claim-gated route on the node. That is the
existing, intended behaviour — and it means a bootstrap file that mints an
unbound key is minting a master key. The applier must log a WARN naming the key
and the fact that it is unbound, and the docs must say plainly that `user:` is
how you keep a key inside its lane.

Never log a secret value: keys, secrets, passwords, tokens
(`src/config/AGENTS.md`, `shape_security_test.go`). Ids and names are fine.

## 8. State and audit

One append-only table, one row per run that did something. Not the settings
table: settings is operator-facing configuration, and the thing that decides
whether to act should not be the thing an admin bulk-edits while tuning a node.

| Column | Why |
|---|---|
| `id` | generated |
| `hash` | sha256 of the raw bytes — drives "have I applied this?" |
| `phase` | `database`, `hosts`, `enrollment` |
| `source` | `flag` / `env` / `discovered`, plus path |
| `node_id` | orchestrator replicas share a database; without this you cannot tell which replica applied it |
| `applied_at` | when it last acted |
| `result` | `applied` / `partial` / `failed` |
| `summary` | per-section counts: 2 created, 1 updated, 3 unchanged |
| `errors` | failing entries and reasons, so a partial run is diagnosable after the fact |
| `content` | the file as read, before expansion, credential fields `[redacted]`, size-capped |
| `config_file` | which node config was in play |

A phase is **claimed** when a row exists with `(hash, phase, result=applied)`.
Only `applied` claims. A `partial` or `failed` row leaves the hash unclaimed so
the next boot retries — which is what makes a half-applied file self-healing
rather than permanently half-applied.

Rows accumulate only when the file changes or fails: a history of decisions, not
a per-boot counter. An unchanged file logs one INFO line at boot naming itself
and its hash, so a file nobody remembered is visible, and
`prldevops bootstrap --status` prints the rows.

Masked in the stored copy: `users[].password`, `api_keys[].secret`,
`catalog_managers[].password`, `catalog_managers[].api_key`,
`hosts[].authentication`, `enrollment.token`. A test asserts a masked value
cannot survive into the row.

House rules: model in `src/data/models/`, registered in `AllGormModels`
(`src/database/migrate.go`), reached only through `data/interfaces`
(`DatabaseService`) — so two or three new interface methods, their GORM
implementation, and parity coverage.

## 9. Boot integration

```
legacy migration → SeedDefaults() → settings service → bootstrap.Apply()  → orchestrator svc → listener
  main.go:136-149     :153-155         :160-164          new, phase 1          :365          cmd/api.go:85
                                                                            └─ phases 2 and 3 deferred to after the listener
```

Not inside `SeedDefaults()` (`src/startup/seed.go:18-45`): the built-in claims,
roles and root user must exist first, since a seeded user references roles and
claims, and the state store needs the settings service that only comes up at
`src/startup/main.go:160`.

**Gate on the running command.** Boot-time application runs only when
`config.Get().GetRunningCommand() == constants.API_COMMAND`, the same guard the
legacy migration uses at `src/startup/main.go:144`. Several CLI commands call
`startup.Start()` themselves — `init-orchestrator-client` at
`src/cmd/init_orchestrator_client.go:29-30` — and installing an agent must not
also apply a file and enrol a host mid-install.

Phase 1 (database) runs synchronously. Phases 2 and 3 run in a goroutine started
at the end of `Start()`, alongside the snapshot loader pattern at
`src/startup/main.go:418-426`, because both make outbound calls and neither may
stall boot.

## 10. Hosts phase

Hosts are **rows, not API calls**. `POST /api/v1/orchestrator/hosts` cannot
register an offline host: `RegisterHost` probes `GET /v1/config/hardware` with a
10-second timeout and fails the whole registration if it errors
(`src/orchestrator/register_host.go:19-26`,
`src/orchestrator/get_host_hardware_info.go:12-31`). Calling that from boot
would stall ten seconds per unreachable machine — and in the local stack the
host deliberately starts first, so that is the normal case.

The row is enough, because the orchestrator adopts it: `Start()` does
`RefreshConnections` plus a full data load for every host — hardware, VMs,
snapshots, cache, reverse proxy (`src/orchestrator/main.go:143-166`) — and the
background service starts after the applier, so anything phase 1 creates is in
front of that load.

**Pre-flight before create.** For each host the applier probes
`GET /v1/config/hardware` with that entry's own credential. One round trip proves
the host is up, that `schema + host + port + path_prefix` compose to a real
address, and that the credential is accepted — catching a mistyped path prefix
before it becomes a row the sync loop marks unhealthy forever.

**Retry waterfall:** attempt, 2s, 10s, 30s, 60s — five attempts, ~102s worst
case, one host. Each host runs its waterfall **concurrently**, so twenty dead
machines cost the same wall clock as one, and none of it touches boot.

**Failure classes**, because burning 102 seconds on a wrong credential is rude:

| Signal | Class | Action |
|---|---|---|
| connection refused, timeout, 5xx | retryable | run the waterfall |
| `401` | terminal | `credential_rejected` immediately (`src/security/apikey/` returns 401 for unknown key, revoked, expired, wrong secret) |
| `403` | terminal | bound key lacks `LIST_CLAIM`, which is what `/config/hardware` requires (`src/controllers/config.go:63-68`) |

Note the asymmetry worth documenting: an **unbound** key passes the claim check
(§7), so a `403` here specifically means a key that *is* bound and under-
privileged.

On exhaustion the phase records `failed` with per-entry reasons; the hash stays
unclaimed; the next bootstrap re-runs it. Entries that already succeeded cost
nothing on that pass, since converge compares and skips. Three hosts, two up,
one down: `partial` on this boot, `applied` when the last one appears.

There is deliberately **no consecutive-failure cap** that silently stops
retrying a dead machine — a decommissioned host quietly ceasing to be seeded is a
worse surprise than a WARN line per boot. First failure warns; later ones warn
with a count of boots attempted.

After creating or converging anything, one `Refresh()` on
`NewOrchestratorService` — a singleton (`src/orchestrator/main.go:41-55`), so it
is the same instance the loop runs on — which fans `fullRefreshHost` out per host
in goroutines (`src/orchestrator/main.go:277-286`). No new worker.

## 11. Enrollment phase

Host node only, after the listener binds. During seeding the host's own port is
not listening yet (`src/cmd/api.go:41` vs `:85-87`), so registering earlier would
announce an address the orchestrator cannot reach.

Sequence, deliberately the CLI's flow minus its violence:

1. Skip unless the `host` module is on and `enrollment:` is present.
2. Wait for our own `/api/health/probe`, bounded — we are announcing an address.
3. Ensure the host's own api key, named after `host_name` (the CLI convention,
   `src/cmd/register_with_orchestrator.go:148`), created in-process. No restart
   is needed because, unlike the CLI, we are the live process. Secret from
   `${VAR}` or generated; never logged either way.
4. `GET /api/v1/orchestrator/enrollment-token/{token}/validate`.
5. `POST /api/v1/orchestrator/hosts` with `X-Enrollment-Token` and
   `OrchestratorHostRequest{host, description, tags, authentication}`.
   `description` **must equal `host_name`**: the handler compares it against the
   token's bound host name and returns `403` on mismatch
   (`src/controllers/orchestrator.go:845-851`). The credential is the base64 of
   `key:secret`, matching `src/cmd/register_with_orchestrator.go:201`.
6. Record `phase=enrollment`, log the returned `HOST_ID`.

Things this must not do, both of which the CLI does: it must not install
Parallels Desktop (`src/cmd/register_with_orchestrator.go:96-121`) and it must
not `launchctl kickstart` a service (`:166-180`). The seeding path is its own
function sharing only the request shapes, and `resolveSelfBaseURL` moves out of
`cmd/` into the applier package so both paths advertise the same address from one
implementation.

Failures split the same two ways: unreachable orchestrator, timeout, 5xx →
in-process retries then `partial`, retried next boot; token rejected, expired or
used (`401`/`404`) → `failed`, no retries, one WARN per boot saying what to do.
Recovery needs no new mechanism: pasting a fresh token changes the hash, and the
file re-applies.

## 12. Failure policy, in one table

| Situation | Behaviour |
|---|---|
| File unreadable, unparseable, bad `version`, unknown key | Boot stops. A mistyped `host:` must not read as "nothing to do" |
| One entry invalid (missing dependency, bad credential form) | That entry fails, the rest apply, run is `partial`, hash unclaimed |
| Host unreachable after the waterfall | `failed`, retried next bootstrap |
| Credential rejected | `failed` immediately, no waterfall |
| Token rejected | `failed`, no retry, WARN with the fix |
| Settings service inert | bootstrap refuses to run and says why. The audit table is a SQL model, and the service goes inert exactly when there is no SQL handle — legacy JSON mode (`src/startup/main.go:160-164` logs and stays inert). Applying with nowhere to record what was applied half-lands it on every boot |

## 13. CLI

`constants.BOOTSTRAP_COMMAND = "bootstrap"`, `src/cmd/bootstrap.go`, one case in
the switch at `src/cmd/main.go:27-72`. Calls `startup.Init()` for config, never
`Start()`.

| Flag | Behaviour |
|---|---|
| `--file=` | same resolution as boot, so the two paths cannot drift |
| `--dry-run` | parse, expand, validate, compare, print create/update/unchanged per entry; writes and records nothing |
| `--force` | ignore the hash marker; still converges, so safe by construction |
| `--status` | print audit rows |
| `--json` | machine-readable output for CI |

**Live-node guard:** if our own health probe answers on the configured port,
another process owns that database — refuse, and say to stop the service or pass
`--allow-live`. That is the sqlite double-writer problem named before it bites,
instead of solved by `kickstart`ing the daemon.

## 14. House integration

- `constants/`: `BOOTSTRAP_COMMAND`, `BOOTSTRAP_FILE_FLAG`,
  `BOOTSTRAP_FILE_ENV_VAR`, phase and result values
- `config/`: getter for the path, documented in
  `docs/docs/devops/getting-started/configuration.md`, with a test
- `data/models/`: audit model, `AllGormModels`, regenerate
  `database/testdata/schema_snapshot.sql` deliberately
- `data/interfaces/` + `database/`: the new methods, plus parity coverage
- `src/bootstrap/`: parse, expand, validate, plan, apply, record
- No new endpoints → no swagger regeneration

## 15. Tests

- **Parsing** — unknown top-level key, unknown entry field, bad `version`, unset
  `${VAR}`.
- **Masking** — apply a file with literal secrets, then assert no masked value
  appears in the stored `content`, in logs, or in `--status` output.
- **Policy** — one row per §6 rule: password not overwritten, secret not
  overwritten, host `resources`/`state` untouched, `enabled: false` surviving the
  forced `Enabled = true`.
- **Converge leaves the sync-owned columns alone** — seed a host row with a
  credential, mirrored resources, a non-trivial `state` and reverse-proxy
  relations, run a converge that changes only `description`, and assert all four
  survived. This is the test that keeps §6's read-modify-write rule honest;
  without it a future refactor to a fresh struct silently wipes host credentials.
- **Marker** — `applied` claims the hash and the second pass no-ops; `partial`
  does not; `--force` bypasses.
- **Waterfall** — `httptest` for 200, 401, 403, 5xx, refused. The sleep must be an
  injected `func(time.Duration)` so the schedule is tested in milliseconds
  instead of 102 seconds per case.
- **Enrollment** — validate call, register body carries base64 `key:secret` and
  `description == host_name`, used token is terminal not retryable.
- **Parity and drift** — new methods through `database/parity`,
  `shape_security_test.go` green.
- **Boot order** — bootstrap runs after `SeedDefaults` and before the orchestrator
  service, and only under the `api` command.

## 16. Payoff for the local testing stack

This is the stage 2 parked in
`.ai-agents/features/local-testing-stack/tasks/02-bootstrap-automation.md`:
`orchestrator.bootstrap.yaml` registers the catalog node as a catalog manager,
`catalog.bootstrap.yaml` mints the push and pull keys, `host.bootstrap.yaml`
enrols the mac. Secrets come from the gitignored `developer/config/keys/dev.keys`
that already exists, referenced as `${VAR}` — which is exactly why literals are
tolerated and `${VAR}` is the documented form. Acceptance steps 5-7 stop being
hand-minted `curl` calls.

## 17. Risks and unverified

| Risk | Note |
|---|---|
| Unbound key = master key | Existing middleware behaviour (§7), not introduced here — but this feature makes it easy to mint one by accident, hence the WARN |
| Duplicate hosts across replicas | De-duplication is a check-then-create (`src/database/orchestrator.go:195-197`), not a unique constraint; two replicas applying the same file simultaneously could both create. Same exposure the CLI has today |
| Enrollment token single use | The handler marks it used before registering (`src/controllers/orchestrator.go:852-855`); a crash between validate and register consumes the token and the next boot fails terminal rather than retrying |
| Waterfall during a rolling restart | Goroutine dies with the process; state is per-run so nothing is lost, but a host may be probed again sooner than the schedule suggests |
| `content` column growth | Size-capped; a file large enough to matter is being used as configuration, which §2 forbids |
| `/config/hardware` as the probe | Assumes the host agent keeps that route and its `LIST_CLAIM`; if it changes, the probe changes with it — same assumption `RegisterHost` already makes |
| Reverse-proxy relations on converge | `UpdateOrchestratorHost` clears them on nil input (`src/database/orchestrator.go:313-335`). The read attaches them today (`:177-182` → `:90`) — that is one line of someone else's code between a converge and a wiped config, so §15's survival test is what holds the guarantee, not the reading |
| Catalog manager identity is a name, the interface keys on id | `GetCatalogManager(id)` only (`src/data/interfaces/catalog_managers.go:11-16`), so name-matching means listing via `GetCatalogManagers()` and comparing. Fine at realistic scale; it is not an indexed lookup |
| Api key updates exist but are unused | `UpdateKey` and `RevokeKey` are on the interface (`src/data/interfaces/api_keys.go:17-18`). Create-only is a policy choice, not a missing capability — which is what makes it reversible if that turns out to be wrong |

## 18. Code references

| Fact | Where |
|---|---|
| Boot order, seeds, settings, orchestrator svc | `src/startup/main.go:136-165`, `:365`, `:418-426` |
| Seed sequence | `src/startup/seed.go:18-45` |
| Root password re-applied at boot | `src/startup/seeds/users.go:38-49` |
| Config file resolution and extensions | `src/config/main.go:43-51`, `:63-85` |
| Key precedence | `src/config/main.go:297-325` |
| Config file sections today | `src/config/models.go:8-11` |
| Host identity composition | `src/data/models/orchestrator_host.go:53-79` |
| Host credential + `Diff` | `src/data/models/orchestrator_host_authentication.go:3-9` |
| Catalog manager fields | `src/data/models/catalog_manager.go:3-18` |
| Create host: forced enabled, dedupe, generated id | `src/database/orchestrator.go:184-206` |
| Host lookup by id **or** composed URL | `src/database/orchestrator.go:83-95`, interface at `src/data/interfaces/orchestrator.go:14` |
| Both host update methods write credentials, state and resources | `src/database/orchestrator.go:279-299`, `src/database/orchestrator_resources.go:53-74` |
| Reverse-proxy relations replaced, cleared on nil input | `src/database/orchestrator.go:313-335` |
| RegisterHost probe and event | `src/orchestrator/register_host.go:19-26`, `:71-76` |
| Hardware probe | `src/orchestrator/get_host_hardware_info.go:12-31` |
| Orchestrator singleton, startup load, `Refresh` | `src/orchestrator/main.go:41-55`, `:143-166`, `:277-286` |
| Register endpoint and token handling | `src/controllers/orchestrator.go:50-56`, `:810-873` |
| Hardware route claim | `src/controllers/config.go:63-68` |
| Unbound api key skips claims | `src/restapi/apikey_authorization_middleware.go:65-118` |
| Api key format and 401s | `src/security/apikey/` `ValidateApiKey` |
| Command dispatch | `src/cmd/main.go:27-72`, `src/constants/main.go:165-183` |
| CLI that boots the service itself | `src/cmd/init_orchestrator_client.go:29-30` |
| Enrolment CLI to mirror (not reuse) | `src/cmd/register_with_orchestrator.go:96-121`, `:139-216` |
