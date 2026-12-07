# Task 03 — Reloader, triggers, expiry reporting

**Depends on: 02 · blocks: 08 · size: M · ships Workstream A**

Read [00-implementation-guide.md](00-implementation-guide.md) first (decisions, commands, API contract).

| File | Contents |
|---|---|
| `src/security/tlsprovider/reloader.go` (new) | timer plus a stat+SHA-256 poll of the cert/key files (no fsnotify, decision D7), `Reload()`; keeps old on error; logs once per distinct error |
| `src/main.go` / `src/startup/` | SIGHUP handler calling `Reload()`; stop on shutdown |
| `src/controllers/config.go` | `POST /v1/config/tools/reload` (cert scope first, widened in 05). Swagger annotations, claims/role check like `/config/tools/restart` (`:50`), audit log line |
| config/health response model | `notAfter`, `subject`, `source`, `lastReloadAt`, `lastReloadError` |
| expiry warnings | 30/14/7/1 days, once per threshold per process |

**Non-atomic renewals (the Let's Encrypt case):** certbot and some tools replace the cert and the key as **two separate writes**, so for a moment they do not match. Treat a mismatch or a half-written/empty/unparsable file as **transient**: keep the old cert, do **not** log an error on the first failing poll, retry on the next tick (e.g. require the same failure for 2 consecutive polls before logging at error level), and swap only when the pair validates together. Change detection hashes **both** files; reload only when the hash of the pair changed and the pair validates. Tests (Linux, `t.TempDir()`): symlink swap like certbot's `live/` to `archive/`, key-before-cert and cert-before-key write order, truncated file, unchanged mtime but changed content.

Acceptance: rename-over-file writes are picked up; endpoint requires `SUPER_USER_ROLE` (note: restart itself has no explicit role, do not copy that); no goroutine leak on shutdown (test); `make test-race` green. **No new dependency** (decision D7). Role for the endpoint: `constants.SUPER_USER_ROLE` (D8), plus `GET /v1/config/tls` per `00-implementation-guide.md` §5.
