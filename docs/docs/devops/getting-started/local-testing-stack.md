---
layout: page
title: Getting Started
subtitle: Local testing stack
menubar: docs_devops_menu
show_sidebar: false
toc: true
---

# Local testing stack

Some features only exist across node boundaries. Placement reservations exist
to stop two concurrent creates agreeing on the same host's free capacity; the
catalog pull path only means something when the bytes come from somewhere else.
Neither can be exercised by `make test`, and until now neither could be
exercised on a laptop: the catalog wanted object storage somebody owned, and
the orchestrator wanted hosts to choose between.

This stack brings up the two node types that need each other, against one
Postgres, on fixed ports, so you can point a test at them.

It is not a production topology and it is not a deployment tutorial. For that,
see [Docker Container]({{ site.url }}{{ site.baseurl }}/docs/devops/getting-started/docker/)
and [Kubernetes]({{ site.url }}{{ site.baseurl }}/docs/devops/getting-started/kubernetes/).

## What runs

| Node | Modules | Address | Configured by |
|---|---|---|---|
| `devops-postgres` | — | `127.0.0.1:5436` | compose `environment:` |
| `devops-catalog` | `api,cors,catalog` | `http://127.0.0.1:5080/api` | `developer/config/catalog.yaml` |
| `devops-orchestrator` | `api,cors,orchestrator,catalog_manager` | `http://127.0.0.1:5081/api` | `developer/config/orchestrator.yaml` |
| host agent (macOS) | `api,cors,host,cache` | `http://127.0.0.1:5090/api` | `developer/config/host.yaml` |

Ports are fixed and published to `127.0.0.1` only — this stack must not answer
the LAN. Write them into tests; they do not move.

The host agent is not a container. Parallels Desktop is the product under test
there, so it runs natively on the mac and joins the orchestrator like any other
host. That is the point: the host you test against is the host you ship to.

## Bring it up

```bash
make dev-local-up
make dev-local-verify
```

The first generates the stack's key material if missing, cross-compiles the
binary for your own architecture, builds the image, brings Postgres up and waits
for it to report healthy before starting the two nodes. That gate is not
decoration: on a first boot the database spends its startup in `initdb` and the
init scripts, and a node started against a database still doing that fails its
dependency check and never comes up. The second asserts the three containers are
healthy and both unauthenticated health probes answer.

Everything mutable lives in `developer/data/`: the Postgres data directory and
the catalog directory that serves machine packs. Only the ignore file inside it
is tracked; the two directories are created by `make dev-local-dirs`. Nothing of
ours may sit inside `developer/data/postgres` — that path is `PGDATA`, and a
stray file in there, even an empty placeholder, makes Postgres refuse to
initialise its cluster.

## One key, one place

Each node reads exactly one config file, named on its command line. The compose
file carries no `environment:` block for the app services at all.

That is not an aesthetic choice. Resolution order in
`src/config/main.go` (`GetKey`) is config file, then CLI flag, then environment
variable, then the settings database. A variable set in compose therefore beats
the config file silently, and the config folder stops being the answer to "how
is this node configured". Postgres is the one exception: it has no config file.

Overrides for a single experiment belong one level up, in the settings service.
It outranks every file, and it does not dirty your working tree.

Two values arrive as environment variables by exception, from the gitignored
`developer/config/keys/dev.keys`: `JWT_HMACS_SECRET` and
`ENCRYPTION_PRIVATE_KEY`. Both must be stable across restarts. Without a fixed
JWT secret every restart mints a new one and logs everyone out; without a fixed
encryption key the catalog-manager credentials already stored in the
orchestrator database stop being decryptable.

## Using the catalog node

Serving packs over HTTP is switched on in `catalog.yaml`, so the node answers
the same routes a bucket would, and a host cannot tell the difference:

| Method | Path | Claim |
|---|---|---|
| `GET`, `HEAD` | `/api/v1/catalog/local/{catalog_id}/{version}/{architecture}/pack` | `PULL_CATALOG_MANIFEST` |
| `GET`, `HEAD` | `/api/v1/catalog/local/{catalog_id}/{version}/{architecture}/metadata` | `PULL_CATALOG_MANIFEST` |
| `PUT` | `/api/v1/catalog/local/{catalog_id}/{version}/{architecture}/pack` | `PUSH_CATALOG_MANIFEST` |
| `PUT` | `/api/v1/catalog/local/{catalog_id}/{version}/{architecture}/metadata` | `PUSH_CATALOG_MANIFEST` |

Packs land under `developer/data/catalog-machines/<catalog_id>/` next to a
`.meta` sidecar, which is where the published checksum comes from.

Automating this wiring is stage 2. For now, three calls:

```bash
# 1. A bearer token for the catalog node.
TOKEN=$(curl -fsS -X POST http://127.0.0.1:5080/api/v1/auth/token \
  -H 'Content-Type: application/json' \
  -d '{"username":"root","password":"Dev0ps-Loca1-Dev0ps"}' \
  | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')

# 2. An API key. Created without user_id it binds to the root account, which
#    holds every claim, and the response carries `encoded` for X-Api-Key.
curl -fsS -X POST http://127.0.0.1:5080/api/v1/auth/api_keys \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"local-test","key":"local-test","secret":"change-me"}'

# 3. Push a pack, then read it back.
curl -fsS -X PUT \
  http://127.0.0.1:5080/api/v1/catalog/local/ubuntu-2204/22.04.1/amd64/pack \
  -H "X-Api-Key: <name:secret>" --data-binary @ubuntu-2204.pdpack
```

