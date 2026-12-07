# Task 07 — Orchestrator routes + host forwarding

**Depends on: 06 · blocks: 08, 09 · size: M**

Mirror the host API on the orchestrator, forwarding to the host's `v2` route. v1 does this for `/set` through two route families; do the same.

## Files

| File | Contents |
|---|---|
| `src/controllers/orchestrator_devices_v2.go` (new) | handlers for both families |
| `src/controllers/main.go` | register under the orchestrator gate in `RegisterV2Handlers` |
| `src/orchestrator/devices_v2.go` (new) | `…DeviceV2` forwarding methods, patterned on `configure_host_virtual_machine.go` |
| `src/serviceprovider/apiclient/main.go` | **add a `Patch` verb**: `Post`, `Put`, `Delete`, `Get` exist (`:116-131`); there is no `Patch` / `HttpClientServiceVerbPatch` |
| tests next to each | |

## Routes (version `"v2"`)

| Family | Path |
|---|---|
| by VM | `/orchestrator/machines/{id}/devices` (+ `/{name}`, `/{name}/connect`, `/{name}/disconnect`) |
| by host + VM | `/orchestrator/hosts/{id}/machines/{vmId}/devices` (+ same suffixes) |

Same six operations/verbs as card 06. **Claims: copy v1.** The v1 orchestrator `/set` routes use `constants.UPDATE_CLAIM` (`controllers/orchestrator.go:181,301`), not `UPDATE_VM_CLAIM` → use `LIST_CLAIM` for reads and `UPDATE_CLAIM` for writes **after confirming against the neighbouring orchestrator VM routes** (some use `UPDATE_VM_STATES_CLAIM` for state ops; devices are configuration, so `UPDATE_CLAIM`).

## Forwarding (follow `orchestrator/configure_host_virtual_machine.go:12-90`)

By-VM family: `GetVirtualMachine(ctx, vmId, false)` → 404 if absent → `GetDatabaseHost(vm.HostId)` → checks **identical** to v1: `404 Host not found`, `400 Host disabled`, `400 Host not healthy`. By-host family: same minus the VM→host lookup, plus the `GetHostVirtualMachine` existence check.
Then: `httpClient := s.getApiClient(*host)`; `httpClient.WithTimeout(3 * time.Minute)` (v1 value; our ops are sub-second, keep it for parity); `helpers.JoinUrl([]string{host.GetHost(), "/machines/"+vm.ID+"/devices"…})` — **check the spike (01) result on how the version segment is built** (v1 passes `path := "/machines/…"` and the client/host base includes the version; a `v2` call needs the right prefix).
Decode the host's response into `models.VmDeviceMutationResponse` / `VmDeviceList` and return it **unchanged**. A non-2xx host reply must keep its status and body (409 `snapshot_in_use` must reach the caller as 409 with names, not become a generic 500): check how `apiclient.RequestData` surfaces non-2xx (`HttpClientServiceResponse`, error type) and map back faithfully.
`X-No-Cache` header handling as v1's set handler (`controllers/orchestrator.go:1341-1360`) — copy, do not invent.

## Tests

Fake `apiclient` (or `httptest.Server` as host): each verb forwards the right method/path/body; host 409 body round-trips; host unhealthy/disabled/missing → the same errors as v1; claims on the routes.

## Done when

`go test ./orchestrator/... ./controllers/... ./serviceprovider/apiclient/...` green; `make build`; manual: orchestrator + one host (`make dev-local-*`) — add/patch/remove an hdd on the throwaway VM through **both** route families and read it back with `GET`.

### Findings (card 07, 2026-12-01)

- Claims confirmed against the neighbours: `LIST_CLAIM` reads / `UPDATE_CLAIM` writes, both families — same as v1 `/set` (`controllers/orchestrator.go:181,301`).
- Version segment: host registration stores `PathPrefix = cfg.ApiPrefix()` (no version), and `OrchestratorHost.GetHost()` returns an `http(s)` Host verbatim ignoring PathPrefix/Port — so `deviceV2BaseUrl` normalises explicitly: a trailing `vN` segment is replaced with `v2`, otherwise `/v2` is appended. v2 never rides the versionless alias.
- Non-2xx fidelity: `apiclient.RequestData` decodes the host's `ApiErrorResponse` into `HttpClientServiceResponse.ApiError`; `deviceV2HostError` rebuilds it as a `SystemError` with the host's status, message and `Stack` (slug + description), so 409 `snapshot_in_use` round-trips with the snapshot names. Unreachable host → 502 SystemError.
- `HttpClientServiceVerbPatch` already existed; only the `Patch()` convenience method was missing (added).
- The manual two-family dev-local verification rides with the card-09 QA runbook (this machine has no Parallels Desktop); the runbook covers both families on one throwaway VM.
