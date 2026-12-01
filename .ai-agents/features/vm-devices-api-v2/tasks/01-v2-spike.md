# Task 01 — `/v2` version spike

**Depends on: nothing · blocks: 06, 07 · size: S**

The repo has only ever had `v1`. Prove a second version works end to end before real handlers depend on it.
Throwaway code is fine; the **findings** are the deliverable (append them to `plan.md` §6).

## Look at

| Where | What |
|---|---|
| `src/startup/api.go:19` | `listener.WithVersion("Version 1", "v1", true)`; `controllers.RegisterV1Handlers(ctx)` at the end of `InitApi` |
| `src/controllers/main.go:9` | `RegisterV1Handlers`, module gates (`IsHost()`, `IsOrchestrator()`) |
| `src/restapi/controllers.go:52` | `Controller.WithVersion` resolves the version path against `listener.Versions` |
| `src/restapi/http_listener.go:253-290` | `WithVersion`, `GetFullPathPrefix` (default version = the one flagged default) |
| `src/orchestrator/common.go:61` | `getApiClient` / `helpers.JoinUrl` — host URL building for forwarding |

## Do

1. Add `listener.WithVersion("Version 2", "v2", false)` and a `RegisterV2Handlers(ctx)` in `controllers/main.go`, called from `InitApi`.
2. Register one dummy `GET /machines/{id}/devices-spike` under `v2` with `WithRequiredClaim(constants.LIST_VM_CLAIM)`, host-gated like `registerVirtualMachinesHandlers`.
3. Run the service (see `Makefile` `dev-local-*`) and check each item below.

## Answer these (write the answers down)

| Question | How to check |
|---|---|
| Does `/api/v2/machines/{id}/devices-spike` route, and do `/api/v1/…` routes still work unchanged? | curl both |
| Is the **default** prefix still `v1` (`GetFullPathPrefix`)? Anything that builds URLs from it (swagger, health check, the CLI/UI) still correct? | read callers of `GetFullPathPrefix`; curl swagger |
| Do auth + claims middleware apply to v2 routes (401 without a token, 403 without the claim)? | curl |
| Does `make generate-swagger` emit `/v2/...` paths when annotated `@Router /v2/... [get]`, and does the swagger UI show both? Does `docs/` stay generated, not hand-edited? | run it on the spike, diff `docs/` |
| Does the orchestrator forwarding path building (`helpers.JoinUrl`) work for a `/v2/...` host path? | read `configure_host_virtual_machine.go:83-90` |
| Any test (`restapi/controllers_test.go`) that assumes a single version? | run `go test ./restapi/...` |

## Done when

- Findings written into `plan.md` §6 (works / what to change).
- Spike code removed **or** reduced to the real `RegisterV2Handlers` skeleton that cards 06/07 will fill.
- If anything is costly or surprising: flag O2 (fallback `/v1/machines/{id}/devices`) to the owner **before** card 06 starts.