A key bound to no account gets `403`, and a key whose account lacks the claim
gets `401` naming it — those two are different problems, so read the status.

To point a host at it from another node, the connection string picks the
transport by which half you fill in:

```text
# the catalog node serving its own directory
provider=local-storage;catalog_path=/var/lib/devops/catalog-machines
# a different node, over HTTP
provider=local-storage;host=<key>:<secret>@127.0.0.1:5080
```

Use the address of the machine doing the connecting. The mac host reaches the
catalog over the published loopback port, so `127.0.0.1:5080` is right there;
from inside the compose network `127.0.0.1` is the connecting container itself,
and the catalog is `catalog:5080`. A catalog-manager registration that points
the orchestrator at `127.0.0.1` fails in a way that looks like a broken catalog.

To make the orchestrator index this catalog, register it with
`POST /api/v1/catalog-managers`; the body fields are in the
[API reference]({{ site.url }}{{ site.baseurl }}/docs/devops/restapi/reference/catalogs/).

To put a machine *into* this catalog from the mac, the worked example is
`developer/pdfile/push-to-local.pdfile` — an empty VM out of `~/Parallels`, compressed
and uploaded by `prldevops push`, with the key to mint written beside the directives
that need it.
One difference from the pull above: a push names the node `localhost`, not
`127.0.0.1`. A host given as the literal `127.0.0.1` is taken to be a machine that is
its own catalog, so the manifest registers in the pushing client's database while the
bytes sit on the node unlisted. What else the node refuses, and why, is on the
[local catalog page]({{ site.url }}{{ site.baseurl }}/docs/devops/catalog/local-catalog/).

## Joining the mac host

```bash
make dev-host-build
make dev-host-run
make dev-host-register DEV_HOST_TOKEN=<token> DEV_HOST_NAME=mac-lab-1
```

`dev-host-register` without a token prints the calls that mint one. Registration
needs Parallels Desktop installed: the command validates the token against the
orchestrator and then sets the agent up locally.

The host's own state — its sqlite store, its catalog cache — lives under
`$HOME/.prl-devops-dev/`, exported by the make target because a committed file
cannot contain your home directory. Keeping it out of the repository is what
makes `make dev-local-reset` safe: resetting the stack can never delete your VMs
or a multi-gigabyte cache.

## Testing placement

The orchestrator claims capacity before dispatching a create, and it is on by
default. The knobs, read at boot:

| Setting | Default | Meaning |
|---|---|---|
| `PLACEMENT_RESERVATION_ENABLED` | `true` | Kill switch; `false` restores pre-feature placement |
| `PLACEMENT_RESERVATION_TTL_MINUTES` | `120` | Lease length before the sweeper reclaims it |
| `PLACEMENT_RECONCILE_INTERVAL_SECONDS` | sweeper cadence | How often expired leases are swept |
| `ORCHESTRATOR_NODE_ID` | `orchestrator-local` | Pinned replica identity |

The TTL stays at the production default in `orchestrator.yaml` on purpose: a
real clone plus sysprep off a remote catalog runs for the better part of an
hour, and a shorter lease hands the reserved capacity to another create while
the first is still in flight — the exact bug the feature closes. Shorten it for
one test through the settings API, not the file.

`ORCHESTRATOR_NODE_ID` is pinned so a restart cannot strand capacity under
reservations that name a replica that no longer exists.

## Resetting

```bash
make dev-local-down    # stop, keep data
make dev-local-reset   # stop, empty developer/data, recreate the mounts
```

The Postgres init script under
`developer/config/postgres-initdb/01-databases.sql` runs only while the data
directory is empty. Editing it after the first boot does nothing until you
reset.

## When it does not come up

| Symptom | Cause |
|---|---|
| compose refuses to start, missing `dev.keys` | Run `make dev-local-keys` (or `make dev-local-up`, which runs it) |
| Catalog routes 404, log says the path is not usable | `CATALOG_LOCAL_PATH` is relative, missing, or does not match the compose mount |
| Node exits at boot about the DSN | Postgres is not healthy yet, or `developer/data/postgres` holds a database from another config |
| Postgres exits with `Data directory ... is not empty!` | Something other than a cluster is inside `developer/data/postgres`: a placeholder file, a stray `.DS_Store`, or a half-written init. `make dev-local-reset` clears the tree |
| `dependency failed to start: container postgres is unhealthy` | Only via a direct `docker compose up`, and only on a first boot: Postgres was still running its init scripts. Use `make dev-local-up`, which waits for Postgres to report healthy before starting the nodes |
| Host module silently absent from a container | `host`, `cache` and `reverse_proxy` are stripped on non-darwin — the mac host is the only place they exist |
| Login works, then breaks after a restart | Key material was deleted and regenerated; keep `developer/config/keys/` |
| Catalog node has no `catalog-manager` routes | Correct: a pure catalog node has that module suppressed by design |

## What stage 2 takes over

Automating the wiring done by hand above: an idempotent
`make dev-local-bootstrap` that mints API keys, registers the catalog node with
the orchestrator, and prints a fresh enrollment token, followed by a seeded
sample pack so a pull works on a clean clone.
