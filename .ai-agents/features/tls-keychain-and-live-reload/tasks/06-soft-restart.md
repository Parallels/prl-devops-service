# Task 06 — Tier 2 soft restart, handler swap, listener keep-alive, module toggles

**Depends on: 05 · blocks: 07 · size: L**

Read [00-implementation-guide.md](00-implementation-guide.md) first (decisions, verification commands, what you cannot test off-macOS).

Facts: router is `mux.NewRouter` built in `NewHttpListener` (`restapi/http_listener.go:189`), wrapped by `buildCORSHandler`; controllers register via `controllers.RegisterV1Handlers/V2Handlers` from `startup/api.go:41-42`; today's restart loop is `cmd/api.go:85-95`. Everything here is testable on Linux with `httptest`/real loopback listeners.

| File | Contents |
|---|---|
| `src/restapi/` | handler in `atomic.Pointer[http.Handler]`; router built from the current module set; `keepAliveListener` whose `Close()` is a no-op until final exit |
| `src/restapi/http_listener.go` | `Restart()` (`:580-597`) no longer closes the port; Tier 2 uses swap + `Serve(l)` on a new `http.Server`, old server `Shutdown` drains in-flight |
| `src/cmd/api.go` | the restart loop (`:85-95`) distinguishes soft restart from process restart |
| module services | idempotent `Start/Stop` for orchestrator (`orchestrator/main.go:242`), jobs (`jobs/main.go:75`), catalog, reverse_proxy; verify each |

Order for a module change: build new router, start new module services, swap, drain and stop removed ones. Disabling a module with running work obeys drain rules (task 07) and can veto. Never import `orchestrator` from `jobs`/`placement` (cycle) — use injected hooks. Acceptance: continuous request load during a module toggle with zero refused connections; `make test-race`.
