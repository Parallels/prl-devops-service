# Local Testing Stack — catalog + orchestrator + Postgres in Compose

- **Date:** 2026-11-27
- **Status:** approved design, awaiting implementation plan
- **Stage:** 1 of 2 (bootstrap automation deferred to stage 2)

## 1. Problem

Testing anything that spans nodes — placement reservations especially, where the
whole feature is about two concurrent creates agreeing on the same host's
capacity — currently needs infrastructure that is not on a laptop. The catalog
side wants object storage somebody owns; the orchestrator side wants hosts to
choose between. Both are outside `make test`, so a change to placement or to a
catalog pull path is first really exercised by whoever deploys it.

`developer/docker-compose.dev.yml` already gives a developer Postgres on 5436,
but that is the extent of it: it deliberately runs no part of this service. The
local-storage catalog feature (`CATALOG_LOCAL_HTTP_ENABLED`) closes most of the
remaining gap — a node can now serve machine packs from one directory over the
same HTTP routes a bucket would — but nothing brings up two nodes pointed at
each other, and nothing gives a developer fixed addresses to write tests
against.

## 2. Goal

One command brings up a catalog node and an orchestrator node, backed by one
Postgres, configured from a committed config folder, storing everything mutable
in a committed data folder, on fixed ports that a test can hard-code. A macOS
developer then adds a real Parallels Desktop host to that orchestrator with two
more commands, and has a system that exercises placement, host registration and
the catalog pull path end to end.

## 3. Scope

**In this stage**

- `developer/docker-compose.dev.yml` becomes the full local stack: `postgres`,
  `catalog`, `orchestrator`.
- `developer/Dockerfile.dev` — thin image that bakes a locally cross-compiled
  binary.
- `developer/config/` — one config file per node, in the service's own format,
  plus the Postgres init script.
- `developer/data/` — committed directory tree, contents ignored.
- Makefile targets for building, running, tailing, and resetting the stack, and
  for building, running and registering the macOS host.
- A docs page for the workflow, plus a `CHANGELOG.md` entry.

**Out of this stage (stage 2)**

- Automating the wiring: minting API keys, registering the catalog node with the
  orchestrator as a catalog manager, minting host enrollment tokens.
- Seeding a sample pack so a pull works out of the box.
- Placement-specific fixtures (fake hosts, deterministic capacity) and CI
  integration.

Stage 1 leaves the three wiring steps above to documented `curl` calls, and the
docs page says so plainly rather than implying a fully wired system.

## 4. Topology

| Node | Modules | Container port | Published on 127.0.0.1 | Configured by |
|---|---|---|---|---|
| `devops-postgres` | — | 5432 | `5436` | compose `environment:` (no config file exists) |
| `devops-catalog` | `api,cors,catalog` | 5080 | `5080` | `config/catalog.yaml` |
| `devops-orchestrator` | `api,cors,orchestrator,catalog_manager` | 5081 | `5081` | `config/orchestrator.yaml` |
| mac host agent | `api,cors,host,cache` | 5090 | native, not published | `config/host.yaml` |

Publishing to `127.0.0.1` and not `0.0.0.0` is deliberate: a lab stack should
not answer the LAN.

**Why the catalog node has no `catalog_manager`.** A pure catalog node has that
module suppressed by the module resolver
(`src/config/modules.go:148-175`), and the local-storage artifact routes need
only `catalog` plus a usable `CATALOG_LOCAL_PATH`
(`src/controllers/catalog_local_http.go:35-50`, `src/controllers/main.go:26-42`).
The catalog node serves bytes and its own manifest rows; the orchestrator node
is the one that indexes remote catalogs. Adding `catalog_manager` to the
catalog container's `ENABLED_MODULES` would be silently stripped.

**Why the host has no `reverse_proxy`.** Nothing in stage 1 consumes a proxy —
no other node pulls its cache — and the module binds ports of its own. It is one
word to add to `config/host.yaml` when someone needs it.

**One Postgres, two databases.** `POSTGRES_USER=devops` with `devops_catalog`
and `devops_orchestrator` created by an init script, and one `DB_DSN` per node.
Two independent GORM `AutoMigrate` runs against one schema is a real hazard for
the tests this stack exists to run, and separate databases make it impossible
for the nodes to trample each other. Containers reach Postgres by service name
(`postgres:5432`), not through the published port.

