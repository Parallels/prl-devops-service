# Task 05 — Host service: guards, lock, mutations

**Depends on: 03, 04 · blocks: 06 · size: L · the core of the feature**

## Files

| File | Contents |
|---|---|
| `src/serviceprovider/parallelsdesktop/vm_devices.go` (new) | the six operations, guards, per-VM lock |
| `src/serviceprovider/parallelsdesktop/main.go` | **only** a hook field on `ParallelsService` (see Testing seam) — do not append logic to this 3063-line file |
| `src/serviceprovider/parallelsdesktop/vm_devices_test.go` | guard + flow tests |

## API of the service (called by controllers in card 06)

```go
func (s *ParallelsService) ListVmDevices(ctx basecontext.ApiContext, vmID string) (*models.VmDeviceList, error)
func (s *ParallelsService) GetVmDevice(ctx basecontext.ApiContext, vmID, name string) (*models.VmDevice, error)
func (s *ParallelsService) AddVmDevice(ctx, vmID string, req models.VmDeviceAddRequest) (*models.VmDeviceMutationResponse, error)
func (s *ParallelsService) PatchVmDevice(ctx, vmID, name string, req models.VmDevicePatchRequest) (*models.VmDeviceMutationResponse, error)
func (s *ParallelsService) RemoveVmDevice(ctx, vmID, name string, q models.VmDeviceRemoveQuery) (*models.VmDeviceMutationResponse, error)
func (s *ParallelsService) ConnectVmDevice(ctx, vmID, name string, connect bool) (*models.VmDeviceMutationResponse, error)
```

Errors are `*errors.SystemError` with the HTTP code and slug from plan §3.5 (`errors.NewWithCodef(409, …)` style), so `models.NewFromError` renders them (card 06 places the slug in `Stack[0].Error`).

## Flow of every mutation

1. **Resolve the VM live**: `GetVmLive` (`main.go:801`) — fresh `Hardware`, `State`, `BootOrder`, `User`. 404 if missing.
2. **Lock** the VM (G9): a `sync.Mutex` per VM id kept in a map guarded by one mutex (no per-VM lock exists in `parallelsdesktop` today — `grep` found none). Held from guards to the final re-read. Use `TryLock`-with-timeout or plain `Lock`; a request must not wait forever (bound by `helpers.ExecutionTimeout`).
3. **Validate + guards** (below) — before any prlctl call.
4. **Run** `prlctl set <vm.ID> <argv from card 04>` via `helpers.Command{…}.AsUser(vm.User)` (like `SetVmDeviceOperation`, `main.go:2255`) and **`helpers.ExecuteWithOutput`** (`helpers/os.go:136`: stdout, stderr, exit code) — **not** `ExecuteWithNoOutput`.
5. **Exit ≠ 0** → `ClassifyPrlctlError` → mapped error. **Exit 0** → success regardless of what stdout looks like.
6. **Re-read** the VM live; build the response from the **after** state. For `add`: name = `ParseCreated(stdout)`; **cross-check** with the `Hardware` before/after key diff; on disagreement trust the diff and `ctx.LogWarnf`. If neither yields a name → 500 (the op succeeded but we cannot say what was created; message must say so).
7. Fill `boot_order` from the after state; `requires_restart` = `HasRestartNotice` **or** (`add` and `CreatedDisconnected`) — never from silence (F10); copy the prlctl notice into `warnings[]`.

## Guards (G1–G10, plan §4)

