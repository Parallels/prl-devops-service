# Brief — local testing stack (catalog + orchestrator + host)

## What the user asked for

A way to run **complex testing like the placement feature locally**: a compose stack that brings
up both a catalog node and an orchestrator node, configured from a `config` folder and storing
Postgres data in a `data` folder instead of named volumes, so the folder can be committed while
the files in it are not. The host runs differently, because it needs a mac. Fixed, known ports
so a test can be pointed at them, driven by make targets that build, start and register
everything.

The "manual catalog" the user meant was the local-storage catalog with its HTTP endpoints turned
on (`CATALOG_LOCAL_HTTP_ENABLED`) — a node that serves machine packs from a directory, so no
cloud account is needed.

## Binding decisions

| Decision | Choice |
|---|---|
| Where it lives | Expand `developer/`, superseding the postgres-only compose file there |
| Image | Cross-compile a linux binary, copy into a thin alpine dev image |
| Host | Build, run and register targets for the macOS agent (it cannot be containerised) |
| Ports | 50xx family, published to `127.0.0.1` only |
| Databases | One Postgres, two databases |
| Bootstrap | **Stage 2** — the user deferred it explicitly; stage 1 documents the manual calls |
| Secrets | Dev strings committed; key material generated into a gitignored file |

## Why it is not obvious

Nothing here needs a code change, and that is the trap. Every failure mode is a config or
precedence mistake that surfaces as a mystery hours later:

- `GetKey` resolves config file < CLI flag < env var < settings DB
  (`src/config/main.go:297-325`), so an `environment:` block in compose would silently outrank
  the folder a developer edits. Hence the rule: one key, one place, no app-service `environment:`.
- The loader reads exactly **one** file; `.local.yaml` shadows instead of merging
  (`src/config/main.go:63-81`). There is no base-plus-override convention to lean on.
- A pure catalog node has `catalog_manager` suppressed (`src/config/modules.go:148-175`) — a
  reviewer will read that as a bug unless it is written down.
- `host`, `cache`, `reverse_proxy` are stripped off non-darwin builds (`modules.go:98-120`), so
  the host belongs on the mac and nowhere else.
- `CATALOG_LOCAL_PATH` must be absolute and exist, or the routes are never registered
  (`src/config/catalog_local_http.go:19-56`) — drift from the compose mount shows up as a 404
  far from its cause.
- Unset `JWT_HMACS_SECRET` is randomised per boot (`src/security/jwt/main.go:264-272`) and the
  catalog-manager credential key decrypts nothing after a rotation
  (`src/mappers/catalog_managers.go:33-42`), so key material must be generated once and persist.
- `.gitignore` fights the layout three ways: `**/*.local.*` blocks the obvious compose filename,
  `*.sql` would leave a fresh clone with no databases, and `*.key`/`.env*` do **not** match the
  generated keys file. Each needs an explicit countermeasure, verified with `git check-ignore`.

## Out of scope

Production topology, CI, seeded sample packs, placement fixtures, and any automation that mints
credentials — all stage 2. No Go source changes; `make build` and `make test` stay green.

Full design: `docs/superpowers/specs/2026-11-27-local-testing-stack-design.md`.