Schema itself needs no management: `DB_AUTO_MIGRATE` defaults to true
(`src/config/database.go:84-108`), so both nodes migrate from `AllGormModels()`
on boot.

## 5. Repository layout

```text
developer/
  docker-compose.dev.yml          # postgres + catalog + orchestrator (supersedes the old 3rd-party-only file)
  Dockerfile.dev                  # alpine runtime + COPY of the locally built linux binary
  config/
    catalog.yaml                  # environment: map — catalog node
    orchestrator.yaml             # environment: map — orchestrator node
    host.yaml                     # environment: map — macOS agent
    postgres-initdb/
      01-databases.sql            # creates devops_catalog and devops_orchestrator
    keys/                         # generated, gitignored, mode 0600
      dev.keys                    # JWT_HMACS_SECRET + ENCRYPTION_PRIVATE_KEY
  data/                           # generated state; nothing inside it is committed
    .gitignore                    # '*' — the mount folders are created by the Makefile
```

Nothing but the ignore file is committed inside `developer/data/`. The two mount
directories are created by `make dev-local-dirs` rather than kept in git with
placeholder files, because a placeholder file inside the Postgres mount is
`PGDATA` content as far as the image's entrypoint is concerned: with
`PGDATA` non-empty the Postgres entrypoint refuses to initialise the cluster
(`Data directory /var/lib/postgresql/data is not empty!`) and the database never
comes up. A convention whose empty file costs the stack its first boot is not
worth two `mkdir`s.

```gitignore
*
!/.gitignore
```

`developer/data/` holds compose-owned state only. The macOS host keeps its
catalog cache and its own database under `$HOME/.prl-devops-dev/`, passed as
absolute paths by `dev-host-run`, so `make dev-local-reset` can never delete a
developer's VMs or a multi-gigabyte cache.

### Gitignore interactions that will bite

Three existing patterns in `.gitignore` fight this layout, and each needs an
explicit decision rather than a surprise:

| Pattern | Effect | Countermeasure |
|---|---|---|
| `**/*.local.*` | `docker-compose.local.yml` would never be committable | Do not use a `.local.` name; the stack lives in `developer/docker-compose.dev.yml` |
| `*.sql` | the initdb script would be untracked, so a fresh clone boots with no databases | `!developer/config/postgres-initdb/*.sql` in `.gitignore` |
| `*.key`, `.env*` | neither matches `developer/config/keys/dev.keys`, so the generated key file would be committable | explicit `developer/config/keys/` entry in `.gitignore` |

The existing `/out/*` and `prldevops` entries already keep build artifacts out,
and `out/` is absent from `.dockerignore`, so `COPY out/binaries/...` in
`Dockerfile.dev` resolves.

## 6. Node configuration

Each node is booted with its config file named explicitly, so a container's
process line says which file it read:

```yaml
command: ["api", "--config=/etc/devops/catalog.yaml"]
```

The loader (`src/config/main.go:63-81`, `120-177`) reads exactly one file, and
`.local.yaml` *shadows* rather than merges — so there is no base-plus-override
convention here, just one readable file per node.

**Precedence rule.** `Config.GetKey` resolves `config file < CLI flag < env var
< database settings override` (`src/config/main.go:297-325`). An environment
variable therefore silently beats anything a developer edits in `config/`. The
rule that keeps that honest: **every key lives in exactly one file.** The
compose file carries no `environment:` block for the app nodes at all; Postgres
is the only exception, because it has no config file to read. Key material
arrives through `env_file` and appears in no YAML. Values a developer wants to
change for one experiment belong in the settings layer, which outranks all of
them — that is the mechanism the running node offers, and it keeps the repo
clean of drive-by edits.

`developer/config/catalog.yaml`:

```yaml
# Local testing stack — catalog node. Local-development values only; never
# reuse these outside this folder.
#
# Booted by developer/docker-compose.dev.yml as:
#   prldevops api --config=/etc/devops/catalog.yaml
#
# CATALOG_LOCAL_PATH must match the container mount in that compose file.
environment:
  ENABLED_MODULES: "api,cors,catalog"
  API_PORT: "5080"
  API_PREFIX: "/api"
  LOG_LEVEL: "info"
  TLS_ENABLED: "false"

  DB_TYPE: "postgres"
  DB_DSN: "postgres://devops:devops@postgres:5432/devops_catalog?sslmode=disable"

  CATALOG_LOCAL_HTTP_ENABLED: "true"
  CATALOG_LOCAL_PATH: "/var/lib/devops/catalog-machines"
  CATALOG_LOCAL_MAX_UPLOAD_MB: "51200"

  ROOT_PASSWORD: "Dev0ps-Loca1-Dev0ps"
```

