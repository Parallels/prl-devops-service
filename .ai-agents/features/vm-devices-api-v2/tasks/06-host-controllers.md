# Task 06 — Host controllers, claims, swagger

**Depends on: 05, 01 · blocks: 07, 08 · size: M**

Follow `src/controllers/AGENTS.md`: builder chain with claims, handler decodes/validates/calls the service/returns DTOs; **no business logic here**.

## Files

| File | Contents |
|---|---|
| `src/controllers/machines_devices_v2.go` (new) | `registerVirtualMachineDevicesV2Handlers(ctx, version)` + six handlers |
| `src/controllers/main.go` | `RegisterV2Handlers` (skeleton from card 01) calls it under `config.Get().IsModuleEnabled(constants.HOST_MODE)`, same gate as `registerVirtualMachinesHandlers` |
| `src/controllers/machines_devices_v2_test.go` | decode/validate/claims/status-code tests with the service faked |

## Routes (version `"v2"`)

| Method | Path | Claim (mirror v1 `/set`, `controllers/machines.go:211`) | Handler → status |
|---|---|---|---|
| GET | `/machines/{id}/devices` | `LIST_VM_CLAIM` | list → 200 |
| GET | `/machines/{id}/devices/{name}` | `LIST_VM_CLAIM` | one → 200 |
| POST | `/machines/{id}/devices` | `UPDATE_VM_CLAIM` | add → **201** |
| PATCH | `/machines/{id}/devices/{name}` | `UPDATE_VM_CLAIM` | patch → 200 |
| DELETE | `/machines/{id}/devices/{name}` | `UPDATE_VM_CLAIM` | remove → 200 with body |
| POST | `/machines/{id}/devices/{name}/connect` · `/disconnect` | `UPDATE_VM_CLAIM` | 200 |

`restapi.PATCH` and `restapi.DELETE` exist (`http_listener.go:124-128`). Read `{id}`/`{name}` with `mux.Vars(r)` like the v1 handlers. Check whether v1 VM routes have **ownership claims** (`*_OWN_CLAIM`) that this resource should honour — copy whatever `/machines/{id}/set` does; do not invent a looser rule.

## Handler rules

- Body: `http_helper.MapRequestBody(r, &req)`; failure → 400 `Invalid request body: …` exactly like v1. Then `req.Validate()` → 400.
- Query for DELETE: `image`, `confirm` → `models.VmDeviceRemoveQuery`, validated.
- Success: `w.WriteHeader(code)` then `json.NewEncoder(w).Encode(resp)` (v1 style).
- Errors: `ReturnApiError(ctx, w, models.NewFromError(err))`. **Slug placement** (plan §3.5): `models.ApiErrorResponse` has no string-code field and we do **not** add one to a shared DTO — put the slug in `Stack[0].Error`, human text in `Message`, extra data (snapshot names, image path) in `Stack[0].Description`. Add a small helper in this file to build it from the service error.
- `defer Recover(ctx, r, w)` and `ctx := GetBaseContext(r)` as in the neighbours.

## Swagger

Annotations on every handler: `@Summary @Description @Tags Machines @Param (path/body/query) @Success @Failure 400/401/404/409 @Security ApiKeyAuth @Security BearerAuth @Router /v2/machines/{id}/devices [post]`, etc.
Describe the destructive modes and the "detach refused when a snapshot references the disk" behaviour in the `DELETE` description. Then `make generate-swagger` (and `generate-postman` if requested). Swagger output is **`src/docs/`** (`docs.go`, `swagger.json`, `swagger.yaml`); the reference pages under `docs/docs/devops/restapi/reference/` come from `make generate-api-docs` (`src/api_documentation/`). All generated — never hand-edit.

## Tests

Faked service (an interface the handlers depend on; look at how `controllers/machines_local_catalog_test.go` and `settings_test.go` build handler tests and copy that — not verified to fake the service): each route's happy path and status code; invalid body → 400; each mapped error kind → its HTTP status + slug; a request without the claim → 403 (as the middleware test style allows); `DELETE …?image=destroy_force` without `confirm` → 400.

## Done when

`go test ./controllers/...` green; `make build`; `make generate-swagger` produces the `/v2/machines/{id}/devices…` entries and `git diff src/docs/` is only those; manual `curl` against a local host on the throwaway VM works for one of each verb.
