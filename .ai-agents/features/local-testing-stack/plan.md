# Plan — local testing stack

Stage 1 of the stack described in `brief.md` and designed in
`docs/superpowers/specs/2026-11-27-local-testing-stack-design.md`. Read the spec for the full
reasoning; this file is the file-by-file build list and the invariants that keep it honest.

Stage 2 (credential bootstrap, seeded sample pack, fixtures) is deliberately **not** in this
plan — the user deferred it.

---

## 1. File inventory

| File | Role |
|---|---|
| `developer/docker-compose.dev.yml` | The stack: `postgres`, `catalog`, `orchestrator`. Supersedes the postgres-only file that was there |
| `developer/Dockerfile.dev` | Release runtime stage + a copy of the cross-compiled binary |
| `developer/config/catalog.yaml` | `api,cors,catalog`, port 5080, `devops_catalog`, local catalog on |
| `developer/config/orchestrator.yaml` | `api,cors,orchestrator,catalog_manager`, port 5081, `devops_orchestrator`, pinned node id |
| `developer/config/host.yaml` | macOS agent: `api,cors,host,cache`, port 5090, sqlite |
| `developer/config/postgres-initdb/01-databases.sql` | Creates both databases |
| `developer/config/keys/dev.keys` | Generated, `0600`, gitignored: `JWT_HMACS_SECRET`, `ENCRYPTION_PRIVATE_KEY` |
| `developer/data/**` | Compose-owned state; folder tracked, contents ignored |
| `Makefile` | `dev-local-*` and `dev-host-*` targets |
| `docs/docs/devops/getting-started/local-testing-stack.md` | The walkthrough, plus menu and CHANGELOG entries |

## 2. Invariants

These are the things a later edit breaks without noticing.

1. **One key, one place.** No `environment:` block for app services in compose. Postgres is the
   only exception because it has no config file. Key material travels only via `env_file`.
2. **Fixed ports, loopback only.** 5436 / 5080 / 5081 / 5090 published to `127.0.0.1`. Tests
   hard-code them; changing one is a breaking change for whoever wrote the test.
3. **Two databases, one server.** Each node's `DB_DSN` names its own database, so two
   `AutoMigrate` runs never meet.
4. **`CATALOG_LOCAL_PATH` equals the compose mount.** Change one, change the other.
5. **Key material is stable.** Never regenerate over an existing `dev.keys`; never commit it.
6. **Host state lives outside the repo**, under `$HOME/.prl-devops-dev`, exported by
   `dev-host-run`. `developer/data` holds only compose state, which is what makes
   `dev-local-reset` safe.
7. **`dev-local-reset` preserves the one tracked file** in `developer/data` — its
   `.gitignore` — then re-runs `dev-local-dirs`. Nothing else in there is tracked, and
   nothing of ours may be created inside the Postgres mount: `PGDATA` has to be empty or
   a real cluster, never empty-plus-a-placeholder.

## 3. Acceptance ladder

Steps 1–4 are what `make dev-local-verify` asserts. Steps 5–7 need hand-minted credentials until
stage 2 automates them.

| # | Step | Proof |
|---|---|---|
| 1 | `make dev-local-up` | three containers healthy |
| 2 | Probes | both `/api/health/probe` answer `{"status":"OK"}` |
| 3 | Database split | `psql -l` shows `devops_catalog` and `devops_orchestrator`, each migrated |
| 4 | Catalog routes exist | unauthenticated `GET` on a pack path is `401`, not `404` |
| 5 | Push | `PUT` a pack with a push-claim key, bytes land under `developer/data/catalog-machines/` |
| 6 | Pull | `GET` the same path with a pull-claim key, checksum header matches |
| 7 | Host joins | `dev-host-register` then the orchestrator lists the host |

## 4. Stage 2 (deferred)

`make dev-local-bootstrap`: idempotent minting of API keys, registration of the catalog node as a
catalog manager, printing an enrollment token — plus a seeded sample pack so step 6 works on a
clean clone.