`developer/config/orchestrator.yaml` mirrors it, differing only in:

```yaml
environment:
  ENABLED_MODULES: "api,cors,orchestrator,catalog_manager"
  API_PORT: "5081"
  API_PREFIX: "/api"
  LOG_LEVEL: "info"
  TLS_ENABLED: "false"

  DB_TYPE: "postgres"
  DB_DSN: "postgres://devops:devops@postgres:5432/devops_orchestrator?sslmode=disable"

  ORCHESTRATOR_NODE_ID: "orchestrator-local"

  ROOT_PASSWORD: "Dev0ps-Loca1-Dev0ps"
```

`ORCHESTRATOR_NODE_ID` is pinned (`src/constants/placement.go:19-22`) so
reservations keep the identity of the replica that took them across a restart
instead of stranding capacity under a hostname-derived id.

`ROOT_PASSWORD` is a committed dev-only string for the same reason
`POSTGRES_PASSWORD: devops` already is in the current file, and it is safe to
commit here specifically because the seed re-applies it at boot when it differs
(`src/startup/seeds/users.go:39-49`) — a developer who resets a password can put
it back by restarting the node.

### Two keys that must not rotate

Both are generated once into `config/keys/dev.keys` and supplied by `env_file`:

- `JWT_HMACS_SECRET` — when unset the node mints a fresh random secret on every
  boot (`src/security/jwt/main.go:264-272`), which logs everyone out on every
  `make dev-local-up` and makes any token-carrying test unreproducible.
- `ENCRYPTION_PRIVATE_KEY` — the orchestrator encrypts catalog-manager
  credentials with it (`src/mappers/catalog_managers.go:33-42`, `93-96`). A
  rotating key silently turns yesterday's registered catalog into undecryptable
  bytes; leaving it unset only warns
  (`src/cmd/api.go:48-50`) and stores those credentials in the clear.

`make dev-local-keys` writes that file, is a no-op when it already exists, and
creates it with mode `0600`. Both values come from `openssl` alone —
`openssl rand -base64 32` for the HMAC secret, and `openssl genrsa 2048` piped
through `base64` for the private key, since the getter base64-decodes the value
and then parses a PKCS#1 PEM (`src/config/main.go:247-258`) and `genrsa` emits
exactly that. Depending only on `openssl` means the target has no prerequisite on
a freshly built binary, so `make dev-local-up` cannot fail before it has
compiled anything. Both nodes read the same file; nothing exchanges tokens
between the nodes, so sharing the values costs nothing and keeps the file count
at one.

## 7. Postgres bootstrap

`developer/config/postgres-initdb/01-databases.sql`:

```sql
CREATE DATABASE devops_catalog OWNER devops;
CREATE DATABASE devops_orchestrator OWNER devops;
```

Mounted at `/docker-entrypoint-initdb.d`, read-only. Two facts a developer must
be told once, in the docs page:

- The image runs init scripts only when the data directory is empty. Editing
  this file after the first boot changes nothing until `make dev-local-reset`.
- One role, two databases. The Postgres setup page
  (`docs/docs/devops/getting-started/postgresql.md`) recommends per-node roles
  for real deployments; a lab stack trades that for one credential to remember,
  and the page says so rather than pretending to demonstrate production
  practice.

## 8. Image build

`developer/Dockerfile.dev` keeps the release image's runtime package list — the
healthcheck needs `curl`, and a dev image that behaves differently from the
shipped one tests the wrong thing — and replaces the Go build stage with a copy
of a locally compiled binary:

```dockerfile
FROM alpine:latest
RUN apk update && apk upgrade && \
    apk add curl coreutils bash musl-utils ca-certificates
# The Makefile passes --build-arg so the image never hard-codes an architecture.
ARG BINARY=prl-devops-service-linux-arm64
COPY out/binaries/${BINARY} /go/bin/prl-devops-service
EXPOSE 5080 5081
ENTRYPOINT ["/go/bin/prl-devops-service"]
```

The build context is the repository root, matching the release Dockerfile.

