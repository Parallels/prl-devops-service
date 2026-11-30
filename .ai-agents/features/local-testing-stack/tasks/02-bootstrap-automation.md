# 02 — Bootstrap automation (stage 2, not started)

**Depends on:** 01. **Blocks:** the acceptance ladder steps 5–7 running unattended.

The user deferred automation deliberately: "we want to automate it but I am thinking of a
different process, lets leave this to stage two." Nothing here is urgent; stage 1 documents the
manual calls instead, and `make dev-host-register` prints them.

## Steps

1. `make dev-local-bootstrap`, idempotent — rerunning it must not mint a second key or a second
   catalog manager.
   - Log in as root on each node (`POST /api/v1/auth/token`) using the committed `ROOT_PASSWORD`.
   - Create the push/pull API key on the catalog node. Created without `user_id` it binds to the
     caller's account (`src/controllers/api_key.go:145-160`), and root holds every claim; the
     response's `encoded` field is ready-made for `X-Api-Key`.
   - Register the catalog node with the orchestrator (`POST /api/v1/catalog-managers`) using a
     `provider=local-storage;host=<key>:<secret>@<catalog-host>:<port>` connection string, so the
     orchestrator indexes it over HTTP rather than reading its disk.
   - Print a fresh enrollment token (`POST /api/v1/orchestrator/enrollment-token`) rather than
     storing one; they are short-lived by design.
   - Persist what must survive (the API key) in `developer/config/keys/`, the same file that holds
     the JWT secret, so one `gitignored` folder holds all of it.
2. A seeded sample pack: a small real `.pdpack` plus its manifest row, created by a fixture the
   bootstrap runs, so step 6 of the ladder works on a clean clone instead of needing a pack
   somebody copied in.
3. Placement fixtures: two registered hosts with known capacity, so an overcommit can be provoked
   on purpose and the reservation behaviour observed rather than described.

## Constraints to carry over

- The bootstrap is a **client** of the API. It must not reach into the database or add an
  endpoint that mints credentials at boot — that is a security review, not a convenience.
- Nothing it produces may be committed. Same rule as `dev.keys`.
- It has to be re-runnable after `make dev-local-reset` without operator memory.