| Guard | Implementation notes |
|---|---|
| G1 | `req.Validate()` from card 03 |
| G2 | name regex + existence in `Hardware` (`usb` special-cased); 404 `not_found` |
| G3 | singleton present (`Hardware.Sounds` non-empty / `USB.Enabled` present) → 409 `already_exists` |
| G4 | `sanitizeDevicePath(path, kind)`: absolute, `filepath.Clean`, `EvalSymlinks` (for an existing target), extension allow-list (hdd `.hdd`; cdrom `.iso .cue .ccd .dmg`; serial output: no extension rule, directory must exist and be writable by `vm.User`), must exist for hdd/cdrom images, then **root allow-list per O11** (**default until O11 is answered:** no root restriction, documented). Never pass a path to prlctl that did not come out of this function |
| G5 | hdd attach by `image`: scan **`GetVms(ctx, "")`** (`main.go:1059`, "all VMs for all users without cache") and compare canonical image paths against every `Hardware.Hdds[*].Image`; hit → 409 `image_in_use` naming the VM and device. Applies to hdd only — ISOs are legitimately shared. Note the scan is O(VMs); acceptable for an attach |
| G6 | patch `size_mb` < current size (parse `Hardware.Hdds[name].Size`) → 400. Equal size → 400 `no change`, not a silent no-op |
| G7 | patch hdd `size_mb` when `vm.State != "stopped"` → 409 `vm_running` (E6) |
| G8 | `destroy_force` requires `q.Confirm == name`; `image=destroy*` on a non-hdd → 400 |
| G9 | the lock above |
| G10 | warnings (not blocks): removing `hdd0`/boot disk; `destroy_force` ("snapshots referencing it are damaged"); add of hdd/cdrom → "appended to boot order" |

## Response details

- `remove` of an hdd: `removed.image` = the image path **read before the op** (it is gone from `Hardware` after), `removed.image_deleted` = `image != detach`.
- `add` hdd with `image`: also return `size_mb`/`disk_type` recovered by prlctl (E4) from the after-state.
- Return `vm_state` from the after-state so clients can interpret `requires_restart`.
- `connect/disconnect`: on `RestartRequired` → 409 `restart_required`; otherwise 200 with the refreshed device.

## VM cache / events (check, do not assume)

`ParallelsService` keeps cached VM data (`GetCachedVms`, event monitor `event_monitor.go`). v1 `ConfigureVm` does nothing explicit after a change. **Find out** whether a config change reaches the cache/orchestrator mirror by itself (event) and, if not, how `ConfigureVm` callers cope; do the same here and document the result in this card. Do not add a new invalidation mechanism without asking.

### Answer (card 05, 2026-12-01)

Config changes **do** reach the cache by themselves: Parallels Desktop publishes `vm_config_changed` on `prlctl --monitor-events`, `processVmConfigChanged` → `queueVmForSync` → debounce worker → `syncVmTask` re-reads the VM live and calls `updateVmInCache`. The "Two-Stage Shield" (`inFlight`/`cooldown`) only drops echoes of commands the service itself marks busy — `s.inFlight` is set exclusively by the debounce worker itself (`event_monitor.go:483`), not by prlctl executions, so v1's `ConfigureVm`/`SetVmDeviceOperation` and the v2 device ops alike never self-suppress their own events. The periodic `startAutoCacheRefresh` loop is the backstop. v2 does exactly what `ConfigureVm` callers do — **nothing explicit** — and additionally always answers from live `GetVmLive` re-reads, so a response never waits on the cache. No new invalidation added.

## Testing seam

Add one injectable field to `ParallelsService`, in the style of `findSystemVms` / `ipProbeAttempt` (`main.go:86-98`):
`runPrlctl func(ctx basecontext.ApiContext, user string, args []string) (stdout, stderr string, exit int, err error)`; nil → real `ExecuteWithOutput`.
Plus use the existing `findSystemVms` hook for G5 and a small `getVmLive` hook (or equivalent) so the flow can be driven with fake `Hardware`.

## Tests

- Each guard: positive + negative (G5 with two fake VMs sharing an image; G6 shrink/equal/grow; G7 running/stopped; G8 missing/wrong confirm; G3 singleton; G4 relative path, `..`, symlink escape, wrong extension).
- Flow with a fake `runPrlctl` fed the **verbatim fixtures** from card 04: add hdd (name parsed + diff agrees), add hdd with a **disagreeing** diff (trust diff + warning), add on a running VM (restart notice → `requires_restart`), remove detach / destroy / destroy refused with snapshot (→ 409 + names, **no state change reported**), connect failing with the restart notice (→ `restart_required`), unknown error (→ 500 with stderr verbatim).
- Concurrency: two adds to the same VM serialise (second sees the first's device in the before-state); adds to different VMs do not block each other. Run with `-race`.

## Done when

`go test -race ./serviceprovider/parallelsdesktop/...` green; `make build`; the cache/event question above answered in this file; **O11 answered or its default explicitly accepted by the owner.**