`dev-local-build` compiles with the same flags as `make build-alpine`
(`CGO_ENABLED=0`, `strip`, version `ldflags`) for `GOOS=linux` and a `GOARCH`
derived from `uname -m` (`arm64 → arm64`, `x86_64 → amd64`). Hard-coding amd64
would put an Apple Silicon developer under emulation for the rest of the day.
The target is `.PHONY` — always recompiles — and prints the git short SHA it
baked in, because a silently stale `out/binaries` is the fastest way to spend an
hour debugging a bug that was already fixed.

## 9. Compose file

```yaml
name: devops-local
services:
  postgres:
    image: postgres:17-alpine
    container_name: devops-postgres
    restart: unless-stopped
    ports:
      - "127.0.0.1:5436:5432"
    environment:
      POSTGRES_DB: devops
      POSTGRES_USER: devops
      POSTGRES_PASSWORD: devops
    volumes:
      - ./data/postgres:/var/lib/postgresql/data:delegated
      - ./config/postgres-initdb:/docker-entrypoint-initdb.d:ro
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U devops -d devops_catalog"]
      interval: 5s
      timeout: 3s
      retries: 20
      start_period: 30s

  catalog:
    image: prl-devops-service:local
    container_name: devops-catalog
    command: ["api", "--config=/etc/devops/catalog.yaml"]
    ports:
      - "127.0.0.1:5080:5080"
    volumes:
      - ./config:/etc/devops:ro
      - ./data/catalog-machines:/var/lib/devops/catalog-machines
    env_file:
      - ./config/keys/dev.keys
    depends_on:
      postgres:
        condition: service_healthy
    healthcheck:
      test: ["CMD", "curl", "-fsS", "http://127.0.0.1:5080/api/health/probe"]
      interval: 5s
      timeout: 3s
      retries: 24
      start_period: 10s

  orchestrator:
    image: prl-devops-service:local
    container_name: devops-orchestrator
    command: ["api", "--config=/etc/devops/orchestrator.yaml"]
    ports:
      - "127.0.0.1:5081:5081"
    volumes:
      - ./config:/etc/devops:ro
    env_file:
      - ./config/keys/dev.keys
    depends_on:
      postgres:
        condition: service_healthy
    healthcheck:
      test: ["CMD", "curl", "-fsS", "http://127.0.0.1:5081/api/health/probe"]
      interval: 5s
      timeout: 3s
      retries: 24
      start_period: 10s
```

Notes on choices a reviewer should be able to challenge:

- `command: ["api", "--config=..."]` is explicit about the subcommand. A leading
  flag alone still boots the API (`helper.GetCommandAt` returns `""` for a flag,
  and `cmd.Process` falls through to `processApi`), but an explicit `api` makes
  the process line self-describing.
- Health probes hit `/api/health/probe` (`src/restapi/health_controller.go:22`,
  `src/restapi/http_listener.go:229-232`), which needs no credential. Inventing a
  probe endpoint for containers would be dead code the moment the stack changes.
- `depends_on: service_healthy` plus `start_period` on Postgres keeps a node from
  starting while the database is still in `initdb` — the usual first-morning
  mystery — and is the safety net for anyone running `docker compose` directly.
  Through `make` it was not enough on its own: the dependents failed with
  `dependency failed to start: container postgres is unhealthy` and only started on
  a second run, so the target brings Postgres up alone, waits on its health with a
  bounded loop that dumps logs on failure, and only then starts the nodes.
- `restart: unless-stopped` on Postgres only. An application node that crashes
  should stay visible rather than loop.
- `:delegated` on the bind mount tells Docker Desktop not to sync host-side
  writes aggressively; see the risk table.

## 10. Makefile targets

`DEV_SERVICES_COMPOSE ?= developer/docker-compose.dev.yml` stays as it is, so
the existing `dev-services-up` / `dev-services-down` keep working and become
aliases of the new family.

| Target | Behavior |
|---|---|
| `dev-local-keys` | Generate `config/keys/dev.keys` (HMAC secret + base64 RSA PEM) with mode `0600`; no-op if present |
| `dev-local-build` | Cross-compile linux binary into `out/binaries/`, then `docker build -f developer/Dockerfile.dev -t prl-devops-service:local .`; prints the baked git SHA |
| `dev-local-dirs` | `mkdir -p` the two mount directories — created, not committed, so nothing of ours sits inside `PGDATA` |
| `dev-local-up` | `dev-local-dirs` → `dev-local-keys` → `dev-local-build` → `up -d postgres` → explicit wait on its health → `up -d --wait` |
| `dev-local-down` | `docker compose down`, data preserved |
| `dev-local-logs` | `docker compose logs -f catalog orchestrator` |
| `dev-local-ps` | `docker compose ps` |
| `dev-local-verify` | Assert 3 services healthy and both `/api/health/probe` endpoints answer; exit non-zero otherwise |
| `dev-local-reset` | `down`, then empty `developer/data/**` keeping the tracked `.gitignore`, then `dev-local-dirs` to put the mount directories back |
| `dev-services-up` / `dev-services-down` | Existing aliases, retargeted at this stack |
| `dev-host-build` | Build the darwin binary (`make build`) into `out/binaries/prldevops` |
| `dev-host-run` | Run it with `--config=<abs>/developer/config/host.yaml` plus absolute host state paths (below) |
| `dev-host-register` | `prldevops register-with-orchestrator --orchestrator-url=http://127.0.0.1:5081 --host-name=$(HOST_NAME) --orchestrator-token=$(TOKEN)` |

`dev-local-reset` uses a scoped find rather than `rm -rf` on a computed path, so
the command cannot escape the folder:

```make
find developer/data -mindepth 1 -depth -not -name '.gitignore' -delete
$(MAKE) --no-print-directory dev-local-dirs
```

Only the ignore file is excluded, deliberately: it is tracked, it is the thing
that keeps Postgres's thousand files out of `git status`, and a reset that
deleted it would leave a developer's next commit carrying database internals. The
mount directories do not survive the sweep — `find -delete` walks depth-first and
takes empty directories with it — which is why the reset re-runs `dev-local-dirs`
instead of assuming the tree is still there.

`dev-host-register` deliberately does not mint the enrollment token: that needs a
root login and `POST /api/v1/orchestrator/enrollment-token`, which is stage 2
work. The target prints the exact `curl` to obtain one when `TOKEN` is empty.

## 11. macOS host

Parallels Desktop is the product, so the host cannot be containerised; it runs
natively on the mac and is the thing under test rather than test scaffolding.

`developer/config/host.yaml`:

```yaml
environment:
  ENABLED_MODULES: "api,cors,host,cache"
  API_PORT: "5090"
  API_PREFIX: "/api"
  LOG_LEVEL: "info"
  TLS_ENABLED: "false"
  DB_TYPE: "sqlite"
```

`dev-host-run` supplies the mutable paths as environment variables with absolute
values, because the config file cannot expand `~` and a committed file cannot
contain a developer's home directory: `DB_PATH`, `CATALOG_CACHE_FOLDER` and
`DATABASE_FOLDER` under `$HOME/.prl-devops-dev/`. Those keys therefore live in
exactly one place each — the make target — while every tunable lives in
`host.yaml`.

Registration is one-way and explicit: `make dev-host-build`, `make dev-host-run`,
then `make dev-host-register TOKEN=... HOST_NAME=mac-lab-1`. On success the host
appears in the orchestrator's host list, which is the point from which placement
is testable: `PLACEMENT_RESERVATION_ENABLED` defaults to true
(`src/constants/placement.go:32-39`), and the three placement knobs
(`PLACEMENT_RESERVATION_ENABLED`, `PLACEMENT_RESERVATION_TTL_MINUTES`,
`PLACEMENT_RECONCILE_INTERVAL_SECONDS`) are documented in the docs page with the
settings API as the recommended way to change them for a single experiment — the
database override layer outranks the config file, so a test can shorten the
sweeper cadence without editing a tracked file. The committed TTL stays at the
120-minute production default, because a real clone plus sysprep off a remote
catalog legitimately runs for the better part of an hour and a short lease would
hand capacity away mid-create.

## 12. Verification

No Go source changes. `make build` and `make test` gate the change by not being
broken by it.

Acceptance ladder, in the order a developer walks it:

| # | Check | Proof |
|---|---|---|
| 1 | `make dev-local-up` | `make dev-local-ps` shows `postgres`, `catalog`, `orchestrator` all `healthy` |
| 2 | Nodes answering | `curl -fsS http://127.0.0.1:5080/api/health/probe` and `:5081` return `{"status":"OK"}` |
| 3 | Database split real | `docker exec devops-postgres psql -U devops -l` lists `devops_catalog` and `devops_orchestrator`, each with its own migrated tables |
| 4 | Artifact routes registered | catalog boot log contains `Registering version v1 local catalog handlers serving /var/lib/devops/catalog-machines` |
| 5 | Push lands on disk | `PUT /api/v1/catalog/local/<id>/<version>/<arch>/pack` with a push-claim key writes the pack and its `.meta` sidecar under `developer/data/catalog-machines/<id>/` |
| 6 | Pull over HTTP | `HEAD` then `GET` the same route with a pull-claim key; `X-Package-Checksum` matches the sidecar |
| 7 | Mac host joins | `dev-host-build` → `dev-host-run` → `dev-host-register`, then the host is listed by the orchestrator |

Steps 5 and 6 need an API key bound to an account holding the push and pull
manifest claims; step 7 needs an enrollment token. All three are minted by hand
with documented `curl` in stage 1, and are what stage 2 automates.

`make dev-local-verify` automates steps 1 to 4 only — container health and the
two probes, no credentials and no fixtures. It is the check that catches a
drifted port before a developer loses a morning, and it costs nothing to run.

## 13. Documentation

- New page `docs/docs/devops/getting-started/local-testing-stack.md`, wrapped to
  80 columns for `.markdownlint.json`, covering: the port table, the folder
  layout, one-command bring-up, the two manual wiring steps with their exact
  `curl`, host registration, and the placement knobs.
- A `Getting Started` entry in `docs/_data/docs_devops_menu.yml`.
- A `CHANGELOG.md` entry.

## 14. Risks

| Risk | Mitigation |
|---|---|
| Bind-mounted `PGDATA` is slow on Docker Desktop macOS, and uid mismatch can break initdb | `:delegated`; `make dev-local-reset` for a clean re-init; a named-volume fallback that is a one-line change, documented on the page |
| A stray `environment:` entry in compose silently outranks the config file | The app services have no `environment:` block at all; the rule is stated in the compose header comment as well as the docs |
| Stale `out/binaries` means testing code that was already changed | `dev-local-build` is `.PHONY`, always compiles, prints the git SHA it baked in |
| Adding `host` to a container's modules does nothing | Non-darwin module stripping (`src/config/modules.go:98-120`) is called out in the docs page, adjacent to the host targets |
| `CATALOG_LOCAL_PATH` drifts from the mount, or is relative, and the routes silently do not register | Cross-referencing comment above both the YAML key and the mount; step 4 of the acceptance ladder makes the failure visible in the boot log |
| Unpinned ports collide with a developer's other tools | Fixed published ports, `127.0.0.1` only, in one table in both the compose header and the docs page |
| `git add -A` commits generated key material | `developer/config/keys/` ignored explicitly; `dev-local-keys` creates it `0600` |

## 15. Stage 2

Recorded so it is not re-argued: a `dev-local-bootstrap` target that logs in with
the committed root password, mints API keys with the push/pull claims, registers
the catalog node as a catalog manager on the orchestrator, and prints a fresh
enrollment token — idempotent, so a test can call it and get a known starting
state. Optionally followed by a seeded sample pack so step 6 of the ladder works
without hand-built bytes, and placement fixtures (several synthetic hosts with
fixed capacity) so over-commit can be tested without a mac in the loop.

## 16. Code references

| Fact | Location |
|---|---|
| Key precedence: file < flag < env < DB override | `src/config/main.go:297-325` |
| Single config file; `.local.yaml` shadows | `src/config/main.go:43-81`, `120-177` |
| `--config` flag name | `src/constants/main.go:195` |
| Module resolution and darwin stripping | `src/config/modules.go:44-120`, `148-175` |
| Local catalog artifact routes and their gate | `src/controllers/main.go:26-42`, `src/controllers/catalog_local_http.go:35-50` |
| Local catalog keys and absolute-path rule | `src/constants/catalog_local_http.go:12-33`, `src/config/catalog_local_http.go:19-56` |
| `DB_AUTO_MIGRATE` defaults true | `src/config/database.go:84-108` |
| Random JWT secret when unset | `src/security/jwt/main.go:264-272` |
| Catalog-manager credential encryption | `src/mappers/catalog_managers.go:33-42`, `93-96`; `src/cmd/api.go:48-50` |
| Root password re-applied at boot | `src/startup/seeds/users.go:39-49` |
| Placement knobs and node id | `src/constants/placement.go:9-64` |
| Health probe route | `src/restapi/health_controller.go:22`, `src/restapi/http_listener.go:229-232` |
| Host registration CLI | `src/cmd/register_with_orchestrator.go:36-88` |
